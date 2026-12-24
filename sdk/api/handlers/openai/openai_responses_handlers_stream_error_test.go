package openai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/interfaces"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
)

type successfulResponsesStreamExecutor struct{}

func (e *successfulResponsesStreamExecutor) Identifier() string { return "codex" }

func (e *successfulResponsesStreamExecutor) Execute(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (coreexecutor.Response, error) {
	return coreexecutor.Response{}, errors.New("not implemented")
}

func (e *successfulResponsesStreamExecutor) ExecuteStream(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (*coreexecutor.StreamResult, error) {
	ch := make(chan coreexecutor.StreamChunk, 1)
	ch <- coreexecutor.StreamChunk{Payload: []byte("event: response.completed\ndata: {\"type\":\"response.completed\"}")}
	close(ch)
	return &coreexecutor.StreamResult{Chunks: ch}, nil
}

func (e *successfulResponsesStreamExecutor) Refresh(ctx context.Context, auth *coreauth.Auth) (*coreauth.Auth, error) {
	return auth, nil
}

func (e *successfulResponsesStreamExecutor) CountTokens(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (coreexecutor.Response, error) {
	return coreexecutor.Response{}, errors.New("not implemented")
}

func (e *successfulResponsesStreamExecutor) HttpRequest(context.Context, *coreauth.Auth, *http.Request) (*http.Response, error) {
	return nil, errors.New("not implemented")
}

type startFailureResponsesStreamExecutor struct{}

func (e *startFailureResponsesStreamExecutor) Identifier() string { return "codex" }

func (e *startFailureResponsesStreamExecutor) Execute(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (coreexecutor.Response, error) {
	return coreexecutor.Response{}, errors.New("not implemented")
}

func (e *startFailureResponsesStreamExecutor) ExecuteStream(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (*coreexecutor.StreamResult, error) {
	return nil, &coreauth.Error{
		Code:       "no_auth_available",
		Message:    "no auth available",
		Retryable:  true,
		HTTPStatus: http.StatusServiceUnavailable,
	}
}

func (e *startFailureResponsesStreamExecutor) Refresh(ctx context.Context, auth *coreauth.Auth) (*coreauth.Auth, error) {
	return auth, nil
}

func (e *startFailureResponsesStreamExecutor) CountTokens(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (coreexecutor.Response, error) {
	return coreexecutor.Response{}, errors.New("not implemented")
}

func (e *startFailureResponsesStreamExecutor) HttpRequest(context.Context, *coreauth.Auth, *http.Request) (*http.Response, error) {
	return nil, errors.New("not implemented")
}

func TestForwardResponsesStreamTerminalErrorUsesResponsesErrorChunk(t *testing.T) {
	gin.SetMode(gin.TestMode)
	base := handlers.NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, nil)
	h := NewOpenAIResponsesAPIHandler(base)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		t.Fatalf("expected gin writer to implement http.Flusher")
	}

	data := make(chan []byte)
	errs := make(chan *interfaces.ErrorMessage, 1)
	errs <- &interfaces.ErrorMessage{StatusCode: http.StatusInternalServerError, Error: errors.New("unexpected EOF")}
	close(errs)

	h.forwardResponsesStream(c, flusher, func(error) {}, data, errs)
	body := recorder.Body.String()
	if !strings.Contains(body, `"type":"error"`) {
		t.Fatalf("expected responses error chunk, got: %q", body)
	}
	if strings.Contains(body, `{"error":`) {
		t.Fatalf("expected streaming error chunk (top-level type), got HTTP error body: %q", body)
	}
	// A Responses client only finishes a turn on a response.* event: without
	// this terminal event Codex hides the reason behind "stream closed before
	// response.completed".
	failedIdx := strings.Index(body, "event: response.failed")
	errorIdx := strings.Index(body, "event: error")
	if failedIdx < 0 || !strings.Contains(body, `"status":"failed"`) {
		t.Fatalf("expected terminal response.failed event, got: %q", body)
	}
	if errorIdx < 0 || failedIdx >= errorIdx {
		t.Fatalf("expected response.failed before event: error, got failedIdx=%d errorIdx=%d body=%q", failedIdx, errorIdx, body)
	}
}

func TestForwardResponsesStreamSkipsFailureEventAfterTerminalReply(t *testing.T) {
	gin.SetMode(gin.TestMode)
	base := handlers.NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, nil)
	h := NewOpenAIResponsesAPIHandler(base)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		t.Fatalf("expected gin writer to implement http.Flusher")
	}

	data := make(chan []byte)
	errs := make(chan *interfaces.ErrorMessage, 1)
	go func() {
		data <- []byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"status\":\"completed\"}}")
		errs <- &interfaces.ErrorMessage{StatusCode: http.StatusBadGateway, Error: errors.New("late transport error")}
	}()

	h.forwardResponsesStream(c, flusher, func(error) {}, data, errs)
	body := recorder.Body.String()
	if strings.Contains(body, "event: response.failed") || strings.Contains(body, "event: error") {
		t.Fatalf("terminal reply must not be followed by failure events: %q", body)
	}
}

func TestForwardResponsesStreamNamesTheFailedReply(t *testing.T) {
	gin.SetMode(gin.TestMode)
	base := handlers.NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, nil)
	h := NewOpenAIResponsesAPIHandler(base)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	flusher, _ := c.Writer.(http.Flusher)

	data := make(chan []byte)
	errs := make(chan *interfaces.ErrorMessage, 1)
	go func() {
		data <- []byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_abc\",\"model\":\"gpt-6.2-sol\",\"created_at\":1795514955}}")
		errs <- &interfaces.ErrorMessage{StatusCode: http.StatusServiceUnavailable, Error: errors.New(`{"type":"error","code":"server_is_overloaded","message":"Our servers are currently overloaded. Please try again later."}`)}
	}()

	h.forwardResponsesStream(c, flusher, func(error) {}, data, errs)
	body := recorder.Body.String()
	for _, want := range []string{`"id":"resp_abc"`, `"model":"gpt-6.2-sol"`, `"created_at":1795514955`, `"code":"server_is_overloaded"`, "Our servers are currently overloaded"} {
		if !strings.Contains(body, want) {
			t.Fatalf("failure event missing %s: %q", want, body)
		}
	}
}

func TestOpenAIResponsesStreamingSuccessOverridesPreset404Status(t *testing.T) {
	gin.SetMode(gin.TestMode)

	executor := &successfulResponsesStreamExecutor{}
	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(executor)

	auth := &coreauth.Auth{ID: "auth-success", Provider: executor.Identifier(), Status: coreauth.StatusActive}
	if _, err := manager.Register(context.Background(), auth); err != nil {
		t.Fatalf("Register auth: %v", err)
	}
	registry.GetGlobalRegistry().RegisterClient(auth.ID, auth.Provider, []*registry.ModelInfo{{ID: "test-model"}})
	t.Cleanup(func() {
		registry.GetGlobalRegistry().UnregisterClient(auth.ID)
	})

	base := handlers.NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, manager)
	h := NewOpenAIResponsesAPIHandler(base)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"test-model","stream":true}`))
	c.Request.Header.Set("Content-Type", "application/json")

	// Simulate the nested grouped-path rewrite path, which enters the handler
	// after Gin has already preloaded a 404 status in NoRoute.
	c.Status(http.StatusNotFound)

	h.Responses(c)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", recorder.Code, http.StatusOK, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), `"type":"response.completed"`) {
		t.Fatalf("expected successful SSE body, got %q", recorder.Body.String())
	}
}

func TestOpenAIResponsesStreamingStartFailureReturnsJSONErrorBeforeSSE(t *testing.T) {
	gin.SetMode(gin.TestMode)

	executor := &startFailureResponsesStreamExecutor{}
	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(executor)

	auth := &coreauth.Auth{ID: "auth-start-failure", Provider: executor.Identifier(), Status: coreauth.StatusActive}
	if _, err := manager.Register(context.Background(), auth); err != nil {
		t.Fatalf("Register auth: %v", err)
	}
	registry.GetGlobalRegistry().RegisterClient(auth.ID, auth.Provider, []*registry.ModelInfo{{ID: "test-model"}})
	t.Cleanup(func() {
		registry.GetGlobalRegistry().UnregisterClient(auth.ID)
	})

	base := handlers.NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, manager)
	h := NewOpenAIResponsesAPIHandler(base)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"test-model","stream":true}`))
	c.Request.Header.Set("Content-Type", "application/json")

	h.Responses(c)

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d; body=%s", recorder.Code, http.StatusServiceUnavailable, recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); !strings.Contains(got, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	if strings.Contains(recorder.Body.String(), "event: error") {
		t.Fatalf("expected JSON error before SSE starts, got %q", recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "no auth available") {
		t.Fatalf("expected upstream start error body, got %q", recorder.Body.String())
	}
}

func TestForwardResponsesStreamDoesNotDuplicateForwardedErrorEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	base := handlers.NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, nil)
	h := NewOpenAIResponsesAPIHandler(base)

	cases := []struct {
		name      string
		eventName string
		rawJSON   string
		wantSub   string
	}{
		{
			name:      "error_event_with_misalignment",
			eventName: "error",
			rawJSON:   `{"type":"error","error":{"type":"invalid_request_error","code":"misalignment_policy_violation","message":"This request was blocked by our safety systems. Reason: Potentially unintended activity.","misalignment":{"detailed_explanation":"policy detail"}}}`,
			wantSub:   `"misalignment":{"detailed_explanation":"policy detail"}`,
		},
		{
			name:      "response_failed_event",
			eventName: "response.failed",
			rawJSON:   `{"type":"response.failed","response":{"status":"failed","error":{"code":"misalignment_policy_violation","message":"This request was blocked by our safety systems."}}}`,
			wantSub:   `"type":"response.failed"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Run 50 iterations to ensure select ordering between data and errs
			// never drops the original event or emits a second flattened error.
			for i := 0; i < 50; i++ {
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				flusher := c.Writer.(http.Flusher)

				data := make(chan []byte, 2)
				errs := make(chan *interfaces.ErrorMessage, 1)
				data <- []byte("event: response.created\ndata: {\"type\":\"response.created\"}\n\n")
				data <- []byte("event: " + tc.eventName + "\ndata: " + tc.rawJSON + "\n\n")
				close(data)
				errs <- &interfaces.ErrorMessage{
					StatusCode: http.StatusBadRequest,
					Error:      errors.New(tc.rawJSON),
				}
				close(errs)

				h.forwardResponsesStream(c, flusher, func(error) {}, data, errs)
				body := recorder.Body.String()
				if tc.eventName == "error" {
					if got := strings.Count(body, "event: error"); got != 1 {
						t.Fatalf("iter %d: expected exactly 1 error event, got %d; body=%q", i, got, body)
					}
				} else {
					if strings.Contains(body, "event: error") {
						t.Fatalf("iter %d: unexpected duplicate event: error after response.failed; body=%q", i, body)
					}
				}
				if !strings.Contains(body, tc.wantSub) {
					t.Fatalf("iter %d: expected original payload %q to be preserved, got %q", i, tc.wantSub, body)
				}
			}
		})
	}
}

type safetyBlockResponsesStreamExecutor struct {
	calls int
}

func (e *safetyBlockResponsesStreamExecutor) Identifier() string { return "codex" }

func (e *safetyBlockResponsesStreamExecutor) Execute(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (coreexecutor.Response, error) {
	return coreexecutor.Response{}, errors.New("not implemented")
}

func (e *safetyBlockResponsesStreamExecutor) ExecuteStream(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (*coreexecutor.StreamResult, error) {
	e.calls++
	rawErr := `{"type":"error","error":{"type":"invalid_request_error","code":"misalignment_policy_violation","message":"This request was blocked by our safety systems. Reason: Potentially unintended activity."}}`
	ch := make(chan coreexecutor.StreamChunk, 3)
	ch <- coreexecutor.StreamChunk{Payload: []byte("event: response.created\ndata: {\"type\":\"response.created\"}\n\n")}
	ch <- coreexecutor.StreamChunk{Payload: []byte("event: error\ndata: " + rawErr + "\n\n")}
	ch <- coreexecutor.StreamChunk{Err: &coreauth.Error{Code: "misalignment_policy_violation", Message: rawErr, HTTPStatus: http.StatusBadRequest}}
	close(ch)
	return &coreexecutor.StreamResult{Chunks: ch}, nil
}

func (e *safetyBlockResponsesStreamExecutor) Refresh(_ context.Context, auth *coreauth.Auth) (*coreauth.Auth, error) {
	return auth, nil
}

func (e *safetyBlockResponsesStreamExecutor) CountTokens(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (coreexecutor.Response, error) {
	return coreexecutor.Response{}, errors.New("not implemented")
}

func (e *safetyBlockResponsesStreamExecutor) HttpRequest(context.Context, *coreauth.Auth, *http.Request) (*http.Response, error) {
	return nil, errors.New("not implemented")
}

func TestOpenAIResponsesStreamingSessionSafetyCircuitReturnsJSON400(t *testing.T) {
	gin.SetMode(gin.TestMode)

	exec := &safetyBlockResponsesStreamExecutor{}
	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(exec)

	auth := &coreauth.Auth{ID: "auth-safety-sse", Provider: exec.Identifier(), Status: coreauth.StatusActive}
	if _, err := manager.Register(context.Background(), auth); err != nil {
		t.Fatalf("Register auth: %v", err)
	}
	registry.GetGlobalRegistry().RegisterClient(auth.ID, auth.Provider, []*registry.ModelInfo{{ID: "test-safety-model"}})
	t.Cleanup(func() {
		registry.GetGlobalRegistry().UnregisterClient(auth.ID)
	})

	base := handlers.NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, manager)
	h := NewOpenAIResponsesAPIHandler(base)

	send := func(sessionID string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"test-safety-model","stream":true,"prompt_cache_key":"`+sessionID+`"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		h.Responses(c)
		return recorder
	}

	// Turn 1 & Turn 2 hit upstream and each emit exactly one upstream error frame.
	for i := 1; i <= 2; i++ {
		rec := send("sess-repeat-sse")
		if rec.Code != http.StatusOK {
			t.Fatalf("turn %d: status = %d, want 200 SSE; body=%s", i, rec.Code, rec.Body.String())
		}
		if got := strings.Count(rec.Body.String(), "event: error"); got != 1 {
			t.Fatalf("turn %d: expected 1 error event, got %d; body=%q", i, got, rec.Body.String())
		}
	}

	// Turn 3 is stopped locally before SSE starts with HTTP 400 JSON instructing the user to start a new session.
	rec3 := send("sess-repeat-sse")
	if rec3.Code != http.StatusBadRequest {
		t.Fatalf("turn 3: status = %d, want 400; body=%s", rec3.Code, rec3.Body.String())
	}
	if !strings.Contains(rec3.Body.String(), coreauth.SessionSafetyBlockedCode) || !strings.Contains(rec3.Body.String(), "新建会话") {
		t.Fatalf("turn 3: expected %s with new-session prompt, got %s", coreauth.SessionSafetyBlockedCode, rec3.Body.String())
	}
	if exec.calls != 2 {
		t.Fatalf("upstream calls = %d, want 2 (turn 3 must not reach upstream)", exec.calls)
	}
}

func TestForwardResponsesStreamSkipsErrorAfterTerminalAndHandlesMultilineData(t *testing.T) {
	gin.SetMode(gin.TestMode)
	base := handlers.NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, nil)
	h := NewOpenAIResponsesAPIHandler(base)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	flusher := c.Writer.(http.Flusher)

	data := make(chan []byte, 2)
	errs := make(chan *interfaces.ErrorMessage, 1)
	data <- []byte("event: response.completed\ndata: {\"type\":\"response.completed\",\ndata: \"response\":{\"id\":\"resp_ml\",\"status\":\"completed\"}}\n\nevent: error\ndata: {\"type\":\"error\",\"error\":{\"code\":\"late_err\",\"message\":\"late\"}}\n\n")
	data <- []byte("event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"late_failed\",\"message\":\"late\"}}}\n\n")
	close(data)
	errs <- &interfaces.ErrorMessage{StatusCode: http.StatusInternalServerError, Error: errors.New("late")}
	close(errs)

	h.forwardResponsesStream(c, flusher, func(error) {}, data, errs)
	body := recorder.Body.String()
	if !strings.Contains(body, "event: response.completed") {
		t.Fatalf("expected response.completed to be preserved, got %q", body)
	}
	if strings.Contains(body, "event: error") || strings.Contains(body, "event: response.failed") {
		t.Fatalf("late error/response.failed leaked after multiline response.completed: %q", body)
	}
}
