package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
)

func startResponsesTestStream(t *testing.T, handler *BaseAPIHandler) (*httptest.ResponseRecorder, <-chan []byte, <-chan *StreamErrorMessage, *StreamErrorMessage) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ginCtx, _ := gin.CreateTestContext(recorder)
	ginCtx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	ctx := context.WithValue(context.Background(), util.ContextKeyGin, ginCtx)
	dataChan, _, errChan, startErr := handler.StartStreamWithAuthManager(ctx, "openai-response", "test-model", []byte(`{}`), "")
	return recorder, dataChan, errChan, startErr
}

func TestResponsesBootstrapRetryAfterPreambleAndServerOverloaded(t *testing.T) {
	executor := &scriptedStreamExecutor{
		provider: "codex",
		steps: []streamStep{
			{
				payloads: [][]byte{
					[]byte("event: codex.rate_limits\ndata: {\"type\":\"codex.rate_limits\"}\n\n"),
					[]byte("event: codex.response.metadata\ndata: {\"type\":\"codex.response.metadata\"}\n\n"),
					[]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_a\"}}\n\n"),
					[]byte("event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"error\":{\"code\":\"server_is_overloaded\",\"message\":\"overloaded\"}}}\n\n"),
				},
				err: &coreauth.Error{Code: "server_is_overloaded", Message: "overloaded", HTTPStatus: http.StatusBadGateway},
			},
			{
				payloads: [][]byte{
					[]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_b\"}}\n\n"),
					[]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"recovered\"}\n\n"),
					[]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_b\",\"output\":[]}}\n\n"),
				},
			},
		},
	}
	manager := newFailoverTestManager(t, executor, "codex", "pre-a", "pre-b")
	handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, manager)

	_, dataChan, errChan, startErr := startResponsesTestStream(t, handler)
	if startErr != nil {
		t.Fatalf("startErr = %+v", startErr)
	}
	out := drainStream(t, dataChan, errChan)
	if out.err != nil {
		t.Fatalf("unexpected stream error: %+v", out)
	}
	if strings.Contains(out.payload, "resp_a") || strings.Contains(out.payload, "response.failed") {
		t.Fatalf("failed attempt leaked into output: %q", out.payload)
	}
	if !strings.Contains(out.payload, "resp_b") || !strings.Contains(out.payload, "recovered") {
		t.Fatalf("missing healthy retry output: %q", out.payload)
	}
	if calls := executor.AuthIDs(); len(calls) != 2 || calls[0] == calls[1] {
		t.Fatalf("calls = %v, want two distinct accounts", calls)
	}
}

func TestResponsesBootstrapRetryAfterPreambleAndUpstreamDisconnect(t *testing.T) {
	executor := &scriptedStreamExecutor{
		provider: "codex",
		steps: []streamStep{
			{
				payloads: [][]byte{
					[]byte("event: codex.rate_limits\ndata: {\"type\":\"codex.rate_limits\"}\n\n"),
					[]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_eof\"}}\n\n"),
				},
				err: &coreauth.Error{Code: "response_stream_incomplete", Message: "websocket: close 1006 unexpected EOF", HTTPStatus: http.StatusBadGateway},
			},
			{
				payloads: [][]byte{
					[]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_ok\"}}\n\n"),
					[]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_ok\",\"output\":[]}}\n\n"),
				},
			},
		},
	}
	manager := newFailoverTestManager(t, executor, "codex", "eof-a", "eof-b")
	handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, manager)

	_, dataChan, errChan, startErr := startResponsesTestStream(t, handler)
	if startErr != nil {
		t.Fatalf("startErr = %+v", startErr)
	}
	out := drainStream(t, dataChan, errChan)
	if out.err != nil {
		t.Fatalf("unexpected stream error: %+v", out)
	}
	if strings.Contains(out.payload, "resp_eof") || !strings.Contains(out.payload, "resp_ok") {
		t.Fatalf("unexpected stream payload: %q", out.payload)
	}
	if calls := executor.AuthIDs(); len(calls) != 2 || calls[0] == calls[1] {
		t.Fatalf("calls = %v, want two distinct accounts", calls)
	}
}

func TestResponsesNonRetryable400AfterPreamblePreservesOriginalErrorFrame(t *testing.T) {
	rawErr := `{"type":"error","error":{"type":"invalid_request_error","code":"misalignment_policy_violation","message":"blocked"}}`
	executor := &scriptedStreamExecutor{
		provider: "codex",
		steps: []streamStep{
			{
				payloads: [][]byte{
					[]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_400\"}}\n\n"),
					[]byte("event: error\ndata: " + rawErr + "\n\n"),
				},
				err: &coreauth.Error{Code: "misalignment_policy_violation", Message: rawErr, HTTPStatus: http.StatusBadRequest},
			},
			succeed("must-not-run"),
		},
	}
	manager := newFailoverTestManager(t, executor, "codex", "bad-a", "bad-b")
	handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, manager)

	_, dataChan, errChan, startErr := startResponsesTestStream(t, handler)
	if startErr != nil {
		t.Fatalf("startErr = %+v", startErr)
	}
	out := drainStream(t, dataChan, errChan)
	if out.status != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", out.status)
	}
	if !strings.Contains(out.payload, "resp_400") || !strings.Contains(out.payload, "misalignment_policy_violation") {
		t.Fatalf("expected original preamble and 400 error frame preserved, got %q", out.payload)
	}
	if calls := executor.AuthIDs(); len(calls) != 1 {
		t.Fatalf("calls = %v, want 1 (must not retry 400)", calls)
	}
}

type slowOpenStreamExecutor struct {
	provider string
	delay    time.Duration
	failErr  error
}

func (e *slowOpenStreamExecutor) Identifier() string { return e.provider }

func (e *slowOpenStreamExecutor) Execute(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (coreexecutor.Response, error) {
	return coreexecutor.Response{}, &coreauth.Error{Code: "not_implemented", Message: "not implemented"}
}

func (e *slowOpenStreamExecutor) ExecuteStream(ctx context.Context, _ *coreauth.Auth, _ coreexecutor.Request, _ coreexecutor.Options) (*coreexecutor.StreamResult, error) {
	if err := sleepContext(ctx, e.delay); err != nil {
		return nil, err
	}
	if e.failErr != nil {
		return nil, e.failErr
	}
	ch := make(chan coreexecutor.StreamChunk, 1)
	ch <- coreexecutor.StreamChunk{Payload: []byte("ok")}
	close(ch)
	return &coreexecutor.StreamResult{Chunks: ch}, nil
}

func (e *slowOpenStreamExecutor) Refresh(_ context.Context, auth *coreauth.Auth) (*coreauth.Auth, error) {
	return auth, nil
}

func (e *slowOpenStreamExecutor) CountTokens(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (coreexecutor.Response, error) {
	return coreexecutor.Response{}, &coreauth.Error{Code: "not_implemented", Message: "not implemented"}
}

func (e *slowOpenStreamExecutor) HttpRequest(context.Context, *coreauth.Auth, *http.Request) (*http.Response, error) {
	return nil, &coreauth.Error{Code: "not_implemented", Message: "not implemented"}
}

// Even without any account cooldown wait, a slow upstream upload / header wait
// (such as a multi-MB request body) must emit SSE keepalive heartbeats so edge
// proxies like Cloudflare do not abort at ~125s with bytes=0.
func TestSlowUpstreamStreamSetupSendsSSEKeepAliveBeforeFirstHeader(t *testing.T) {
	t.Run("success_after_slow_open", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			exec := &slowOpenStreamExecutor{provider: "codex", delay: 40 * time.Second}
			manager := newFailoverTestManager(t, exec, "codex", "slow-open-ok")
			handler := NewBaseAPIHandlers(keepAliveConfig(), manager)

			req := startBusyStream(handler, "", nil)
			if req.startErr != nil {
				t.Fatalf("startErr = %+v", req.startErr)
			}
			if out := drainStream(t, req.dataChan, req.errChan); out.err != nil || out.payload != "ok" {
				t.Fatalf("outcome = %+v, want ok", out)
			}
			if beats := strings.Count(req.recorder.Body.String(), sseKeepAliveComment); beats != 2 {
				t.Fatalf("heartbeats = %d in %q, want 2 for 40s setup at 15s cadence", beats, req.recorder.Body.String())
			}
		})
	})

	t.Run("failure_after_slow_open_reports_in_stream", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			exec := &slowOpenStreamExecutor{
				provider: "codex",
				delay:    40 * time.Second,
				failErr:  &coreauth.Error{Code: "upstream_timeout", Message: "upstream failed", HTTPStatus: http.StatusBadGateway},
			}
			manager := newFailoverTestManager(t, exec, "codex", "slow-open-fail")
			handler := NewBaseAPIHandlers(keepAliveConfig(), manager)

			req := startBusyStream(handler, "", nil)
			if req.startErr != nil {
				t.Fatalf("startErr = %+v, want failure delivered inside committed stream", req.startErr)
			}
			out := drainStream(t, req.dataChan, req.errChan)
			if out.status != http.StatusBadGateway {
				t.Fatalf("stream status = %d, want 502", out.status)
			}
			if beats := strings.Count(req.recorder.Body.String(), sseKeepAliveComment); beats != 2 {
				t.Fatalf("heartbeats = %d, want 2", beats)
			}
		})
	})
}
