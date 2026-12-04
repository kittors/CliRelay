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
					[]byte("event: response.in_progress\ndata: {\"type\":\"response.in_progress\",\"response\":{\"id\":\"resp_a\"}}\n\n"),
					[]byte("event: response.metadata\ndata: {\"type\":\"response.metadata\",\"response_id\":\"resp_a\",\"metadata\":{}}\n\n"),
					[]byte("event: error\ndata: {\"type\":\"error\",\"error\":{\"code\":\"server_is_overloaded\",\"type\":\"service_unavailable_error\",\"message\":\"overloaded\"}}\n\n"),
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
	if strings.Contains(out.payload, "resp_a") || strings.Contains(out.payload, "server_is_overloaded") {
		t.Fatalf("failed attempt leaked into output: %q", out.payload)
	}
	if !strings.Contains(out.payload, "resp_b") || !strings.Contains(out.payload, "recovered") {
		t.Fatalf("missing healthy retry output: %q", out.payload)
	}
	if calls := executor.AuthIDs(); len(calls) != 2 || calls[0] == calls[1] {
		t.Fatalf("calls = %v, want two distinct accounts", calls)
	}
}

func TestOpenAIChatBootstrapRetryAfterRoleOnlyPreambleAndServerOverloaded(t *testing.T) {
	executor := &scriptedStreamExecutor{
		provider: "codex",
		steps: []streamStep{
			{
				payloads: [][]byte{
					[]byte(`{"id":"chatcmpl-fail","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`),
				},
				err: &coreauth.Error{Code: "server_is_overloaded", Message: "overloaded", HTTPStatus: http.StatusBadGateway},
			},
			{
				payloads: [][]byte{
					[]byte(`{"id":"chatcmpl-ok","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`),
					[]byte(`{"id":"chatcmpl-ok","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":null}]}`),
					[]byte(`{"id":"chatcmpl-ok","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`),
				},
			},
		},
	}
	manager := newFailoverTestManager(t, executor, "codex", "chat-a", "chat-b")
	handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, manager)

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ginCtx, _ := gin.CreateTestContext(recorder)
	ginCtx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx := context.WithValue(context.Background(), util.ContextKeyGin, ginCtx)

	dataChan, _, errChan, startErr := handler.StartStreamWithAuthManager(ctx, "openai", "test-model", []byte(`{}`), "")
	if startErr != nil {
		t.Fatalf("startErr = %+v", startErr)
	}
	out := drainStream(t, dataChan, errChan)
	if out.err != nil {
		t.Fatalf("unexpected stream error: %+v", out)
	}
	if strings.Contains(out.payload, "chatcmpl-fail") {
		t.Fatalf("failed role-only preamble leaked into output: %q", out.payload)
	}
	if !strings.Contains(out.payload, "chatcmpl-ok") || !strings.Contains(out.payload, `"content":"hello"`) {
		t.Fatalf("missing healthy retry chat output: %q", out.payload)
	}
	if calls := executor.AuthIDs(); len(calls) != 2 || calls[0] == calls[1] {
		t.Fatalf("calls = %v, want two distinct accounts", calls)
	}
}

type passthroughReplyGuard struct{}

func (passthroughReplyGuard) Moderate(context.Context, *coreauth.Auth, coreexecutor.Options) coreauth.RequestModerationResult {
	return coreauth.RequestModerationResult{}
}

func (passthroughReplyGuard) GuardRequest(context.Context, coreexecutor.Request, coreexecutor.Options) coreauth.RequestGuardResult {
	return coreauth.RequestGuardResult{Reply: passthroughReplyFilter{}}
}

type passthroughReplyFilter struct{}

func (passthroughReplyFilter) FilterResponse(resp coreexecutor.Response) coreexecutor.Response {
	return resp
}

func (passthroughReplyFilter) NewStream() coreauth.StreamReplyFilter {
	return passthroughStreamReplyFilter{}
}

type passthroughStreamReplyFilter struct{}

func (passthroughStreamReplyFilter) Push(chunk []byte) [][]byte   { return [][]byte{chunk} }
func (passthroughStreamReplyFilter) Flush() [][]byte              { return nil }
func (passthroughStreamReplyFilter) HeldSince() (time.Time, bool) { return time.Time{}, false }

func TestResponsesBootstrapRetryWithReplyFilterExcludesFailedAccount(t *testing.T) {
	executor := &scriptedStreamExecutor{
		provider: "codex",
		steps: []streamStep{
			{
				payloads: [][]byte{
					[]byte("event: codex.rate_limits\ndata: {\"type\":\"codex.rate_limits\"}\n\n"),
					[]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_filtered_a\"}}\n\n"),
					[]byte("event: response.metadata\ndata: {\"type\":\"response.metadata\",\"response_id\":\"resp_filtered_a\",\"metadata\":{}}\n\n"),
				},
				// Status 0 (network/WS close 1001) does not cool down the account, so
				// failover relies on StreamResult.AuthID surviving filterReplyStream.
				err: &coreauth.Error{Code: "network_error", Message: "websocket: close 1001 (going away)"},
			},
			{
				payloads: [][]byte{
					[]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_filtered_b\"}}\n\n"),
					[]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"clean\"}\n\n"),
					[]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_filtered_b\",\"output\":[]}}\n\n"),
				},
			},
		},
	}
	manager := newFailoverTestManager(t, executor, "codex", "rf-a", "rf-b")
	manager.SetRequestModerator(passthroughReplyGuard{})
	handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{RequestLog: true}, manager)

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ginCtx, _ := gin.CreateTestContext(recorder)
	ginCtx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	ctx := context.WithValue(context.Background(), util.ContextKeyGin, ginCtx)

	dataChan, _, errChan, startErr := handler.StartStreamWithAuthManager(ctx, "openai-response", "test-model", []byte(`{}`), "")
	if startErr != nil {
		t.Fatalf("startErr = %+v", startErr)
	}
	out := drainStream(t, dataChan, errChan)
	if out.err != nil {
		t.Fatalf("unexpected stream error: %+v", out)
	}
	if strings.Contains(out.payload, "resp_filtered_a") || !strings.Contains(out.payload, "resp_filtered_b") {
		t.Fatalf("unexpected payload: %q", out.payload)
	}
	calls := executor.AuthIDs()
	if len(calls) != 2 || calls[0] == calls[1] {
		t.Fatalf("calls = %v, want two distinct accounts", calls)
	}
	raw, _ := ginCtx.Get("API_RESPONSE")
	if logged, _ := raw.([]byte); !strings.Contains(string(logged), "[stream failover] account "+calls[0]) {
		t.Fatalf("request log = %q, want failed account %s recorded instead of unknown", string(logged), calls[0])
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

type sameAuthReusedWSError struct {
	authErr *coreauth.Error
}

func (e *sameAuthReusedWSError) Error() string           { return e.authErr.Error() }
func (e *sameAuthReusedWSError) StatusCode() int         { return e.authErr.StatusCode() }
func (e *sameAuthReusedWSError) Unwrap() error           { return e.authErr }
func (e *sameAuthReusedWSError) RetrySameAuthOnce() bool { return true }

func TestResponsesBootstrapRetryAfterEmptyReasoningPlaceholderAndClose1000(t *testing.T) {
	executor := &scriptedStreamExecutor{
		provider: "codex",
		steps: []streamStep{
			{
				payloads: [][]byte{
					[]byte("event: codex.rate_limits\ndata: {\"type\":\"codex.rate_limits\"}\n\n"),
					[]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_stale\"}}\n\n"),
					[]byte("event: response.in_progress\ndata: {\"type\":\"response.in_progress\",\"response\":{\"id\":\"resp_stale\"}}\n\n"),
					[]byte("event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"rs_1\",\"type\":\"reasoning\",\"status\":\"in_progress\",\"summary\":[],\"content\":null}}\n\n"),
					[]byte("event: response.reasoning_summary_part.added\ndata: {\"type\":\"response.reasoning_summary_part.added\",\"item_id\":\"rs_1\",\"part\":{\"type\":\"summary_text\",\"text\":\"\"}}\n\n"),
					[]byte("event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":1,\"item\":{\"id\":\"msg_1\",\"type\":\"message\",\"status\":\"in_progress\",\"role\":\"assistant\",\"content\":[]}}\n\n"),
					[]byte("event: response.content_part.added\ndata: {\"type\":\"response.content_part.added\",\"item_id\":\"msg_1\",\"part\":{\"type\":\"output_text\",\"text\":\"\",\"annotations\":[]}}\n\n"),
				},
				err: &sameAuthReusedWSError{
					authErr: &coreauth.Error{
						Code:       "response_stream_incomplete",
						Message:    "upstream responses websocket closed before response.completed: websocket: close 1000 (normal)",
						Retryable:  true,
						HTTPStatus: http.StatusBadGateway,
					},
				},
			},
			{
				payloads: [][]byte{
					[]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_recovered\"}}\n\n"),
					[]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"recovered-same-auth\"}\n\n"),
					[]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_recovered\",\"output\":[]}}\n\n"),
				},
			},
		},
	}
	// Single-account pool proves same-account fresh-transport recovery works
	// without needing another credential in the pool.
	manager := newFailoverTestManager(t, executor, "codex", "solo-a")
	handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{RequestLog: true}, manager)

	_, dataChan, errChan, startErr := startResponsesTestStream(t, handler)
	if startErr != nil {
		t.Fatalf("startErr = %+v", startErr)
	}
	out := drainStream(t, dataChan, errChan)
	if out.err != nil {
		t.Fatalf("unexpected stream error: %+v", out)
	}
	if strings.Contains(out.payload, "resp_stale") || strings.Contains(out.payload, "rs_1") {
		t.Fatalf("failed attempt placeholders leaked into output: %q", out.payload)
	}
	if !strings.Contains(out.payload, "resp_recovered") || !strings.Contains(out.payload, "recovered-same-auth") {
		t.Fatalf("missing recovered output: %q", out.payload)
	}
	calls := executor.AuthIDs()
	fresh := executor.FreshTransports()
	if len(calls) != 2 || calls[0] != "solo-a" || calls[1] != "solo-a" {
		t.Fatalf("calls = %v, want two attempts on solo-a", calls)
	}
	if len(fresh) != 2 || fresh[0] || !fresh[1] {
		t.Fatalf("freshTransports = %v, want [false, true]", fresh)
	}
}

func TestResponsesBootstrapSameAuthRetryFallsOverOnSecondFailure(t *testing.T) {
	reusedErr := &sameAuthReusedWSError{
		authErr: &coreauth.Error{
			Code:       "response_stream_incomplete",
			Message:    "upstream responses websocket closed before response.completed: websocket: close 1012",
			Retryable:  true,
			HTTPStatus: http.StatusBadGateway,
		},
	}
	t.Run("preferred_account_retries_same_account_once_then_fails_over", func(t *testing.T) {
		executor := &scriptedStreamExecutor{
			provider: "codex",
			steps: []streamStep{
				{
					payloads: [][]byte{[]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\"}}\n\n")},
					err:      reusedErr,
				},
				{
					payloads: [][]byte{[]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_2\"}}\n\n")},
					err:      reusedErr,
				},
				{
					payloads: [][]byte{
						[]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_3\"}}\n\n"),
						[]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"from-backup\"}\n\n"),
						[]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_3\",\"output\":[]}}\n\n"),
					},
				},
			},
		}
		manager := newFailoverTestManagerWithPerAuthAttributes(t, executor, "codex", map[string]map[string]string{
			"acc-a": {"priority": "100"},
			"acc-b": {"priority": "10"},
		}, "acc-a", "acc-b")
		handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, manager)

		_, dataChan, errChan, startErr := startResponsesTestStream(t, handler)
		if startErr != nil {
			t.Fatalf("startErr = %+v", startErr)
		}
		out := drainStream(t, dataChan, errChan)
		if out.err != nil || !strings.Contains(out.payload, "from-backup") {
			t.Fatalf("outcome = %+v, want recovery on second account", out)
		}
		calls := executor.AuthIDs()
		fresh := executor.FreshTransports()
		if len(calls) != 3 || calls[1] != calls[0] || calls[2] == calls[0] {
			t.Fatalf("calls = %v, want [primary, primary, backup]", calls)
		}
		if len(fresh) != 3 || fresh[0] || !fresh[1] || fresh[2] {
			t.Fatalf("freshTransports = %v, want [false, true, false]", fresh)
		}
	})

	t.Run("non_sticky_does_not_bounce_back_to_first_failed_account", func(t *testing.T) {
		executor := &scriptedStreamExecutor{
			provider: "codex",
			steps: []streamStep{
				{
					payloads: [][]byte{[]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\"}}\n\n")},
					err:      reusedErr,
				},
				{
					payloads: [][]byte{[]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_2\"}}\n\n")},
					err:      reusedErr,
				},
				{
					payloads: [][]byte{
						[]byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_3\"}}\n\n"),
						[]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"from-third\"}\n\n"),
						[]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_3\",\"output\":[]}}\n\n"),
					},
				},
			},
		}
		manager := newFailoverTestManager(t, executor, "codex", "acc-a", "acc-b", "acc-c")
		handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, manager)

		_, dataChan, errChan, startErr := startResponsesTestStream(t, handler)
		if startErr != nil {
			t.Fatalf("startErr = %+v", startErr)
		}
		out := drainStream(t, dataChan, errChan)
		if out.err != nil || !strings.Contains(out.payload, "from-third") {
			t.Fatalf("outcome = %+v, want recovery on third account", out)
		}
		calls := executor.AuthIDs()
		fresh := executor.FreshTransports()
		if len(calls) != 3 || calls[2] == calls[0] || calls[2] == calls[1] {
			t.Fatalf("calls = %v, want third attempt on a fresh third account without bouncing back", calls)
		}
		if len(fresh) != 3 || fresh[0] || !fresh[1] || fresh[2] {
			t.Fatalf("freshTransports = %v, want [false, true, false]", fresh)
		}
	})
}

func TestClassifyResponsesBootstrapChunkSubstantiveGuards(t *testing.T) {
	substantive := []string{
		`event: response.output_item.added` + "\n" + `data: {"type":"response.output_item.added","item":{"type":"function_call","call_id":"call_1","name":"exec_command","arguments":""}}` + "\n\n",
		`event: response.output_item.added` + "\n" + `data: {"type":"response.output_item.added","item":{"type":"reasoning","summary":[{"type":"summary_text","text":"thinking"}]}}` + "\n\n",
		`event: response.output_item.added` + "\n" + `data: {"type":"response.output_item.added","item":{"type":"reasoning","encrypted_content":"enc_abc","summary":[]}}` + "\n\n",
		`event: response.output_item.added` + "\n" + `data: {"type":"response.output_item.added","item":{"type":"message","content":[{"type":"output_text","text":"hi"}]}}` + "\n\n",
		`event: response.content_part.added` + "\n" + `data: {"type":"response.content_part.added","part":{"type":"output_text","text":"hi"}}` + "\n\n",
		`event: response.reasoning_summary_part.added` + "\n" + `data: {"type":"response.reasoning_summary_part.added","part":{"type":"summary_text","text":"step 1"}}` + "\n\n",
	}
	for _, raw := range substantive {
		if got := classifyResponsesBootstrapChunk([]byte(raw)); got != responsesChunkSubstantive {
			t.Fatalf("chunk %q classified as %v, want responsesChunkSubstantive", raw, got)
		}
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
