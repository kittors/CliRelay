package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

const (
	codexImageResponsesSuffix    = "/codex/responses"
	codexImageFilesSuffix        = "/files"
	codexImageStep1Timeout       = 60 * time.Second
	codexImageStep2Timeout       = 2 * time.Minute
	codexImageStep3MaxWait       = 30 * time.Second
	codexImageStep3RetryInterval = 250 * time.Millisecond
	codexImageMaxControlBody     = 1 << 20
	codexImageMaxDiscardBytes    = 64 << 10
)

var codexImageAllowedRequestHeaders = [...]string{
	"Authorization",
	"Chatgpt-Account-Id",
	"Originator",
	"User-Agent",
}

var codexImageBlockedBlobHeaders = map[string]struct{}{
	"authorization":      {},
	"chatgpt-account-id": {},
	"originator":         {},
	"cookie":             {},
	"user-agent":         {},
	"host":               {},
	"content-length":     {},
}

func codexImageFilesURL(requestURL string) (string, bool) {
	trimmed := strings.TrimSpace(requestURL)
	if trimmed == "" {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", false
	}
	if !strings.HasSuffix(parsed.Path, codexImageResponsesSuffix) {
		return "", false
	}
	parsed.Path = strings.TrimSuffix(parsed.Path, codexImageResponsesSuffix) + codexImageFilesSuffix
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String(), true
}

// detachedCodexImageContext keeps non-gin values (such as an injected proxy
// RoundTripper) from the request context while dropping cancellation and the
// request's gin.Context so constructing the HTTP client never touches reused requests.
func detachedCodexImageContext(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(context.WithoutCancel(ctx), util.ContextKeyGin, nil)
}

func codexImageNoRedirect(_ *http.Request, _ []*http.Request) error {
	return http.ErrUseLastResponse
}

// newCodexImageUploadClient copies the proxy-aware client so we never mutate a
// shared client, and disables redirect following for all three upload steps.
func newCodexImageUploadClient(ctx context.Context, cfg *config.Config, auth *cliproxyauth.Auth) *http.Client {
	base := newProxyAwareHTTPClient(ctx, cfg, auth, 0)
	if base == nil {
		return &http.Client{CheckRedirect: codexImageNoRedirect}
	}
	copied := *base
	copied.CheckRedirect = codexImageNoRedirect
	return &copied
}

func codexImageUploadHeaders(src http.Header) http.Header {
	out := make(http.Header, len(codexImageAllowedRequestHeaders)+2)
	if src != nil {
		for _, name := range codexImageAllowedRequestHeaders {
			if val := strings.TrimSpace(src.Get(name)); val != "" {
				out.Set(name, val)
			}
		}
	}
	out.Set("Accept", "*/*")
	out.Set("Content-Type", "application/json")
	return out
}

func (p *codexImageFilePool) runUpload(task *codexImageUploadTask) {
	started := time.Now()
	outcome := p.performUpload(task)
	p.finishUpload(task, outcome, time.Since(started))
}

type codexImageCreateFileRequest struct {
	FileName string `json:"file_name"`
	FileSize int    `json:"file_size"`
	UseCase  string `json:"use_case"`
}

type codexImageCreateFileResponse struct {
	Status        string            `json:"status"`
	UploadURL     string            `json:"upload_url"`
	FileID        string            `json:"file_id"`
	UploadHeaders map[string]string `json:"upload_headers"`
}

type codexImageUploadedResponse struct {
	Status string `json:"status"`
}

func (p *codexImageFilePool) performUpload(task *codexImageUploadTask) codexImageUploadOutcome {
	// Step 1: allocate a file_id and pre-signed upload URL.
	step1Req := codexImageCreateFileRequest{
		FileName: "image." + task.ext,
		FileSize: len(task.data),
		UseCase:  "codex",
	}
	step1Payload, err := json.Marshal(step1Req)
	if err != nil {
		return codexImageUploadOutcome{reason: "step1_marshal_error"}
	}
	step1Ctx, cancel1 := context.WithTimeout(context.Background(), p.step1Timeout)
	defer cancel1()
	req1, err := http.NewRequestWithContext(step1Ctx, http.MethodPost, task.filesURL, bytes.NewReader(step1Payload))
	if err != nil {
		return codexImageUploadOutcome{reason: "step1_request_error"}
	}
	req1.Header = cloneHeader(task.headers)
	resp1, err := task.client.Do(req1)
	if err != nil {
		return codexImageUploadOutcome{reason: "step1_" + classifyCodexImageTransportError(err)}
	}
	defer func() { _ = resp1.Body.Close() }()
	if resp1.StatusCode < 200 || resp1.StatusCode >= 300 {
		discardLimitedBody(resp1.Body)
		return codexImageHTTPFailure(resp1.StatusCode, resp1.Header)
	}
	body1, readErr := readLimitedBody(resp1.Body, codexImageMaxControlBody)
	if readErr != nil {
		return codexImageUploadOutcome{reason: "step1_read_error"}
	}
	var created codexImageCreateFileResponse
	if err := json.Unmarshal(body1, &created); err != nil {
		return codexImageUploadOutcome{reason: "step1_bad_json"}
	}
	fileID := strings.TrimSpace(created.FileID)
	uploadURL := strings.TrimSpace(created.UploadURL)
	if fileID == "" || uploadURL == "" {
		return codexImageUploadOutcome{reason: "step1_missing_fields"}
	}
	if !p.validCodexImageUploadURL(uploadURL) {
		return codexImageUploadOutcome{reason: "step1_invalid_upload_url"}
	}

	// Step 2: upload raw image bytes to blob storage with no account headers.
	step2Ctx, cancel2 := context.WithTimeout(context.Background(), p.step2Timeout)
	defer cancel2()
	req2, err := http.NewRequestWithContext(step2Ctx, http.MethodPut, uploadURL, bytes.NewReader(task.data))
	if err != nil {
		return codexImageUploadOutcome{reason: "step2_request_error"}
	}
	req2.ContentLength = int64(len(task.data))
	// Setting an empty User-Agent stops net/http from adding Go-http-client/1.1.
	req2.Header.Set("User-Agent", "")
	req2.Header.Set("x-ms-blob-type", "BlockBlob")
	req2.Header.Set("x-ms-client-request-id", uuid.NewString())
	req2.Header.Set("Content-Length", strconv.Itoa(len(task.data)))
	for k, v := range created.UploadHeaders {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		if _, blocked := codexImageBlockedBlobHeaders[strings.ToLower(key)]; blocked {
			continue
		}
		req2.Header.Set(key, v)
	}
	resp2, err := task.client.Do(req2)
	if err != nil {
		return codexImageUploadOutcome{reason: "step2_" + classifyCodexImageTransportError(err)}
	}
	defer func() { _ = resp2.Body.Close() }()
	discardLimitedBody(resp2.Body)
	if resp2.StatusCode < 200 || resp2.StatusCode >= 300 {
		return codexImageHTTPFailure(resp2.StatusCode, resp2.Header)
	}

	// Step 3: finalize upload, polling on "retry" every 250ms up to 30s.
	return p.confirmCodexImageUploaded(task, fileID)
}

func (p *codexImageFilePool) confirmCodexImageUploaded(task *codexImageUploadTask, fileID string) codexImageUploadOutcome {
	confirmURL := task.filesURL + "/" + url.PathEscape(fileID) + "/uploaded"
	step3Ctx, cancel3 := context.WithTimeout(context.Background(), p.retryTimeout)
	defer cancel3()
	for {
		req3, err := http.NewRequestWithContext(step3Ctx, http.MethodPost, confirmURL, bytes.NewReader([]byte("{}")))
		if err != nil {
			return codexImageUploadOutcome{reason: "step3_request_error"}
		}
		req3.Header = cloneHeader(task.headers)
		resp3, err := task.client.Do(req3)
		if err != nil {
			return codexImageUploadOutcome{reason: "step3_" + classifyCodexImageTransportError(err)}
		}
		if resp3.StatusCode < 200 || resp3.StatusCode >= 300 {
			discardLimitedBody(resp3.Body)
			_ = resp3.Body.Close()
			return codexImageHTTPFailure(resp3.StatusCode, resp3.Header)
		}
		body3, readErr := readLimitedBody(resp3.Body, codexImageMaxControlBody)
		_ = resp3.Body.Close()
		if readErr != nil {
			return codexImageUploadOutcome{reason: "step3_read_error"}
		}
		var confirmed codexImageUploadedResponse
		if err := json.Unmarshal(body3, &confirmed); err != nil {
			return codexImageUploadOutcome{reason: "step3_bad_json"}
		}
		switch strings.ToLower(strings.TrimSpace(confirmed.Status)) {
		case "success":
			return codexImageUploadOutcome{fileID: fileID, ok: true}
		case "retry":
			timer := time.NewTimer(p.retryInterval)
			select {
			case <-timer.C:
			case <-step3Ctx.Done():
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				return codexImageUploadOutcome{reason: "step3_retry_timeout"}
			}
		default:
			return codexImageUploadOutcome{reason: "step3_not_ready"}
		}
	}
}

func (p *codexImageFilePool) validCodexImageUploadURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return false
	}
	if strings.EqualFold(parsed.Scheme, "https") {
		return true
	}
	return p.allowInsecureUploadURL && strings.EqualFold(parsed.Scheme, "http")
}

func codexImageHTTPFailure(statusCode int, header http.Header) codexImageUploadOutcome {
	outcome := codexImageUploadOutcome{
		statusCode: statusCode,
		retryAfter: header.Clone(),
	}
	switch statusCode {
	case http.StatusTooManyRequests:
		outcome.rateLimit = true
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		outcome.authError = true
	}
	return outcome
}

func codexImageHTTPStatusResult(statusCode int) string {
	return "http_" + strconv.Itoa(statusCode)
}

// classifyCodexImageTransportError maps transport failures to safe tags so
// URLs, file IDs, and query strings from *url.Error never reach logs.
func classifyCodexImageTransportError(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return "unexpected_eof"
	}
	return "network_error"
}

func readLimitedBody(body io.Reader, limit int64) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(body, limit))
	if err != nil {
		return nil, err
	}
	discardLimitedBody(body)
	return data, nil
}

func discardLimitedBody(body io.Reader) {
	if body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(body, codexImageMaxDiscardBytes))
}
