package executor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// executeViaStreamEndpoint serves a non-streaming request by calling the
// upstream's streaming endpoint and assembling the chunks into one response.
//
// Named for what it does rather than for claude, which is all it used to serve:
// the endpoint choice is about which upstream path actually works, not about
// which model family asked.
func (e *AntigravityExecutor) executeViaStreamEndpoint(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (resp cliproxyexecutor.Response, err error) {
	if ctx == nil {
		ctx = context.Background()
	}

	token, updatedAuth, errToken := e.ensureAccessToken(ctx, auth)
	if errToken != nil {
		return resp, errToken
	}
	if updatedAuth != nil {
		auth = updatedAuth
	}
	auth, errProject := e.withRequestProject(ctx, auth, token)
	if errProject != nil {
		return resp, errProject
	}

	execCtx := e.newAntigravityExecutionContext(ctx, auth, req, opts, true)
	reporter := execCtx.Reporter()
	defer reporter.trackFailure(execCtx.Context, &err)
	translated, err := e.buildAntigravityPayload(execCtx)
	if err != nil {
		return resp, err
	}

	baseURLs := antigravityBaseURLFallbackOrder(auth)
	httpClient := execCtx.HTTPClient(0)
	recorder := execCtx.Recorder()

	attempts := antigravityRetryAttempts(auth, e.cfg)
	var locationGate antigravityLocationGateBudget
	sessionGeneration := 0
	sessionBumpsLeft := antigravitySessionBumpMaxAttempts

attemptLoop:
	for attempt := 0; attempt < attempts; attempt++ {
		var lastStatus int
		var lastBody []byte
		var lastErr error

		for idx, baseURL := range baseURLs {
			streamCtx, idle := newStreamIdleAttempt(execCtx.Context, e.cfg)
			httpReq, requestBody, errReq := e.buildRequest(streamCtx, auth, token, execCtx.BaseModel, translated, true, opts.Alt, baseURL, sessionGeneration)
			if errReq != nil {
				idle.Release()
				err = errReq
				return resp, err
			}
			recorder.RecordRequest(httpReq.URL.String(), httpReq.Method, httpReq.Header.Clone(), requestBody)

			httpResp, errDo := httpClient.Do(httpReq)
			if errDo != nil {
				idle.Release()
				recorder.RecordResponseError(errDo)
				if errors.Is(errDo, context.Canceled) || errors.Is(errDo, context.DeadlineExceeded) {
					return resp, errDo
				}
				lastStatus = 0
				lastBody = nil
				lastErr = errDo
				if idx+1 < len(baseURLs) {
					log.Debugf("antigravity executor: request error on base url %s, retrying with fallback base url: %s", baseURL, baseURLs[idx+1])
					continue
				}
				err = errDo
				return resp, err
			}
			recorder.RecordResponseMetadata(httpResp.StatusCode, httpResp.Header.Clone())
			if httpResp.StatusCode < http.StatusOK || httpResp.StatusCode >= http.StatusMultipleChoices {
				bodyBytes, errRead := func() ([]byte, error) {
					return readUpstreamErrorBody(e.Identifier(), httpResp.Body), nil
				}()
				if errClose := httpResp.Body.Close(); errClose != nil {
					log.Errorf("antigravity executor: close response body error: %v", errClose)
				}
				idle.Release()
				if errRead != nil {
					recorder.RecordResponseError(errRead)
					if errors.Is(errRead, context.Canceled) || errors.Is(errRead, context.DeadlineExceeded) {
						err = errRead
						return resp, err
					}
					if errCtx := execCtx.Context.Err(); errCtx != nil {
						err = errCtx
						return resp, err
					}
					lastStatus = 0
					lastBody = nil
					lastErr = errRead
					if idx+1 < len(baseURLs) {
						log.Debugf("antigravity executor: read error on base url %s, retrying with fallback base url: %s", baseURL, baseURLs[idx+1])
						continue
					}
					err = errRead
					return resp, err
				}
				recorder.AppendResponseChunk(bodyBytes)
				if antigravityShouldRetrySandboxLockdown(httpResp.StatusCode, bodyBytes) {
					if idx+1 < len(baseURLs) {
						if lastStatus == 0 && lastErr == nil {
							lastStatus = httpResp.StatusCode
							lastBody = append([]byte(nil), bodyBytes...)
						}
						log.Debugf("antigravity executor: sandbox lockdown 403 on base url %s, retrying with fallback base url: %s", baseURL, baseURLs[idx+1])
						continue
					}
					if lastErr != nil {
						err = lastErr
						return resp, err
					}
					if lastStatus != 0 && !antigravityShouldRetrySandboxLockdown(lastStatus, lastBody) {
						httpResp.StatusCode = lastStatus
						bodyBytes = lastBody
					} else {
						err = statusErr{code: httpResp.StatusCode, msg: string(bodyBytes)}
						return resp, err
					}
				} else {
					lastStatus = httpResp.StatusCode
					lastBody = append([]byte(nil), bodyBytes...)
					lastErr = nil
				}
				// A long tool-loop eventually pushes the server-side session past
				// the 1,048,576-token ceiling, after which every request on that
				// session id fails 400. Rotate the session id and retry on a fresh
				// upstream session. This is a recovery, not a capacity retry, so it
				// keeps its own budget (sessionBumpsLeft) and does not consume an
				// attempt.
				if sessionBumpsLeft > 0 && antigravityShouldBumpSession(httpResp.StatusCode, bodyBytes) {
					sessionGeneration++
					sessionBumpsLeft--
					attempt--
					log.Debugf("antigravity executor: session input exceeds the 1M ceiling for model %s, rotating session id (generation %d) and retrying on a fresh session", execCtx.BaseModel, sessionGeneration)
					continue attemptLoop
				}
				// 429 is an account-level RESOURCE_EXHAUSTED signal, not a
				// host-specific hiccup: see antigravity_executor.go for the
				// production trace that motivated dropping this fallback.
				//
				// The location gate is the opposite: it is a per-attempt draw
				// (antigravityShouldRetryHost), so the next host and the next
				// attempt are both worth taking before failing the client —
				// within the antigravityLocationGateMaxAttempts budget, so an
				// account that is really blocked still fails fast.
				retryNoCapacity := antigravityShouldRetryNoCapacity(httpResp.StatusCode, bodyBytes)
				retryLocation := !retryNoCapacity && antigravityShouldRetryHost(httpResp.StatusCode, bodyBytes)
				if retryNoCapacity || retryLocation {
					if idx+1 < len(baseURLs) {
						log.Debugf("antigravity executor: retryable upstream status %d on base url %s, retrying with fallback base url: %s", httpResp.StatusCode, baseURL, baseURLs[idx+1])
						continue
					}
					if retryLocation && !locationGate.consume() {
						log.Debugf("antigravity executor: location gate persisted across %d attempts for model %s, failing fast", antigravityLocationGateMaxAttempts, execCtx.BaseModel)
					} else if attempt+1 < attempts {
						delay := antigravityNoCapacityRetryDelay(attempt)
						log.Debugf("antigravity executor: retryable upstream status %d for model %s, retrying in %s (attempt %d/%d)", httpResp.StatusCode, execCtx.BaseModel, delay, attempt+1, attempts)
						if errWait := antigravityWait(ctx, delay); errWait != nil {
							return resp, errWait
						}
						continue attemptLoop
					}
				}
				sErr := statusErr{code: httpResp.StatusCode, msg: string(bodyBytes)}
				if httpResp.StatusCode == http.StatusTooManyRequests {
					if retryAfter, parseErr := parseRetryDelay(bodyBytes); parseErr == nil && retryAfter != nil {
						sErr.retryAfter = retryAfter
					}
				}
				err = sErr
				return resp, err
			}

			httpResp.Body = idle.Wrap(httpResp.Body)
			reporter.setInputContent(string(req.Payload))
			reopener := antigravityReopener{
				executor:          e,
				ctx:               execCtx.Context,
				cfg:               e.cfg,
				auth:              auth,
				token:             token,
				model:             execCtx.BaseModel,
				alt:               opts.Alt,
				payload:           translated,
				baseURLs:          append(append([]string(nil), baseURLs[idx:]...), baseURLs[:idx]...),
				client:            httpClient,
				recorder:          recorder,
				sessionGeneration: sessionGeneration,
			}

			// Nothing has reached the client yet, so an answer that ends in a
			// malformed call before any output is simply discarded and asked again.
			var buffer bytes.Buffer
			current := httpResp
			for retry := 0; ; retry++ {
				buffer.Reset()
				mayRetry := retry < antigravityMalformedCallRetries
				malformed, errRead := e.collectAntigravityStream(execCtx, reporter, current, &buffer, mayRetry)
				if errRead != nil {
					return resp, errRead
				}
				if !malformed {
					break
				}
				log.Warnf("antigravity executor: %s for model %s before any output, re-requesting (%d/%d)", geminiFinishMalformedFunctionCall, execCtx.BaseModel, retry+1, antigravityMalformedCallRetries)
				next, errOpen := reopener.open() //nolint:bodyclose // collectAntigravityStream closes it on the next pass.
				if errOpen != nil {
					log.Warnf("antigravity executor: re-request after %s failed: %v", geminiFinishMalformedFunctionCall, errOpen)
					break
				}
				current = next
			}
			resp = cliproxyexecutor.Response{Payload: e.convertStreamToNonStream(buffer.Bytes())}

			reporter.publishWithContent(execCtx.Context, parseAntigravityUsage(resp.Payload), string(req.Payload), string(resp.Payload))
			var param any
			converted := sdktranslator.TranslateNonStream(execCtx.Context, execCtx.Execution.TargetFormat, execCtx.SourceFormat, req.Model, execCtx.OriginalPayload, translated, resp.Payload, &param)
			resp = cliproxyexecutor.Response{Payload: []byte(converted), Headers: httpResp.Header.Clone()}
			reporter.ensurePublished(execCtx.Context)

			return resp, nil
		}

		switch {
		case lastStatus != 0:
			sErr := statusErr{code: lastStatus, msg: string(lastBody)}
			if lastStatus == http.StatusTooManyRequests {
				if retryAfter, parseErr := parseRetryDelay(lastBody); parseErr == nil && retryAfter != nil {
					sErr.retryAfter = retryAfter
				}
			}
			err = sErr
		case lastErr != nil:
			err = lastErr
		default:
			err = statusErr{code: http.StatusServiceUnavailable, msg: "antigravity executor: no base url available"}
		}
		return resp, err
	}

	return resp, err
}

// collectAntigravityStream reads one upstream SSE response into buffer, one JSON
// payload per line. With mayRetry set it reports a malformed-call finish that
// came before any visible output; that answer's usage is not published, since
// the reporter records once and the retried answer is the one served.
func (e *AntigravityExecutor) collectAntigravityStream(execCtx *ExecutionContext, reporter *usageReporter, resp *http.Response, buffer *bytes.Buffer, mayRetry bool) (malformed bool, err error) {
	recorder := execCtx.Recorder()
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Errorf("antigravity executor: close response body error: %v", errClose)
		}
	}()
	var guard geminiMalformedCallGuard
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(nil, streamScannerBuffer)
	for scanner.Scan() {
		line := scanner.Bytes()
		recorder.AppendResponseChunk(line)
		reporter.appendOutputChunk(line)

		line = FilterSSEUsageMetadata(line)

		payload := jsonPayload(line)
		if payload == nil {
			continue
		}
		if mayRetry && guard.observe(payload) {
			// Kept in the buffer so the answer still terminates if the retry
			// cannot be opened; a successful retry resets the buffer.
			_, _ = buffer.Write(payload)
			_, _ = buffer.Write([]byte("\n"))
			return true, nil
		}

		if detail, ok := parseAntigravityStreamUsage(payload); ok {
			reporter.publish(execCtx.Context, detail)
		}

		_, _ = buffer.Write(payload)
		_, _ = buffer.Write([]byte("\n"))
	}
	if errScan := scanner.Err(); errScan != nil {
		recorder.RecordResponseError(errScan)
		reporter.publishFailure(execCtx.Context)
		return false, errScan
	}
	reporter.ensurePublished(execCtx.Context)
	return false, nil
}

func (e *AntigravityExecutor) convertStreamToNonStream(stream []byte) []byte {
	responseTemplate := ""
	var traceID string
	var finishReason string
	var finishMessage string
	var modelVersion string
	var responseID string
	var role string
	var usageRaw string
	parts := make([]map[string]interface{}, 0)
	var pendingKind string
	var pendingText strings.Builder
	var pendingThoughtSig string

	flushPending := func() {
		if pendingKind == "" {
			return
		}
		text := pendingText.String()
		switch pendingKind {
		case "text":
			if strings.TrimSpace(text) == "" {
				pendingKind = ""
				pendingText.Reset()
				pendingThoughtSig = ""
				return
			}
			parts = append(parts, map[string]interface{}{"text": text})
		case "thought":
			if strings.TrimSpace(text) == "" && pendingThoughtSig == "" {
				pendingKind = ""
				pendingText.Reset()
				pendingThoughtSig = ""
				return
			}
			part := map[string]interface{}{"thought": true}
			part["text"] = text
			if pendingThoughtSig != "" {
				part["thoughtSignature"] = pendingThoughtSig
			}
			parts = append(parts, part)
		}
		pendingKind = ""
		pendingText.Reset()
		pendingThoughtSig = ""
	}

	normalizePart := func(partResult gjson.Result) map[string]interface{} {
		var m map[string]interface{}
		_ = json.Unmarshal([]byte(partResult.Raw), &m)
		if m == nil {
			m = map[string]interface{}{}
		}
		sig := partResult.Get("thoughtSignature").String()
		if sig == "" {
			sig = partResult.Get("thought_signature").String()
		}
		if sig != "" {
			m["thoughtSignature"] = sig
			delete(m, "thought_signature")
		}
		if inlineData, ok := m["inline_data"]; ok {
			m["inlineData"] = inlineData
			delete(m, "inline_data")
		}
		return m
	}

	for _, line := range bytes.Split(stream, []byte("\n")) {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 || !gjson.ValidBytes(trimmed) {
			continue
		}

		root := gjson.ParseBytes(trimmed)
		responseNode := root.Get("response")
		if !responseNode.Exists() {
			if root.Get("candidates").Exists() {
				responseNode = root
			} else {
				continue
			}
		}
		responseTemplate = responseNode.Raw

		if traceResult := root.Get("traceId"); traceResult.Exists() && traceResult.String() != "" {
			traceID = traceResult.String()
		}

		if roleResult := responseNode.Get("candidates.0.content.role"); roleResult.Exists() {
			role = roleResult.String()
		}

		if finishResult := responseNode.Get("candidates.0.finishReason"); finishResult.Exists() && finishResult.String() != "" {
			finishReason = finishResult.String()
			finishMessage = responseNode.Get("candidates.0.finishMessage").String()
		}

		if modelResult := responseNode.Get("modelVersion"); modelResult.Exists() && modelResult.String() != "" {
			modelVersion = modelResult.String()
		}
		if responseIDResult := responseNode.Get("responseId"); responseIDResult.Exists() && responseIDResult.String() != "" {
			responseID = responseIDResult.String()
		}
		if usageResult := responseNode.Get("usageMetadata"); usageResult.Exists() {
			usageRaw = usageResult.Raw
		} else if usageMetadataResult := root.Get("usageMetadata"); usageMetadataResult.Exists() {
			usageRaw = usageMetadataResult.Raw
		}

		if partsResult := responseNode.Get("candidates.0.content.parts"); partsResult.IsArray() {
			for _, part := range partsResult.Array() {
				hasFunctionCall := part.Get("functionCall").Exists()
				hasInlineData := part.Get("inlineData").Exists() || part.Get("inline_data").Exists()
				sig := part.Get("thoughtSignature").String()
				if sig == "" {
					sig = part.Get("thought_signature").String()
				}
				text := part.Get("text").String()
				thought := part.Get("thought").Bool()

				if hasFunctionCall || hasInlineData {
					flushPending()
					parts = append(parts, normalizePart(part))
					continue
				}

				if thought || part.Get("text").Exists() {
					kind := "text"
					if thought {
						kind = "thought"
					}
					if pendingKind != "" && pendingKind != kind {
						flushPending()
					}
					pendingKind = kind
					pendingText.WriteString(text)
					if kind == "thought" && sig != "" {
						pendingThoughtSig = sig
					}
					continue
				}

				flushPending()
				parts = append(parts, normalizePart(part))
			}
		}
	}
	flushPending()

	if responseTemplate == "" {
		responseTemplate = `{"candidates":[{"content":{"role":"model","parts":[]}}]}`
	}

	partsJSON, _ := json.Marshal(parts)
	responseTemplate, _ = sjson.SetRaw(responseTemplate, "candidates.0.content.parts", string(partsJSON))
	if role != "" {
		responseTemplate, _ = sjson.Set(responseTemplate, "candidates.0.content.role", role)
	}
	if finishReason != "" {
		responseTemplate, _ = sjson.Set(responseTemplate, "candidates.0.finishReason", finishReason)
		if finishMessage != "" {
			responseTemplate, _ = sjson.Set(responseTemplate, "candidates.0.finishMessage", finishMessage)
		}
	}
	if modelVersion != "" {
		responseTemplate, _ = sjson.Set(responseTemplate, "modelVersion", modelVersion)
	}
	if responseID != "" {
		responseTemplate, _ = sjson.Set(responseTemplate, "responseId", responseID)
	}
	if usageRaw != "" {
		responseTemplate, _ = sjson.SetRaw(responseTemplate, "usageMetadata", usageRaw)
	} else if !gjson.Get(responseTemplate, "usageMetadata").Exists() {
		responseTemplate, _ = sjson.Set(responseTemplate, "usageMetadata.promptTokenCount", 0)
		responseTemplate, _ = sjson.Set(responseTemplate, "usageMetadata.candidatesTokenCount", 0)
		responseTemplate, _ = sjson.Set(responseTemplate, "usageMetadata.totalTokenCount", 0)
	}

	output := `{"response":{},"traceId":""}`
	output, _ = sjson.SetRaw(output, "response", responseTemplate)
	if traceID != "" {
		output, _ = sjson.Set(output, "traceId", traceID)
	}
	return []byte(output)
}
