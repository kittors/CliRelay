package executor

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	codexauth "github.com/router-for-me/CLIProxyAPI/v6/internal/auth/codex"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/thinking"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var dataTag = []byte("data:")

// CodexExecutor is a stateless executor for Codex (OpenAI Responses API entrypoint).
// If api_key is unavailable on auth, it falls back to legacy via ClientAdapter.
type CodexExecutor struct {
	cfg *config.Config
	// incremental replaces the process-wide chain pool (codex_incremental.go);
	// tests set it.
	incremental *codexIncrementalPool
	// imageFiles replaces the process-wide uploaded image cache
	// (codex_image_files.go); tests set it.
	imageFiles *codexImageFilePool
}

func NewCodexExecutor(cfg *config.Config) *CodexExecutor { return &CodexExecutor{cfg: cfg} }

func (e *CodexExecutor) Identifier() string { return "codex" }

// PrepareRequest injects Codex credentials into the outgoing HTTP request.
func (e *CodexExecutor) PrepareRequest(req *http.Request, auth *cliproxyauth.Auth) error {
	if req == nil {
		return nil
	}
	apiKey, _ := codexCreds(auth)
	if strings.TrimSpace(apiKey) != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	var attrs map[string]string
	if auth != nil {
		attrs = auth.Attributes
	}
	util.ApplyCustomHeadersFromAttrs(req, attrs)
	return nil
}

// HttpRequest injects Codex credentials into the request and executes it.
func (e *CodexExecutor) HttpRequest(ctx context.Context, auth *cliproxyauth.Auth, req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("codex executor: request is nil")
	}
	if ctx == nil {
		ctx = req.Context()
	}
	httpReq := req.WithContext(ctx)
	if errAdmission := enforceCodexClientAdmissionForRequest(ctx, e.cfg, auth, httpReq); errAdmission != nil {
		return nil, errAdmission
	}
	if err := e.PrepareRequest(httpReq, auth); err != nil {
		return nil, err
	}
	httpClient := newProxyAwareHTTPClient(ctx, e.cfg, auth, 0)
	return httpClient.Do(httpReq)
}

func (e *CodexExecutor) ProbeQuotaRecovery(ctx context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.QuotaProbeResult, error) {
	if auth == nil {
		return nil, fmt.Errorf("codex executor: auth is nil")
	}
	accountID := ""
	if auth.Metadata != nil {
		if v, ok := auth.Metadata["account_id"].(string); ok {
			accountID = strings.TrimSpace(v)
		}
	}
	if accountID == "" {
		return nil, fmt.Errorf("codex executor: missing account_id")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://chatgpt.com/backend-api/wham/usage", nil)
	if err != nil {
		return nil, err
	}
	apiKey, _ := codexCreds(auth)
	applyCodexHeaders(req, e.cfg, auth, apiKey, false)

	httpClient := newProxyAwareHTTPClient(ctx, e.cfg, auth, 0)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Errorf("codex executor: close quota probe body error: %v", errClose)
		}
	}()

	body, err := readUpstreamResponseBody(e.Identifier(), resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, newCodexStatusErr(resp.StatusCode, body, resp.Header)
	}
	return parseCodexQuotaProbe(body), nil
}

func (e *CodexExecutor) Execute(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (resp cliproxyexecutor.Response, err error) {
	if opts.Alt == "alpha/search" {
		return e.executeAlphaSearch(ctx, auth, req, opts)
	}
	if opts.Alt == codexImageGenerationAlt || opts.Alt == codexImageEditsAlt {
		return e.executeImageGeneration(ctx, auth, req, opts)
	}
	if opts.Alt == "responses/compact" {
		return e.executeCompact(ctx, auth, req, opts)
	}
	ctx, edits := withCodexBodyEdits(ctx)
	req, opts = maybeStripCodexHistoryDataURLImagesOnRequest(req, opts, edits)
	ctx, convergedIDs := e.prepareCodexConvergence(ctx, auth)
	execCtx := newExecutionContext(ctx, e.Identifier(), e.cfg, auth, req, opts, ExecutionOptions{
		TargetFormat: sdktranslator.FromString("codex"),
	})
	reporter := execCtx.Reporter()
	defer reporter.trackFailure(execCtx.Context, &err)

	if errAdmission := enforceCodexClientAdmission(execCtx.Context, e.cfg, auth); errAdmission != nil {
		return resp, errAdmission
	}

	apiKey, baseURL := codexCreds(auth)
	if baseURL == "" {
		baseURL = "https://chatgpt.com/backend-api/codex"
	}

	to := execCtx.Execution.TargetFormat
	body, originalTranslated, err := execCtx.TranslateRequestPairChecked(req.Payload)
	if err != nil {
		return resp, err
	}
	body, err = thinking.ApplyThinking(body, req.Model, execCtx.SourceFormat.String(), to.String(), e.Identifier())
	if err != nil {
		return resp, err
	}
	body = execCtx.ApplyPayloadConfig(body, originalTranslated)
	body = ensureTranslatedCodexModel(body, execCtx.BaseModel)
	body = sanitizeCodexResponsesRequest(body, edits)
	body = prepareCodexResponsesForUpstream(body, req.Payload, execCtx.SourceFormat, auth, baseURL, edits)
	sets := map[string][]byte{"stream": util.JSONBool(true)}
	if !gjson.GetBytes(body, "instructions").Exists() {
		// Extract system messages from original OpenAI-format payload to use as instructions.
		// This preserves system prompts injected by SystemPromptMiddleware.
		sets["instructions"] = util.JSONString(extractSystemMessagesAsInstructions(execCtx.Request.Payload))
	}
	body = util.MutateTopLevelObject(body, sets, []string{
		"previous_response_id",
		"prompt_cache_retention",
		"safety_identifier",
	})
	body = maybeEnsureCodexImageGenerationTool(body, auth, execCtx.BaseModel, codexAdmissionHeadersFromContext(execCtx.Context), edits)
	body = applyCodexConvergenceClientMetadata(body, convergedIDs)
	body = applyCodexServiceTierPolicy(body, execCtx.Request.Payload, auth)

	streamCtx, idle := newStreamIdleAttempt(execCtx.Context, e.cfg)
	defer idle.Release()
	url := strings.TrimSuffix(baseURL, "/") + "/responses"
	httpReq, sentBody, err := e.cacheRequest(streamCtx, auth, execCtx.SourceFormat, url, req, body, execCtx.Options)
	if err != nil {
		return resp, err
	}
	httpReq = httpReq.WithContext(withCodexRequestModel(httpReq.Context(), firstNonEmptyString(req.Model, execCtx.BaseModel)))
	applyCodexHeaders(httpReq, e.cfg, auth, apiKey, true)
	applyCodexServiceTierRoutingHint(httpReq.Header, body, auth)
	recorder := execCtx.Recorder()
	incremental := e.beginCodexIncrementalTurn(execCtx, sentBody)
	defer incremental.finish()
	httpResp, err := e.doCodexResponsesIncremental(execCtx, recorder, httpReq, body, sentBody, incremental, apiKey) //nolint:bodyclose // body is closed by the defer below.
	if err != nil {
		recorder.RecordResponseError(err)
		reporter.publishFailureWithContentBytes(execCtx.Context, req.Payload, err.Error())
		return resp, err
	}
	defer func() {
		if errClose := httpResp.Body.Close(); errClose != nil {
			log.Errorf("codex executor: close response body error: %v", errClose)
		}
	}()
	recorder.RecordResponseMetadata(httpResp.StatusCode, httpResp.Header.Clone())
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		b := readUpstreamErrorBody(e.Identifier(), httpResp.Body)
		recorder.AppendResponseChunk(b)
		logWithRequestID(execCtx.Context).Debugf("request error, error status: %d, error message: %s", httpResp.StatusCode, summarizeErrorBody(httpResp.Header.Get("Content-Type"), b))
		reporter.publishFailureWithContentBytes(execCtx.Context, req.Payload, string(b))
		err = newCodexStatusErr(httpResp.StatusCode, b, httpResp.Header)
		return resp, err
	}
	httpResp.Body = idle.Wrap(httpResp.Body)
	data, err := readUpstreamResponseBody(e.Identifier(), httpResp.Body)
	if err != nil {
		err = normalizeCodexIncrementalStreamErr(incremental, err)
		recorder.RecordResponseError(err)
		return resp, err
	}
	recorder.AppendResponseChunk(data)

	lines := bytes.Split(data, []byte("\n"))
	pendingOutputItems := make([][]byte, 0, 1)
	pendingOutputKeys := make([]string, 0, 1)
	pendingSeen := make(map[string]struct{})
	var streamErr error
	var terminalLine []byte
	for _, line := range codexResponsesSSEPayloads(lines) {
		switch gjson.GetBytes(line, "type").String() {
		case "response.failed", "error":
			execCtx.codexImageFiles.recordStreamRejection(line)
			streamErr = codexResponsesFailedStatusErr(line)
			continue
		}
		if terminalLine != nil {
			continue
		}
		if item, key, ok := extractCodexResponsesOutputItemDone(line); ok {
			if _, exists := pendingSeen[key]; !exists {
				pendingSeen[key] = struct{}{}
				pendingOutputItems = append(pendingOutputItems, item)
				pendingOutputKeys = append(pendingOutputKeys, key)
			}
			continue
		}
		if !validCodexResponsesTerminal(line) {
			continue
		}
		terminalLine = bytes.Clone(line)
	}
	if streamErr != nil {
		terminal := codexResponsesTerminal{}
		terminal.observe(terminalLine)
		reporter.setInputContentBytes(req.Payload)
		reporter.appendOutputChunk(data)
		terminal.publishFailure(execCtx.Context, reporter)
		return resp, streamErr
	}
	if terminalLine != nil {
		line := mergeCodexResponsesCompletedOutput(terminalLine, pendingOutputItems, pendingOutputKeys)
		// Non-stream: still rewrite /mnt/data markdown when hosted image results exist.
		imageStream := newCodexImageStreamNormalizer()
		for _, item := range pendingOutputItems {
			imageStream.observe(item)
		}
		imageStream.observe(line)
		line = normalizeCodexImageGenerationCallStatus(line)
		line = imageStream.rewriteAssistantMarkdown(line)
		incremental.observe(gjson.GetBytes(line, "type").String(), line)

		if detail, ok := parseCodexUsage(line); ok {
			reporter.publishWithContentBytes(execCtx.Context, detail, req.Payload, string(data))
		}
		reporter.ensurePublished(execCtx.Context)

		var param any
		out := sdktranslator.TranslateNonStream(execCtx.Context, to, execCtx.SourceFormat, req.Model, execCtx.OriginalPayload, body, line, &param)
		resp = cliproxyexecutor.Response{Payload: []byte(out), Headers: httpResp.Header.Clone()}
		return resp, nil
	}
	err = statusErr{code: 408, msg: "stream error: stream disconnected before completion: stream closed before response.completed"}
	return resp, err
}

func (e *CodexExecutor) executeCompact(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (resp cliproxyexecutor.Response, err error) {
	ctx, edits := withCodexBodyEdits(ctx)
	ctx, convergedIDs := e.prepareCodexConvergence(ctx, auth)
	execCtx := newExecutionContext(ctx, e.Identifier(), e.cfg, auth, req, opts, ExecutionOptions{
		TargetFormat: sdktranslator.FromString("openai-response"),
	})
	reporter := execCtx.Reporter()
	defer reporter.trackFailure(execCtx.Context, &err)

	if errAdmission := enforceCodexClientAdmission(execCtx.Context, e.cfg, auth); errAdmission != nil {
		return resp, errAdmission
	}

	apiKey, baseURL := codexCreds(auth)
	if baseURL == "" {
		baseURL = "https://chatgpt.com/backend-api/codex"
	}

	to := execCtx.Execution.TargetFormat
	body, originalTranslated, err := execCtx.TranslateRequestPairChecked(req.Payload)
	if err != nil {
		return resp, err
	}
	body, err = thinking.ApplyThinking(body, req.Model, execCtx.SourceFormat.String(), to.String(), e.Identifier())
	if err != nil {
		return resp, err
	}
	body = execCtx.ApplyPayloadConfig(body, originalTranslated)
	body = ensureTranslatedCodexModel(body, execCtx.BaseModel)
	body = sanitizeCodexResponsesRequest(body, edits)
	body = prepareCodexResponsesForUpstream(body, req.Payload, execCtx.SourceFormat, auth, baseURL, edits)
	body, _ = sjson.DeleteBytes(body, "stream")
	body = applyCodexConvergenceClientMetadata(body, convergedIDs)

	url := strings.TrimSuffix(baseURL, "/") + "/responses/compact"
	httpReq, err := e.cacheHelper(execCtx.Context, auth, execCtx.SourceFormat, url, req, body, execCtx.Options)
	if err != nil {
		return resp, err
	}
	httpReq = httpReq.WithContext(withCodexRequestModel(httpReq.Context(), firstNonEmptyString(req.Model, execCtx.BaseModel)))
	applyCodexHeaders(httpReq, e.cfg, auth, apiKey, false)
	recorder := execCtx.Recorder()
	//nolint:bodyclose // body is closed by the defer below.
	httpResp, err := e.doCodexResponses(execCtx, recorder, httpReq, body)
	if err != nil {
		recorder.RecordResponseError(err)
		reporter.publishFailureWithContentBytes(execCtx.Context, req.Payload, err.Error())
		return resp, err
	}
	defer func() {
		if errClose := httpResp.Body.Close(); errClose != nil {
			log.Errorf("codex executor: close response body error: %v", errClose)
		}
	}()
	recorder.RecordResponseMetadata(httpResp.StatusCode, httpResp.Header.Clone())
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		b := readUpstreamErrorBody(e.Identifier(), httpResp.Body)
		recorder.AppendResponseChunk(b)
		logWithRequestID(execCtx.Context).Debugf("request error, error status: %d, error message: %s", httpResp.StatusCode, summarizeErrorBody(httpResp.Header.Get("Content-Type"), b))
		reporter.publishFailureWithContentBytes(execCtx.Context, req.Payload, string(b))
		err = newCodexStatusErr(httpResp.StatusCode, b, httpResp.Header)
		return resp, err
	}
	data, err := readUpstreamResponseBody(e.Identifier(), httpResp.Body)
	if err != nil {
		recorder.RecordResponseError(err)
		return resp, err
	}
	recorder.AppendResponseChunk(data)
	reporter.publishWithContentBytes(execCtx.Context, parseOpenAIUsage(data), req.Payload, string(data))
	reporter.ensurePublished(execCtx.Context)
	var param any
	out := sdktranslator.TranslateNonStream(execCtx.Context, to, execCtx.SourceFormat, req.Model, execCtx.OriginalPayload, body, data, &param)
	resp = cliproxyexecutor.Response{Payload: []byte(out), Headers: httpResp.Header.Clone()}
	return resp, nil
}

func (e *CodexExecutor) ExecuteStream(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (_ *cliproxyexecutor.StreamResult, err error) {
	if opts.Alt == "responses/compact" || opts.Alt == "alpha/search" {
		return nil, newInvalidRequestErr("streaming not supported for /" + opts.Alt)
	}
	ctx, edits := withCodexBodyEdits(ctx)
	// Shrink multi-MB Desktop history data URLs before translation/sanitize so later
	// body-level passes never see the full base64 history.
	req, opts = maybeStripCodexHistoryDataURLImagesOnRequest(req, opts, edits)
	ctx, convergedIDs := e.prepareCodexConvergence(ctx, auth)
	execCtx := newExecutionContext(ctx, e.Identifier(), e.cfg, auth, req, opts, ExecutionOptions{
		TargetFormat:      sdktranslator.FromString("codex"),
		TranslateAsStream: true,
	})
	reporter := execCtx.Reporter()
	defer reporter.trackFailure(execCtx.Context, &err)

	if errAdmission := enforceCodexClientAdmission(execCtx.Context, e.cfg, auth); errAdmission != nil {
		return nil, errAdmission
	}

	apiKey, baseURL := codexCreds(auth)
	if baseURL == "" {
		baseURL = "https://chatgpt.com/backend-api/codex"
	}

	to := execCtx.Execution.TargetFormat
	body, originalTranslated, err := execCtx.TranslateRequestPairChecked(req.Payload)
	if err != nil {
		return nil, err
	}
	body, err = thinking.ApplyThinking(body, req.Model, execCtx.SourceFormat.String(), to.String(), e.Identifier())
	if err != nil {
		return nil, err
	}
	body = execCtx.ApplyPayloadConfig(body, originalTranslated)
	body = sanitizeCodexResponsesRequest(body, edits)
	body = prepareCodexResponsesForUpstream(body, req.Payload, execCtx.SourceFormat, auth, baseURL, edits)
	sets := map[string][]byte{}
	if !gjson.GetBytes(body, "instructions").Exists() {
		sets["instructions"] = util.JSONString(extractSystemMessagesAsInstructions(execCtx.Request.Payload))
	}
	body = util.MutateTopLevelObject(body, sets, []string{
		"previous_response_id",
		"prompt_cache_retention",
		"safety_identifier",
	})
	body = ensureTranslatedCodexModel(body, execCtx.BaseModel)
	body = maybeEnsureCodexImageGenerationTool(body, auth, execCtx.BaseModel, codexAdmissionHeadersFromContext(execCtx.Context), edits)
	body = applyCodexConvergenceClientMetadata(body, convergedIDs)
	body = applyCodexServiceTierPolicy(body, execCtx.Request.Payload, auth)

	streamCtx, idle := newStreamIdleAttempt(execCtx.Context, e.cfg)
	defer idle.Release()
	url := strings.TrimSuffix(baseURL, "/") + "/responses"
	httpReq, sentBody, err := e.cacheRequest(streamCtx, auth, execCtx.SourceFormat, url, req, body, execCtx.Options)
	if err != nil {
		return nil, err
	}
	httpReq = httpReq.WithContext(withCodexRequestModel(httpReq.Context(), firstNonEmptyString(req.Model, execCtx.BaseModel)))
	applyCodexHeaders(httpReq, e.cfg, auth, apiKey, true)
	applyCodexServiceTierRoutingHint(httpReq.Header, body, auth)
	recorder := execCtx.Recorder()
	incremental := e.beginCodexIncrementalTurn(execCtx, sentBody)
	streaming := false
	defer func() {
		if !streaming {
			incremental.finish()
		}
	}()
	//nolint:bodyclose // success body is consumed and closed by the stream goroutine below.
	httpResp, err := e.doCodexResponsesIncremental(execCtx, recorder, httpReq, body, sentBody, incremental, apiKey)
	if err != nil {
		recorder.RecordResponseError(err)
		reporter.publishFailureWithContentBytes(execCtx.Context, req.Payload, err.Error())
		return nil, err
	}
	recorder.RecordResponseMetadata(httpResp.StatusCode, httpResp.Header.Clone())
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		data, readErr := readUpstreamResponseBody(e.Identifier(), httpResp.Body)
		if errClose := httpResp.Body.Close(); errClose != nil {
			log.Errorf("codex executor: close response body error: %v", errClose)
		}
		if readErr != nil {
			recorder.RecordResponseError(readErr)
			return nil, readErr
		}
		recorder.AppendResponseChunk(data)
		logWithRequestID(execCtx.Context).Debugf("request error, error status: %d, error message: %s", httpResp.StatusCode, summarizeErrorBody(httpResp.Header.Get("Content-Type"), data))
		reporter.publishFailureWithContentBytes(execCtx.Context, req.Payload, string(data))
		err = newCodexStatusErr(httpResp.StatusCode, data, httpResp.Header)
		return nil, err
	}
	httpResp.Body = idle.Wrap(httpResp.Body)
	out := make(chan cliproxyexecutor.StreamChunk)
	reporter.setInputContentBytes(req.Payload)
	streaming = true
	go func() {
		defer close(out)
		// After the body is closed, so a websocket turn is released only once
		// nothing reads it.
		defer incremental.finish()
		defer func() {
			if errClose := httpResp.Body.Close(); errClose != nil {
				log.Errorf("codex executor: close response body error: %v", errClose)
			}
		}()
		scanner := bufio.NewScanner(httpResp.Body)
		scanner.Buffer(nil, maxCodexSSELineBytes)
		var param any
		terminal := codexResponsesTerminal{}
		imageStream := newCodexImageStreamNormalizer()
		send := func(chunk cliproxyexecutor.StreamChunk) bool {
			if execCtx.Context.Err() != nil {
				return false
			}
			select {
			case out <- chunk:
				return true
			case <-execCtx.Context.Done():
				return false
			}
		}
		finishRead := func(readErr error) {
			if terminal.seen && !errors.Is(readErr, bufio.ErrTooLong) {
				terminal.publishSuccess(execCtx.Context, reporter)
				return
			}
			if !shouldSuppressUsageFailure(readErr, "") {
				recorder.RecordResponseError(readErr)
				terminal.publishFailure(execCtx.Context, reporter)
			}
			send(cliproxyexecutor.StreamChunk{Err: readErr})
		}
		// Only identity-style Responses passthrough needs upstream SSE boundaries.
		// Other formats keep translating ordinary data lines immediately.
		responsesPassthrough := execCtx.SourceFormat == sdktranslator.FormatOpenAIResponse
		emit := func(eventLines [][]byte) (terminalErr error) {
			if err := execCtx.Context.Err(); err != nil {
				return err
			}
			// The framer preserves original multiline data fields. Inspect their
			// joined JSON without changing the lines forwarded to the translator.
			for _, payload := range codexResponsesSSEPayloads(eventLines) {
				eventType := gjson.GetBytes(payload, "type").String()
				incremental.observe(eventType, payload)
				switch eventType {
				case "response.completed", "response.incomplete":
					terminal.observe(payload)
				case "response.failed", "error":
					execCtx.codexImageFiles.recordStreamRejection(payload)
					terminalErr = codexResponsesFailedStatusErr(payload)
				}
			}
			var responseFrame bytes.Buffer
			for _, eventLine := range eventLines {
				if err := execCtx.Context.Err(); err != nil {
					if terminalErr != nil {
						return terminalErr
					}
					return err
				}
				recorder.AppendResponseChunk(eventLine)
				reporter.appendOutputChunk(eventLine)

				chunks := sdktranslator.TranslateStream(execCtx.Context, to, execCtx.SourceFormat, req.Model, execCtx.OriginalPayload, body, eventLine, &param)
				for i := range chunks {
					if responsesPassthrough {
						responseFrame.WriteString(chunks[i])
						responseFrame.WriteByte('\n')
						continue
					}
					if !send(cliproxyexecutor.StreamChunk{Payload: []byte(chunks[i])}) {
						if terminalErr != nil {
							return terminalErr
						}
						return execCtx.Context.Err()
					}
				}
			}
			if responseFrame.Len() > 0 {
				// The framer emits only complete events, leading comments, or a
				// clean-EOF remainder. Complete that remainder for compatibility.
				payload := responseFrame.Bytes()
				if len(eventLines) > 0 && len(eventLines[len(eventLines)-1]) > 0 && eventLines[0][0] != ':' {
					payload = append(payload, '\n')
				}
				if !send(cliproxyexecutor.StreamChunk{Payload: payload}) {
					if terminalErr != nil {
						return terminalErr
					}
					return execCtx.Context.Err()
				}
			}
			return terminalErr
		}
		finishEmitError := func(emitErr error) {
			if errors.Is(emitErr, context.Canceled) || errors.Is(emitErr, context.DeadlineExceeded) {
				finishRead(emitErr)
				return
			}
			recorder.RecordResponseError(emitErr)
			terminal.publishFailure(execCtx.Context, reporter)
			send(cliproxyexecutor.StreamChunk{Err: emitErr})
		}
		framer := codexImageSSEFramer{normalizer: imageStream, waitForDelimiter: responsesPassthrough}
		for scanner.Scan() {
			lines, frameErr := framer.push(scanner.Bytes())
			if frameErr != nil {
				recorder.RecordResponseError(frameErr)
				terminal.publishFailure(execCtx.Context, reporter)
				send(cliproxyexecutor.StreamChunk{Err: frameErr})
				return
			}
			if emitErr := emit(lines); emitErr != nil {
				finishEmitError(emitErr)
				return
			}
		}
		if errScan := scanner.Err(); errScan != nil {
			finishRead(normalizeCodexIncrementalStreamErr(incremental, errScan))
			return
		}
		// Do not turn an interrupted, partially buffered event into a completed one.
		if errContext := execCtx.Context.Err(); errContext != nil {
			finishRead(errContext)
			return
		}
		if frameErr := framer.validateResponsesEvent(); frameErr != nil {
			recorder.RecordResponseError(frameErr)
			terminal.publishFailure(execCtx.Context, reporter)
			send(cliproxyexecutor.StreamChunk{Err: frameErr})
			return
		}
		if emitErr := emit(framer.finish(false)); emitErr != nil {
			finishEmitError(emitErr)
			return
		}
		if terminal.seen {
			terminal.publishSuccess(execCtx.Context, reporter)
			return
		}
		streamErr := newCodexResponsesIncompleteError()
		recorder.RecordResponseError(streamErr)
		terminal.publishFailure(execCtx.Context, reporter)
		send(cliproxyexecutor.StreamChunk{Err: streamErr})
	}()
	return &cliproxyexecutor.StreamResult{Headers: httpResp.Header.Clone(), Chunks: out}, nil
}

func newCodexResponsesIncompleteError() *cliproxyauth.Error {
	return &cliproxyauth.Error{
		Code:       "response_stream_incomplete",
		Message:    "upstream responses stream closed before response.completed",
		Retryable:  true,
		HTTPStatus: http.StatusBadGateway,
	}
}

func (e *CodexExecutor) CountTokens(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	if opts.Alt == "alpha/search" {
		return cliproxyexecutor.Response{}, newInvalidRequestErr("token counting is not supported for Alpha Search")
	}
	execCtx := newExecutionContext(ctx, e.Identifier(), e.cfg, auth, req, opts, ExecutionOptions{
		TargetFormat: sdktranslator.FromString("codex"),
	})
	to := execCtx.Execution.TargetFormat
	body, _, err := execCtx.TranslateRequestPairChecked(req.Payload)
	if err != nil {
		return cliproxyexecutor.Response{}, err
	}
	body, err = thinking.ApplyThinking(body, req.Model, execCtx.SourceFormat.String(), to.String(), e.Identifier())
	if err != nil {
		return cliproxyexecutor.Response{}, err
	}

	body = ensureTranslatedCodexModel(body, execCtx.BaseModel)
	body = sanitizeCodexResponsesRequest(body)
	sets := map[string][]byte{"stream": util.JSONBool(false)}
	if !gjson.GetBytes(body, "instructions").Exists() {
		sets["instructions"] = util.JSONString(extractSystemMessagesAsInstructions(execCtx.Request.Payload))
	}
	body = util.MutateTopLevelObject(body, sets, []string{
		"previous_response_id",
		"prompt_cache_retention",
		"safety_identifier",
	})

	enc, err := tokenizerForCodexModel(execCtx.BaseModel)
	if err != nil {
		return cliproxyexecutor.Response{}, fmt.Errorf("codex executor: tokenizer init failed: %w", err)
	}

	count, err := countCodexInputTokens(enc, body)
	if err != nil {
		return cliproxyexecutor.Response{}, fmt.Errorf("codex executor: token counting failed: %w", err)
	}

	usageJSON := fmt.Sprintf(`{"response":{"usage":{"input_tokens":%d,"output_tokens":0,"total_tokens":%d}}}`, count, count)
	translated := sdktranslator.TranslateTokenCount(execCtx.Context, to, execCtx.SourceFormat, count, []byte(usageJSON))
	return cliproxyexecutor.Response{Payload: []byte(translated)}, nil
}

func (e *CodexExecutor) Refresh(ctx context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
	log.Debugf("codex executor: refresh called")
	if auth == nil {
		return nil, statusErr{code: 500, msg: "codex executor: auth is nil"}
	}
	var refreshToken string
	if auth.Metadata != nil {
		if v, ok := auth.Metadata["refresh_token"].(string); ok && v != "" {
			refreshToken = v
		}
	}
	if refreshToken == "" {
		return auth, nil
	}
	// Refresh goes out through this credential's own proxy, failing closed if
	// its bound proxy-pool entry is disabled or missing, and carries the same
	// official Codex client identity as its inference requests.
	proxyURL, errProxy := resolveAuthProxyURLStrict(e.cfg, auth)
	if errProxy != nil {
		return nil, errProxy
	}
	ua, originator := codexAuthClientIdentity(e.cfg, auth, ctx)
	svc := codexauth.NewCodexAuthWithProxy(e.cfg, proxyURL).
		WithClientIdentity(ua, originator).
		WithRefreshReason(codexAuthRefreshReason(auth))
	td, err := svc.RefreshTokensWithRetry(ctx, refreshToken, 3)
	if err != nil {
		return nil, err
	}
	if auth.Metadata == nil {
		auth.Metadata = make(map[string]any)
	}
	auth.Metadata["id_token"] = td.IDToken
	auth.Metadata["access_token"] = td.AccessToken
	if td.RefreshToken != "" {
		auth.Metadata["refresh_token"] = td.RefreshToken
	}
	if td.AccountID != "" {
		auth.Metadata["account_id"] = td.AccountID
	}
	auth.Metadata["email"] = td.Email
	// Use unified key in files
	auth.Metadata["expired"] = td.Expire
	auth.Metadata["type"] = "codex"
	now := time.Now().Format(time.RFC3339)
	auth.Metadata["last_refresh"] = now
	return auth, nil
}

// maybeStripCodexHistoryDataURLImagesOnRequest shrinks multi-MB Desktop/Orca
// history data:image payloads before translation for both Responses ("input")
// and Chat Completions ("messages") payloads.
func maybeStripCodexHistoryDataURLImagesOnRequest(req cliproxyexecutor.Request, opts cliproxyexecutor.Options, edits ...*codexBodyEdits) (cliproxyexecutor.Request, cliproxyexecutor.Options) {
	if len(req.Payload) == 0 {
		return req, opts
	}
	var stripped []byte
	switch opts.SourceFormat {
	case sdktranslator.FormatOpenAIResponse:
		stripped = stripCodexHistoryDataURLImages(req.Payload, edits...)
	case sdktranslator.FormatOpenAI:
		stripped = stripCodexChatHistoryDataURLImages(req.Payload, edits...)
	default:
		return req, opts
	}
	if samePayloadStorage(stripped, req.Payload) {
		return req, opts
	}
	// Keep Payload and OriginalRequest in lockstep when they shared storage.
	if samePayloadStorage(opts.OriginalRequest, req.Payload) || len(opts.OriginalRequest) == 0 {
		opts.OriginalRequest = stripped
	}
	req.Payload = stripped
	return req, opts
}

func (e *CodexExecutor) cacheHelper(ctx context.Context, auth *cliproxyauth.Auth, from sdktranslator.Format, url string, req cliproxyexecutor.Request, rawJSON []byte, opts cliproxyexecutor.Options) (*http.Request, error) {
	httpReq, _, err := e.cacheRequest(ctx, auth, from, url, req, rawJSON, opts)
	return httpReq, err
}

// cacheRequest is cacheHelper also returning the body as sent, prompt_cache_key
// included, for callers that read it again (codex_incremental.go).
func (e *CodexExecutor) cacheRequest(ctx context.Context, auth *cliproxyauth.Auth, from sdktranslator.Format, url string, req cliproxyexecutor.Request, rawJSON []byte, opts cliproxyexecutor.Options) (*http.Request, []byte, error) {
	var cache codexCache
	if from == "claude" {
		userIDResult := gjson.GetBytes(req.Payload, "metadata.user_id")
		if userIDResult.Exists() {
			key := codexPromptCacheMapKey(auth, req.Model, userIDResult.String())
			cache.ID = getOrCreateCodexCacheID(key, codexClaudePromptCacheTTL, uuid.NewString)
		}
	} else if from == "openai-response" {
		promptCacheKey := gjson.GetBytes(req.Payload, "prompt_cache_key")
		if promptCacheKey.Exists() {
			cache.ID = codexAccountScopedExplicitSessionID(auth, promptCacheKey.String())
		} else {
			// Third-party Responses clients often send no session identifier at
			// all. Leaving the key off costs them most of the prefix cache, so
			// derive one the same way selection derives the sticky binding.
			cache.ID = codexSyntheticSessionID(auth, req.Model, codexSessionPromptCacheSeed(opts, req.Payload))
		}
	} else if from == "openai" {
		// Chat Completions carries no Codex session identity of its own; see
		// codex_chat_cache_key.go for how one is derived and why only part of the
		// usual header set goes with it.
		cache.ID = codexChatPromptCacheKey(ctx, auth, req.Model, opts, req.Payload)
	}

	if cache.ID != "" {
		rawJSON, _ = sjson.SetBytes(rawJSON, "prompt_cache_key", cache.ID)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(rawJSON))
	if err != nil {
		return nil, nil, err
	}
	for key, values := range codexPromptCacheSessionHeaders(e.cfg, from, cache.ID) {
		httpReq.Header[key] = values
	}
	return httpReq, rawJSON, nil
}

// codexPromptCacheSessionHeaders are the session headers that go with a prompt
// cache key. The incremental websocket handshake sends the same ones, so a turn
// moved onto the socket keeps the cache routing it had over HTTP.
func codexPromptCacheSessionHeaders(cfg *config.Config, from sdktranslator.Format, cacheID string) http.Header {
	headers := http.Header{}
	if cacheID == "" {
		return headers
	}
	if from == "openai" {
		if codexChatSessionHeaderApplies(cfg) {
			headers.Set("Session_id", cacheID)
		}
		return headers
	}
	headers.Set("Conversation_id", cacheID)
	headers.Set("Session_id", cacheID)
	return headers
}
