package executor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	"github.com/tidwall/gjson"
)

const codexDeadFileBody = `{"error":{"message":"Failed to download file. File URL is invalid.","type":"invalid_request_error","param":"url","code":"invalid_value"}}`

func randomImageDataURL(seed int64, size int) string {
	buf := make([]byte, size)
	rng := rand.New(rand.NewSource(seed))
	_, _ = rng.Read(buf)
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf)
}

type imageFilesE2EUpstream struct {
	t      *testing.T
	base   *incUpstream
	server *httptest.Server

	mu            sync.Mutex
	createCalls   int
	confirmCalls  int
	filesStatus   int
	retryAfter    string
	fileSeq       int
	fileIDs       []string
	httpResponder func(w http.ResponseWriter, r *http.Request, body string) bool
}

func newImageFilesE2EUpstream(t *testing.T, replies ...[]string) *imageFilesE2EUpstream {
	u := &imageFilesE2EUpstream{
		t:           t,
		base:        &incUpstream{t: t, replies: replies},
		filesStatus: http.StatusOK,
	}
	u.server = httptest.NewServer(u)
	u.base.server = u.server
	t.Cleanup(u.server.Close)
	return u
}

func (u *imageFilesE2EUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/backend-api/files":
		_, _ = io.ReadAll(r.Body)
		u.mu.Lock()
		u.createCalls++
		status := u.filesStatus
		ra := u.retryAfter
		if status != http.StatusOK {
			u.mu.Unlock()
			if ra != "" {
				w.Header().Set("Retry-After", ra)
			}
			w.WriteHeader(status)
			return
		}
		u.fileSeq++
		acct := r.Header.Get("Chatgpt-Account-Id")
		if acct == "" {
			acct = "default"
		}
		id := fmt.Sprintf("file_e2e_%s_%d", acct, u.fileSeq)
		u.fileIDs = append(u.fileIDs, id)
		baseURL := u.server.URL
		u.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"status":"ok","upload_url":"%s/blob/%s","file_id":"%s"}`, baseURL, id, id)
	case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/blob/"):
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/backend-api/files/") && strings.HasSuffix(r.URL.Path, "/uploaded"):
		_, _ = io.ReadAll(r.Body)
		u.mu.Lock()
		u.confirmCalls++
		u.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success"}`))
	case websocket.IsWebSocketUpgrade(r):
		u.base.serveWebsocket(w, r)
	default:
		body, _ := io.ReadAll(r.Body)
		bodyStr := string(body)
		u.base.mu.Lock()
		u.base.httpBodies = append(u.base.httpBodies, bodyStr)
		u.base.mu.Unlock()
		u.mu.Lock()
		hook := u.httpResponder
		u.mu.Unlock()
		if hook != nil && hook(w, r, bodyStr) {
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range u.base.nextEvents() {
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", gjson.Get(event, "type").String(), event)
		}
	}
}

func (u *imageFilesE2EUpstream) httpBodies() []string {
	u.base.mu.Lock()
	defer u.base.mu.Unlock()
	return append([]string(nil), u.base.httpBodies...)
}

func (u *imageFilesE2EUpstream) fileCounts() (creates, confirms int, ids []string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.createCalls, u.confirmCalls, append([]string(nil), u.fileIDs...)
}

func (u *imageFilesE2EUpstream) auth(id, accountID string) *cliproxyauth.Auth {
	return &cliproxyauth.Auth{
		ID:         id,
		Provider:   "codex",
		Status:     cliproxyauth.StatusActive,
		Attributes: map[string]string{"base_url": u.server.URL + "/backend-api/codex"},
		Metadata:   map[string]any{"access_token": "token-" + id, "account_id": accountID},
	}
}

func newImageFilesE2EExecutor(t *testing.T, inc config.CodexUpstreamIncrementalConfig, imgCfg config.CodexImageFilesConfig) (*CodexExecutor, *fakeImageClock) {
	t.Helper()
	clock := newFakeImageClock()
	exec, _ := newIncExecutor(t, inc)
	exec.cfg.CodexImageFiles = imgCfg
	exec.imageFiles = newTestImageFilePool(clock)
	return exec, clock
}

func e2eCtxWithGin(apiKey string) (context.Context, *gin.Context) {
	gin.SetMode(gin.TestMode)
	ginCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ginCtx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	ctx := incCtx()
	if apiKey != "" {
		ctx = context.WithValue(context.Background(), util.ContextKeyAPIKey, apiKey)
	}
	ctx = context.WithValue(ctx, util.ContextKeyGin, ginCtx)
	return ctx, ginCtx
}

func runResponsesTurnE2E(t *testing.T, exec *CodexExecutor, ctx context.Context, auth *cliproxyauth.Auth, cacheKey string, stream bool, inputItems ...string) ([]byte, error) {
	t.Helper()
	format := sdktranslator.FromString("openai-response")
	payload := `{"model":"gpt-5.4","prompt_cache_key":"` + cacheKey + `","input":[` + strings.Join(inputItems, ",") + `]}`
	req := cliproxyexecutor.Request{Model: "gpt-5.4", Payload: []byte(payload), Format: format}
	opts := cliproxyexecutor.Options{SourceFormat: format, Stream: stream}
	if !stream {
		resp, err := exec.Execute(ctx, auth, req, opts)
		if err != nil {
			return nil, err
		}
		return resp.Payload, nil
	}
	ch, err := exec.ExecuteStream(ctx, auth, req, opts)
	if err != nil {
		return nil, err
	}
	var lastCompleted []byte
	for chunk := range ch.Chunks {
		if chunk.Err != nil {
			return nil, chunk.Err
		}
		for _, line := range strings.Split(string(chunk.Payload), "\n") {
			line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "data:"))
			if gjson.Get(line, "type").String() == "response.completed" {
				lastCompleted = []byte(gjson.Get(line, "response").Raw)
			}
		}
	}
	return lastCompleted, nil
}

func TestCodexImageFilesE2E_HTTPAndStreamAndDetail(t *testing.T) {
	for _, stream := range []bool{false, true} {
		name := "nonstream"
		if stream {
			name = "stream"
		}
		t.Run(name, func(t *testing.T) {
			up := newImageFilesE2EUpstream(t, []string{incReplyText1}, []string{incReplyText2})
			exec, _ := newImageFilesE2EExecutor(t,
				config.CodexUpstreamIncrementalConfig{Mode: config.CodexUpstreamIncrementalOff},
				config.CodexImageFilesConfig{Enabled: true, MinImageKB: 32},
			)
			auth := up.auth("auth-http", "acct-http")

			imgA := randomImageDataURL(1, 36<<10)
			imgB := randomImageDataURL(2, 36<<10)
			imgC := randomImageDataURL(3, 36<<10)
			itemA := fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_text","text":"a"},{"type":"input_image","image_url":"%s","detail":"high"}]}`, imgA)
			itemB := fmt.Sprintf(`{"type":"custom_tool_call_output","call_id":"call_1","output":[{"detail":"low","image_url":"%s","type":"input_image"}]}`, imgB)
			itemC := fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_image","image_url":"%s"}]}`, imgC)

			ctx1, gin1 := e2eCtxWithGin("")
			if _, err := runResponsesTurnE2E(t, exec, ctx1, auth, "conv-http", stream, itemA, itemB); err != nil {
				t.Fatalf("turn 1 error = %v", err)
			}
			waitImagePoolIdle(t, exec.imageFiles)

			bodies := up.httpBodies()
			if len(bodies) != 1 || !strings.Contains(bodies[0], imgA) || !strings.Contains(bodies[0], imgB) || strings.Contains(bodies[0], "file_id") {
				t.Fatalf("turn 1 body unexpected: count=%d hasA=%v hasB=%v", len(bodies), strings.Contains(bodies[0], imgA), strings.Contains(bodies[0], imgB))
			}
			detail1 := buildRequestDetailContent(ctx1)
			if gjson.Get(detail1, "codex_image_files.images").Int() != 2 || gjson.Get(detail1, "codex_image_files.queued").Int() != 2 {
				t.Fatalf("turn 1 detail = %s", gjson.Get(detail1, "codex_image_files").Raw)
			}
			if strings.Contains(detail1, "file_e2e_") {
				t.Fatalf("turn 1 detail leaked file_id: %s", detail1)
			}

			ctx2, gin2 := e2eCtxWithGin("")
			if _, err := runResponsesTurnE2E(t, exec, ctx2, auth, "conv-http", stream, itemA, itemB, itemC); err != nil {
				t.Fatalf("turn 2 error = %v", err)
			}
			waitImagePoolIdle(t, exec.imageFiles)

			bodies = up.httpBodies()
			if len(bodies) != 2 {
				t.Fatalf("expected 2 http bodies, got %d", len(bodies))
			}
			b2 := bodies[1]
			if strings.Contains(b2, imgA) || strings.Contains(b2, imgB) || !strings.Contains(b2, imgC) {
				t.Fatal("turn 2 must replace imgA/imgB with file_id and keep imgC inline")
			}
			idA := gjson.Get(b2, "input.0.content.1.file_id").String()
			idB := gjson.Get(b2, "input.1.output.0.file_id").String()
			if idA == "" || idB == "" || gjson.Get(b2, "input.0.content.1.detail").String() != "high" || gjson.Get(b2, "input.1.output.0.detail").String() != "low" {
				t.Fatalf("turn 2 missing file_id or detail: %s", gjson.Get(b2, "input").Raw)
			}
			// Swapping the two file_id members back reproduces the original items byte-for-byte.
			restored := strings.Replace(b2, `"file_id":"`+idA+`"`, `"image_url":"`+imgA+`"`, 1)
			restored = strings.Replace(restored, `"file_id":"`+idB+`"`, `"image_url":"`+imgB+`"`, 1)
			if gjson.Get(restored, "input.0").Raw != gjson.Get(bodies[0], "input.0").Raw ||
				gjson.Get(restored, "input.1").Raw != gjson.Get(bodies[0], "input.1").Raw {
				t.Fatal("restored turn 2 items do not match turn 1 byte-for-byte")
			}

			detail2 := buildRequestDetailContent(ctx2)
			rec2 := gjson.Get(detail2, "codex_image_files")
			if rec2.Get("images").Int() != 3 || rec2.Get("replaced").Int() != 2 || rec2.Get("queued").Int() != 1 || rec2.Get("saved_bytes").Int() <= 0 {
				t.Fatalf("turn 2 detail = %s", rec2.Raw)
			}
			if strings.Contains(detail2, idA) || strings.Contains(detail2, idB) {
				t.Fatalf("turn 2 detail leaked file_id: %s", detail2)
			}
			_ = gin1
			_ = gin2
		})
	}
}

func TestCodexImageFilesE2E_IncrementalAndSizeFallback(t *testing.T) {
	t.Run("incremental_flow", func(t *testing.T) {
		up := newImageFilesE2EUpstream(t, []string{incReplyText1}, []string{incReplyText2}, []string{incReplyText3}, []string{incReplyText1})
		exec, _ := newImageFilesE2EExecutor(t,
			config.CodexUpstreamIncrementalConfig{Mode: config.CodexUpstreamIncrementalOn},
			config.CodexImageFilesConfig{Enabled: true, MinImageKB: 32},
		)
		auth := up.auth("auth-inc", "acct-inc")
		imgA := randomImageDataURL(10, 36<<10)
		u1 := fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_text","text":"look"},{"type":"input_image","image_url":"%s"}]}`, imgA)

		ctx1, _ := e2eCtxWithGin("")
		r1, err := runResponsesTurnE2E(t, exec, ctx1, auth, "conv-inc", false, u1)
		if err != nil {
			t.Fatalf("turn 1 error = %v", err)
		}
		waitImagePoolIdle(t, exec.imageFiles)

		seq := []string{u1}
		for _, item := range gjson.GetBytes(r1, "output").Array() {
			seq = append(seq, item.Raw)
		}
		seq = append(seq, `{"type":"message","role":"user","content":[{"type":"input_text","text":"turn2"}]}`)
		// Close the socket at the end of turn 2 so turn 3 must reconnect and resend in full.
		up.base.closeNext.Store(true)
		ctx2, _ := e2eCtxWithGin("")
		r2, err := runResponsesTurnE2E(t, exec, ctx2, auth, "conv-inc", false, seq...)
		if err != nil {
			t.Fatalf("turn 2 error = %v", err)
		}
		time.Sleep(50 * time.Millisecond)
		for _, item := range gjson.GetBytes(r2, "output").Array() {
			seq = append(seq, item.Raw)
		}
		seq = append(seq, `{"type":"message","role":"user","content":[{"type":"input_text","text":"turn3"}]}`)
		ctx3, _ := e2eCtxWithGin("")
		r3, err := runResponsesTurnE2E(t, exec, ctx3, auth, "conv-inc", false, seq...)
		if err != nil {
			t.Fatalf("turn 3 error = %v", err)
		}

		for _, item := range gjson.GetBytes(r3, "output").Array() {
			seq = append(seq, item.Raw)
		}
		seq = append(seq, `{"type":"message","role":"user","content":[{"type":"input_text","text":"turn4"}]}`)
		ctx4, _ := e2eCtxWithGin("")
		if _, err := runResponsesTurnE2E(t, exec, ctx4, auth, "conv-inc", false, seq...); err != nil {
			t.Fatalf("turn 4 error = %v", err)
		}

		msgs := up.base.websocketMessages()
		if len(msgs) != 4 {
			t.Fatalf("ws messages = %d, want 4", len(msgs))
		}
		if !strings.Contains(msgs[0].raw, imgA) || strings.Contains(msgs[0].raw, "file_id") {
			t.Fatal("turn 1 must send full inline image over websocket")
		}
		if gjson.Get(msgs[1].raw, "previous_response_id").String() != "resp_1" || strings.Contains(msgs[1].raw, imgA) || strings.Contains(msgs[1].raw, "file_id") {
			t.Fatalf("turn 2 must be incremental without old image: prev=%s", gjson.Get(msgs[1].raw, "previous_response_id").String())
		}
		if gjson.Get(msgs[2].raw, "previous_response_id").Exists() || strings.Contains(msgs[2].raw, imgA) || gjson.Get(msgs[2].raw, "input.0.content.1.file_id").String() == "" {
			t.Fatal("turn 3 must send full request using file_id after disconnect")
		}
		if gjson.Get(msgs[3].raw, "previous_response_id").String() != "resp_3" {
			t.Fatalf("turn 4 must still hit incremental matching, got prev=%s", gjson.Get(msgs[3].raw, "previous_response_id").String())
		}
		incRec3 := codexIncrementalRecordFromContext(ctx3.Value(util.ContextKeyGin).(*gin.Context))
		if incRec3["sent_bytes"].(int) >= incRec3["full_bytes"].(int) {
			t.Fatalf("turn 3 incremental record sent_bytes=%v must be < full_bytes=%v", incRec3["sent_bytes"], incRec3["full_bytes"])
		}
	})

	t.Run("first_request_fits_after_replacement", func(t *testing.T) {
		up := newImageFilesE2EUpstream(t, []string{incReplyText1}, []string{incReplyText2})
		exec, _ := newImageFilesE2EExecutor(t,
			config.CodexUpstreamIncrementalConfig{Mode: config.CodexUpstreamIncrementalOn, MaxFirstRequestMB: 1},
			config.CodexImageFilesConfig{Enabled: true, MinImageKB: 32},
		)
		auth := up.auth("auth-size", "acct-size")
		// 820 KiB raw -> ~1.09 MiB base64 (> 1 MiB MaxFirstRequestMB).
		bigImg := randomImageDataURL(20, 820<<10)
		u1 := fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_image","image_url":"%s"}]}`, bigImg)

		if _, err := runResponsesTurnE2E(t, exec, incCtx(), auth, "conv-size", false, u1); err != nil {
			t.Fatalf("turn 1 error = %v", err)
		}
		waitImagePoolIdle(t, exec.imageFiles)
		if conns, ws, httpN := up.base.counts(); conns != 0 || ws != 0 || httpN != 1 {
			t.Fatalf("turn 1 counts conns=%d ws=%d http=%d, want HTTP fallback", conns, ws, httpN)
		}

		if _, err := runResponsesTurnE2E(t, exec, incCtx(), auth, "conv-size", false, u1, `{"type":"message","role":"user","content":[{"type":"input_text","text":"again"}]}`); err != nil {
			t.Fatalf("turn 2 error = %v", err)
		}
		if conns, ws, httpN := up.base.counts(); conns != 1 || ws != 1 || httpN != 1 {
			t.Fatalf("turn 2 counts conns=%d ws=%d http=%d, want websocket after file_id replacement", conns, ws, httpN)
		}
		msgs := up.base.websocketMessages()
		if gjson.Get(msgs[0].raw, "input.0.content.0.file_id").String() == "" || strings.Contains(msgs[0].raw, bigImg) {
			t.Fatal("turn 2 websocket request did not replace the large image with file_id")
		}
	})
}

func TestCodexImageFilesE2E_Rejections(t *testing.T) {
	t.Run("http_rejection_resends_inline_and_pauses_30m", func(t *testing.T) {
		up := newImageFilesE2EUpstream(t, []string{incReplyText1}, []string{incReplyText2}, []string{incReplyText3})
		exec, clock := newImageFilesE2EExecutor(t,
			config.CodexUpstreamIncrementalConfig{Mode: config.CodexUpstreamIncrementalOff},
			config.CodexImageFilesConfig{Enabled: true, MinImageKB: 32},
		)
		auth := up.auth("auth-hrej", "acct-hrej")
		imgA := randomImageDataURL(30, 36<<10)
		u1 := fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_image","image_url":"%s"}]}`, imgA)

		if _, err := runResponsesTurnE2E(t, exec, incCtx(), auth, "conv-hrej", false, u1); err != nil {
			t.Fatalf("seed turn error = %v", err)
		}
		waitImagePoolIdle(t, exec.imageFiles)

		var rejectedOnce atomic.Bool
		up.mu.Lock()
		up.httpResponder = func(w http.ResponseWriter, r *http.Request, body string) bool {
			if strings.Contains(body, `"file_id":"file_e2e_`) && rejectedOnce.CompareAndSwap(false, true) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(codexDeadFileBody))
				return true
			}
			return false
		}
		up.mu.Unlock()

		ctx2, _ := e2eCtxWithGin("")
		reply, err := runResponsesTurnE2E(t, exec, ctx2, auth, "conv-hrej", false, u1)
		if err != nil || gjson.GetBytes(reply, "output.0.content.0.text").String() != "There is a.txt." {
			t.Fatalf("turn 2 reply=%s err=%v, want normal reply after resend", reply, err)
		}
		bodies := up.httpBodies()
		if len(bodies) != 3 || !strings.Contains(bodies[1], `"file_id":"file_e2e_`) || !strings.Contains(bodies[2], imgA) {
			t.Fatalf("expected [inline, file_id->400, inline_retry], got %d bodies", len(bodies))
		}
		detail2 := buildRequestDetailContent(ctx2)
		if !gjson.Get(detail2, "codex_image_files.rejected").Bool() || strings.Contains(detail2, "file_e2e_") {
			t.Fatalf("turn 2 detail unexpected: %s", detail2)
		}

		createsBefore, _, _ := up.fileCounts()
		clock.Advance(10 * time.Minute)
		if _, err := runResponsesTurnE2E(t, exec, incCtx(), auth, "conv-hrej", false, u1); err != nil {
			t.Fatalf("turn 3 error = %v", err)
		}
		waitImagePoolIdle(t, exec.imageFiles)
		createsAfter, _, _ := up.fileCounts()
		if createsAfter != createsBefore || !strings.Contains(up.httpBodies()[3], imgA) {
			t.Fatalf("within 30m pause, expected no replacement and no upload: creates %d->%d", createsBefore, createsAfter)
		}
	})

	t.Run("websocket_rejection_resends_same_conn", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			refusal string
		}{
			{"with_status_and_type", `{"type":"error","status":400,"error":{"type":"invalid_request_error","code":"invalid_value","message":"Failed to download file. File URL is invalid."}}`},
			{"without_status_and_type", `{"type":"error","error":{"code":"invalid_value","message":"Failed to download file. File URL is invalid."}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				up := newImageFilesE2EUpstream(t, []string{incReplyText1}, []string{incReplyText2})
				exec, _ := newImageFilesE2EExecutor(t,
					config.CodexUpstreamIncrementalConfig{Mode: config.CodexUpstreamIncrementalOn},
					config.CodexImageFilesConfig{Enabled: true, MinImageKB: 32},
				)
				auth := up.auth("auth-wrej", "acct-wrej")
				imgA := randomImageDataURL(31, 36<<10)
				u1 := fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_image","image_url":"%s"}]}`, imgA)

				if _, err := runResponsesTurnE2E(t, exec, incCtx(), auth, "conv-wrej-1", false, u1); err != nil {
					t.Fatalf("seed turn error = %v", err)
				}
				waitImagePoolIdle(t, exec.imageFiles)
				exec.incremental.closeAll()

				refusal := tc.refusal
				up.base.errorNext.Store(&refusal)
				reply, err := runResponsesTurnE2E(t, exec, incCtx(), auth, "conv-wrej-2", false, u1)
				if err != nil || gjson.GetBytes(reply, "output.0.content.0.text").String() != "There is a.txt." {
					t.Fatalf("ws retry reply=%s err=%v", reply, err)
				}
				msgs := up.base.websocketMessages()
				if len(msgs) != 3 || msgs[1].conn != msgs[2].conn || !strings.Contains(msgs[1].raw, `"file_id":"file_e2e_`) || !strings.Contains(msgs[2].raw, imgA) {
					t.Fatalf("expected same-conn inline retry: len=%d", len(msgs))
				}
			})
		}
	})

	t.Run("websocket_rejection_after_turn_cap_reuses_new_conn", func(t *testing.T) {
		up := newImageFilesE2EUpstream(t, []string{incReplyText1}, []string{incReplyText2}, []string{incReplyText3})
		exec, _ := newImageFilesE2EExecutor(t,
			config.CodexUpstreamIncrementalConfig{Mode: config.CodexUpstreamIncrementalOn, ConnMaxTurns: 1},
			config.CodexImageFilesConfig{Enabled: true, MinImageKB: 32},
		)
		auth := up.auth("auth-wcap", "acct-wcap")
		// Disable the image generation bridge so it does not toggle tools.0.action
		// between "edit" and "generate" across turns and mask ConnMaxTurns.
		auth.Metadata[metadataKeyCodexImageGenerationBridge] = false
		imgA := randomImageDataURL(34, 36<<10)
		u1 := fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_image","image_url":"%s"}]}`, imgA)

		r1, err := runResponsesTurnE2E(t, exec, incCtx(), auth, "conv-wcap", false, u1)
		if err != nil {
			t.Fatalf("turn 1 error = %v", err)
		}
		waitImagePoolIdle(t, exec.imageFiles)
		seq := []string{u1}
		for _, item := range gjson.GetBytes(r1, "output").Array() {
			seq = append(seq, item.Raw)
		}
		ctx2, gin2 := e2eCtxWithGin("")
		r2, err := runResponsesTurnE2E(t, exec, ctx2, auth, "conv-wcap", false, append(seq, `{"type":"message","role":"user","content":[{"type":"input_text","text":"t2"}]}`)...)
		if err != nil {
			t.Fatalf("turn 2 error = %v", err)
		}
		seq = append(seq, `{"type":"message","role":"user","content":[{"type":"input_text","text":"t2"}]}`)
		for _, item := range gjson.GetBytes(r2, "output").Array() {
			seq = append(seq, item.Raw)
		}
		refusal := `{"type":"error","error":{"code":"invalid_value","message":"Failed to download file. File URL is invalid."}}`
		up.base.errorNext.Store(&refusal)
		ctx3, gin3 := e2eCtxWithGin("")
		r3, err := runResponsesTurnE2E(t, exec, ctx3, auth, "conv-wcap", false, append(seq, `{"type":"message","role":"user","content":[{"type":"input_text","text":"t3"}]}`)...)
		if err != nil || gjson.GetBytes(r3, "output.0.content.0.text").String() != "Bye." {
			t.Fatalf("turn 3 reply=%s err=%v", r3, err)
		}
		conns, ws, httpN := up.base.counts()
		msgs := up.base.websocketMessages()
		rec2, rec3 := codexIncrementalRecordFromContext(gin2), codexIncrementalRecordFromContext(gin3)
		if rec2["result"] != "hit" || rec3["reason"] != "connection_max_turns" || rec3["retried"] != "image_file_rejected" {
			t.Fatalf("unexpected records rec2=%+v rec3=%+v", rec2, rec3)
		}
		if conns != 2 || ws != 4 || httpN != 0 {
			t.Fatalf("counts conns=%d ws=%d http=%d, want 2 conns, 4 ws msgs, 0 http", conns, ws, httpN)
		}
		if msgs[2].conn != 2 || msgs[3].conn != 2 || !strings.Contains(msgs[2].raw, `"file_id":"file_e2e_`) || !strings.Contains(msgs[3].raw, imgA) {
			t.Fatalf("expected retry on conn 2: c2=%d c3=%d", msgs[2].conn, msgs[3].conn)
		}
	})

	t.Run("client_bad_file_id_without_replacement", func(t *testing.T) {
		up := newImageFilesE2EUpstream(t, []string{incReplyText1})
		exec, _ := newImageFilesE2EExecutor(t,
			config.CodexUpstreamIncrementalConfig{Mode: config.CodexUpstreamIncrementalOff},
			config.CodexImageFilesConfig{Enabled: true, MinImageKB: 32},
		)
		auth := up.auth("auth-cbad", "acct-cbad")
		up.mu.Lock()
		up.httpResponder = func(w http.ResponseWriter, r *http.Request, body string) bool {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(codexDeadFileBody))
			return true
		}
		up.mu.Unlock()

		imgNew := randomImageDataURL(32, 36<<10)
		item := fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_image","file_id":"file_client_bad"},{"type":"input_image","image_url":"%s"}]}`, imgNew)
		_, err := runResponsesTurnE2E(t, exec, incCtx(), auth, "conv-cbad", false, item)
		var st interface{ StatusCode() int }
		if !errors.As(err, &st) || st.StatusCode() != http.StatusBadRequest {
			t.Fatalf("expected 400 error, got %v", err)
		}
		if len(up.httpBodies()) != 1 {
			t.Fatalf("expected 1 upstream call without retry, got %d", len(up.httpBodies()))
		}
	})

	t.Run("client_bad_file_id_with_replacement_does_not_mark_rejected", func(t *testing.T) {
		up := newImageFilesE2EUpstream(t, []string{incReplyText1}, []string{incReplyText2})
		exec, _ := newImageFilesE2EExecutor(t,
			config.CodexUpstreamIncrementalConfig{Mode: config.CodexUpstreamIncrementalOff},
			config.CodexImageFilesConfig{Enabled: true, MinImageKB: 32},
		)
		auth := up.auth("auth-cboth", "acct-cboth")
		imgA := randomImageDataURL(33, 36<<10)
		itemA := fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_image","image_url":"%s"}]}`, imgA)

		if _, err := runResponsesTurnE2E(t, exec, incCtx(), auth, "conv-cboth", false, itemA); err != nil {
			t.Fatalf("seed turn error = %v", err)
		}
		waitImagePoolIdle(t, exec.imageFiles)

		up.mu.Lock()
		up.httpResponder = func(w http.ResponseWriter, r *http.Request, body string) bool {
			if strings.Contains(body, "file_client_bad") {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(codexDeadFileBody))
				return true
			}
			return false
		}
		up.mu.Unlock()

		ctx2, _ := e2eCtxWithGin("")
		badItem := `{"type":"message","role":"user","content":[{"type":"input_image","file_id":"file_client_bad"}]}`
		_, err := runResponsesTurnE2E(t, exec, ctx2, auth, "conv-cboth", false, itemA, badItem)
		var st interface{ StatusCode() int }
		if !errors.As(err, &st) || st.StatusCode() != http.StatusBadRequest {
			t.Fatalf("expected 400 error, got %v", err)
		}
		if len(up.httpBodies()) != 3 {
			t.Fatalf("expected [seed, replaced->400, inline->400], got %d bodies", len(up.httpBodies()))
		}
		if gjson.Get(buildRequestDetailContent(ctx2), "codex_image_files.rejected").Bool() {
			t.Fatal("client dead file id must not mark our uploaded file id rejected")
		}
		// Next turn with only imgA must still reuse the cached file_id.
		if _, err := runResponsesTurnE2E(t, exec, incCtx(), auth, "conv-cboth", false, itemA); err != nil {
			t.Fatalf("turn 3 error = %v", err)
		}
		if !strings.Contains(up.httpBodies()[3], `"file_id":"file_e2e_`) || strings.Contains(up.httpBodies()[3], imgA) {
			t.Fatal("cached file_id should remain active when resend still returned client's dead file error")
		}
	})
}

func TestCodexImageFilesE2E_FileFailureIsolationAndGuards(t *testing.T) {
	t.Run("files_429_and_500_do_not_break_chat", func(t *testing.T) {
		for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError} {
			t.Run(fmt.Sprintf("status_%d", status), func(t *testing.T) {
				up := newImageFilesE2EUpstream(t, []string{incReplyText1})
				up.filesStatus = status
				exec, _ := newImageFilesE2EExecutor(t,
					config.CodexUpstreamIncrementalConfig{Mode: config.CodexUpstreamIncrementalOff},
					config.CodexImageFilesConfig{Enabled: true, MinImageKB: 32},
				)
				auth := up.auth(fmt.Sprintf("auth-fail-%d", status), "acct-fail")
				u1 := fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_image","image_url":"%s"}]}`, randomImageDataURL(40+int64(status), 36<<10))
				for i := 0; i < 3; i++ {
					if _, err := runResponsesTurnE2E(t, exec, incCtx(), auth, "conv-fail", false, u1); err != nil {
						t.Fatalf("turn %d failed: %v", i, err)
					}
					waitImagePoolIdle(t, exec.imageFiles)
				}
				creates, _, _ := up.fileCounts()
				if creates != 1 {
					t.Fatalf("expected 1 file create attempt before pause, got %d", creates)
				}
			})
		}
	})

	t.Run("different_account_never_reuses_file_id", func(t *testing.T) {
		up := newImageFilesE2EUpstream(t, []string{incReplyText1})
		exec, _ := newImageFilesE2EExecutor(t,
			config.CodexUpstreamIncrementalConfig{Mode: config.CodexUpstreamIncrementalOff},
			config.CodexImageFilesConfig{Enabled: true, MinImageKB: 32},
		)
		authA := up.auth("auth-acct-a", "acct-a")
		authB := up.auth("auth-acct-b", "acct-b")
		img := randomImageDataURL(50, 36<<10)
		u1 := fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_image","image_url":"%s"}]}`, img)

		if _, err := runResponsesTurnE2E(t, exec, incCtx(), authA, "conv-iso", false, u1); err != nil {
			t.Fatalf("authA turn error = %v", err)
		}
		waitImagePoolIdle(t, exec.imageFiles)
		if _, err := runResponsesTurnE2E(t, exec, incCtx(), authB, "conv-iso", false, u1); err != nil {
			t.Fatalf("authB turn error = %v", err)
		}
		waitImagePoolIdle(t, exec.imageFiles)
		bodies := up.httpBodies()
		if !strings.Contains(bodies[1], img) || strings.Contains(bodies[1], "file_id") {
			t.Fatal("account B reused account A's file_id")
		}
	})

	t.Run("disabled_disallowed_key_and_apikey_channel", func(t *testing.T) {
		img := randomImageDataURL(60, 36<<10)
		u1 := fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_image","image_url":"%s"}]}`, img)

		// Baseline: disabled.
		upOff := newImageFilesE2EUpstream(t, []string{incReplyText1})
		execOff, _ := newImageFilesE2EExecutor(t,
			config.CodexUpstreamIncrementalConfig{Mode: config.CodexUpstreamIncrementalOff},
			config.CodexImageFilesConfig{Enabled: false},
		)
		if _, err := runResponsesTurnE2E(t, execOff, incCtx(), upOff.auth("auth-g", "acct-g"), "conv-g", false, u1); err != nil {
			t.Fatalf("baseline error = %v", err)
		}
		waitImagePoolIdle(t, execOff.imageFiles)
		if c, _, _ := upOff.fileCounts(); c != 0 {
			t.Fatalf("disabled called files endpoint %d times", c)
		}
		baselineBody := upOff.httpBodies()[0]

		// Disallowed downstream key.
		otherHash := sha256.Sum256([]byte("sk-other-key"))
		upDeny := newImageFilesE2EUpstream(t, []string{incReplyText1})
		execDeny, _ := newImageFilesE2EExecutor(t,
			config.CodexUpstreamIncrementalConfig{Mode: config.CodexUpstreamIncrementalOff},
			config.CodexImageFilesConfig{Enabled: true, AllowKeys: []string{"sha256:" + hex.EncodeToString(otherHash[:])}},
		)
		if _, err := runResponsesTurnE2E(t, execDeny, incCtx(), upDeny.auth("auth-g", "acct-g"), "conv-g", false, u1); err != nil {
			t.Fatalf("disallowed key error = %v", err)
		}
		waitImagePoolIdle(t, execDeny.imageFiles)
		if c, _, _ := upDeny.fileCounts(); c != 0 || !canonicalJSONEqual(upDeny.httpBodies()[0], baselineBody) || strings.Contains(upDeny.httpBodies()[0], "file_id") {
			t.Fatalf("disallowed key differed from disabled baseline: creates=%d", c)
		}

		// API key channel: compare enabled vs disabled on identical API key auth.
		apiAuth := func(u *imageFilesE2EUpstream) *cliproxyauth.Auth {
			a := u.auth("auth-api", "acct-api")
			a.Attributes["api_key"] = "sk-upstream-api-key"
			return a
		}
		upAPIOff := newImageFilesE2EUpstream(t, []string{incReplyText1})
		execAPIOff, _ := newImageFilesE2EExecutor(t,
			config.CodexUpstreamIncrementalConfig{Mode: config.CodexUpstreamIncrementalOff},
			config.CodexImageFilesConfig{Enabled: false},
		)
		if _, err := runResponsesTurnE2E(t, execAPIOff, incCtx(), apiAuth(upAPIOff), "conv-api", false, u1); err != nil {
			t.Fatalf("api key baseline error = %v", err)
		}
		upAPIOn := newImageFilesE2EUpstream(t, []string{incReplyText1})
		execAPIOn, _ := newImageFilesE2EExecutor(t,
			config.CodexUpstreamIncrementalConfig{Mode: config.CodexUpstreamIncrementalOff},
			config.CodexImageFilesConfig{Enabled: true},
		)
		if _, err := runResponsesTurnE2E(t, execAPIOn, incCtx(), apiAuth(upAPIOn), "conv-api", false, u1); err != nil {
			t.Fatalf("api key enabled error = %v", err)
		}
		waitImagePoolIdle(t, execAPIOn.imageFiles)
		if c, _, _ := upAPIOn.fileCounts(); c != 0 || !canonicalJSONEqual(upAPIOn.httpBodies()[0], upAPIOff.httpBodies()[0]) || strings.Contains(upAPIOn.httpBodies()[0], "file_id") {
			t.Fatalf("api key channel touched files endpoint (%d) or changed body", c)
		}
	})
}

func canonicalJSONEqual(a, b string) bool {
	var va, vb any
	if err := json.Unmarshal([]byte(a), &va); err != nil {
		return false
	}
	if err := json.Unmarshal([]byte(b), &vb); err != nil {
		return false
	}
	ja, err := json.Marshal(va)
	if err != nil {
		return false
	}
	jb, err := json.Marshal(vb)
	if err != nil {
		return false
	}
	return bytes.Equal(ja, jb)
}

func TestCodexImageFilesE2E_MidStreamFailureRecordsRejection(t *testing.T) {
	for _, tc := range []struct {
		name  string
		event string
	}{
		{"with_type", `{"type":"response.failed","response":{"error":{"code":"invalid_value","type":"invalid_request_error","message":"Failed to download file. File URL is invalid."}}}`},
		{"without_type", `{"type":"response.failed","response":{"error":{"code":"invalid_value","message":"Failed to download file. File URL is invalid."}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up := newImageFilesE2EUpstream(t, []string{incReplyText1}, []string{incReplyText2})
			exec, _ := newImageFilesE2EExecutor(t,
				config.CodexUpstreamIncrementalConfig{Mode: config.CodexUpstreamIncrementalOn},
				config.CodexImageFilesConfig{Enabled: true, MinImageKB: 32},
			)
			auth := up.auth("auth-mid", "acct-mid")
			imgA := randomImageDataURL(70, 36<<10)
			u1 := fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_image","image_url":"%s"}]}`, imgA)

			if _, err := runResponsesTurnE2E(t, exec, incCtx(), auth, "conv-mid-1", false, u1); err != nil {
				t.Fatalf("seed turn error = %v", err)
			}
			waitImagePoolIdle(t, exec.imageFiles)
			exec.incremental.closeAll()

			ctx := incCtx()
			execCtx := &ExecutionContext{Context: ctx, Auth: auth, SourceFormat: sdktranslator.FromString("openai-response")}
			turn := exec.beginCodexIncrementalTurn(execCtx, []byte(`{"model":"gpt-5.4","prompt_cache_key":"conv-mid-2","input":[`+u1+`]}`))
			httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, up.server.URL+"/backend-api/codex/responses", nil)
			if err != nil {
				t.Fatal(err)
			}
			imgTurn := exec.beginCodexImageFilesTurn(execCtx, httpReq, turn.cur.body)
			if _, refs := imgTurn.prepareFull(); len(refs) != 1 {
				t.Fatalf("expected 1 replaced ref, got %d", len(refs))
			}
			_, _ = io.ReadAll(&codexIncrementalBody{ctx: ctx, turn: turn, pending: [][]byte{[]byte(tc.event)}, imageFiles: imgTurn})
			if got := exec.imageFiles.lookup(auth, []codexInlineImage{{digest: findCodexInlineImages(turn.cur.body)[0].digest}}); len(got) != 0 {
				t.Fatalf("mid-stream dead file failure must forget the id and pause, got %+v", got)
			}
		})
	}
}
