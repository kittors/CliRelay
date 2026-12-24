package executor

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/router-for-me/CLIProxyAPI/v6/internal/translator"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
)

type ctxCheckBody struct {
	ctx context.Context
	r   *strings.Reader
}

func (b *ctxCheckBody) Read(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	return b.r.Read(p)
}

func (b *ctxCheckBody) Close() error { return nil }

func newCtxCheckResponse(req *http.Request, status int, contentType, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     http.Header{"Content-Type": []string{contentType}},
		Body:       &ctxCheckBody{ctx: req.Context(), r: strings.NewReader(body)},
		Request:    req,
	}
}

type stalledStreamReadCloser struct {
	ctx      context.Context
	closedCh chan struct{}
	once     atomic.Bool
	canceled atomic.Bool
}

func newStalledStreamReadCloser(ctx context.Context) *stalledStreamReadCloser {
	return &stalledStreamReadCloser{
		ctx:      ctx,
		closedCh: make(chan struct{}),
	}
}

func (r *stalledStreamReadCloser) Read(_ []byte) (int, error) {
	select {
	case <-r.ctx.Done():
		r.canceled.Store(true)
		return 0, r.ctx.Err()
	case <-r.closedCh:
		return 0, io.EOF
	}
}

func (r *stalledStreamReadCloser) Close() error {
	if r.once.CompareAndSwap(false, true) {
		close(r.closedCh)
	}
	return nil
}

func waitForIdleTimerFast(t *testing.T, clock *fakeIdleClock, cancel context.CancelFunc) *fakeIdleTimer {
	t.Helper()
	select {
	case timer := <-clock.armedCh:
		return timer
	case <-time.After(500 * time.Millisecond):
		cancel()
		t.Fatal("expected stream idle timer to arm")
		return nil
	}
}

func assertIdleTimeout504(t *testing.T, err error) {
	t.Helper()
	if !isUpstreamStreamIdleTimeout(err) {
		t.Fatalf("expected ErrUpstreamStreamIdleTimeout, got %T: %v", err, err)
	}
	se, ok := err.(interface{ StatusCode() int })
	if !ok || se.StatusCode() != http.StatusGatewayTimeout {
		t.Fatalf("expected StatusCode 504, got %T: %v", err, err)
	}
}

func newGeminiCLITestAuth() *cliproxyauth.Auth {
	return &cliproxyauth.Auth{
		ID:       "gemini-cli-idle-test",
		Provider: "gemini-cli",
		Status:   cliproxyauth.StatusActive,
		Metadata: map[string]any{
			"project_id": "proj-test",
			"token": map[string]any{
				"access_token": "test-access-token",
				"token_type":   "Bearer",
				"expiry":       time.Now().Add(time.Hour).Format(time.RFC3339),
			},
		},
	}
}

func TestStreamIdleFixGeminiCLINon2xxReadsBodyBeforeRelease(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       string
		wantSubstr string
	}{
		{
			name:       "rate_limit_429_preserves_body",
			status:     http.StatusTooManyRequests,
			body:       `{"error":{"code":429,"message":"quota exhausted for project","status":"RESOURCE_EXHAUSTED"}}`,
			wantSubstr: "quota exhausted for project",
		},
		{
			name:       "forbidden_403_preserves_body",
			status:     http.StatusForbidden,
			body:       `{"error":{"code":403,"message":"permission denied for project","status":"PERMISSION_DENIED"}}`,
			wantSubstr: "permission denied for project",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			ctx := cliproxyexecutor.WithRoundTripper(context.Background(), roundTripperFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				return newCtxCheckResponse(r, tc.status, "application/json", tc.body), nil
			}))
			_, err := NewGeminiCLIExecutor(newIdleTestCfg(20)).ExecuteStream(ctx, newGeminiCLITestAuth(), cliproxyexecutor.Request{
				Model:   "gemini-2.5-pro",
				Payload: []byte(`{"model":"gemini-2.5-pro","stream":true,"messages":[{"role":"user","content":"hi"}]}`),
			}, cliproxyexecutor.Options{
				SourceFormat: sdktranslator.FromString("openai"),
				Stream:       true,
			})
			if err == nil {
				t.Fatalf("expected status %d error, got nil", tc.status)
			}
			se, ok := err.(interface{ StatusCode() int })
			if !ok || se.StatusCode() != tc.status {
				t.Fatalf("err = %v (%T), want StatusCode %d", err, err, tc.status)
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("err = %q, want substring %q", err.Error(), tc.wantSubstr)
			}
			// cliPreviewFallbackOrder currently returns nil for every model, so
			// there is no active fallback model beyond the requested one.
			if calls != 1 {
				t.Fatalf("calls = %d, want 1", calls)
			}
		})
	}
}

func TestStreamIdleFixAntigravityNon2xxReadsBodyBeforeRelease(t *testing.T) {
	const retry429Body = `{"error":{"code":429,"message":"quota exhausted on daily","status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"2.5s"}]}}`
	req := cliproxyexecutor.Request{
		Model:   "gemini-4-neon-medium",
		Payload: []byte(`{"model":"gemini-4-neon-medium","messages":[{"role":"user","content":"hi"}]}`),
	}

	for _, mode := range []struct {
		name      string
		nonStream bool
	}{
		{name: "stream", nonStream: false},
		{name: "nonstream", nonStream: true},
	} {
		t.Run(mode.name+"/429_preserves_body_and_retry_after", func(t *testing.T) {
			ctx := cliproxyexecutor.WithRoundTripper(context.Background(), agRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
				return newCtxCheckResponse(r, http.StatusTooManyRequests, "application/json", retry429Body), nil
			}))
			exec := NewAntigravityExecutor(newIdleTestCfg(20))
			var err error
			if mode.nonStream {
				_, err = exec.Execute(ctx, agTestAuth(""), req, cliproxyexecutor.Options{
					SourceFormat: sdktranslator.FromString("openai"),
				})
			} else {
				_, err = exec.ExecuteStream(ctx, agTestAuth(""), req, cliproxyexecutor.Options{
					SourceFormat: sdktranslator.FromString("openai"),
					Stream:       true,
				})
			}
			if err == nil {
				t.Fatal("expected 429 error, got nil")
			}
			sErr, ok := err.(statusErr)
			if !ok || sErr.code != http.StatusTooManyRequests {
				t.Fatalf("err = %v (%T), want statusErr 429", err, err)
			}
			if !strings.Contains(sErr.msg, "quota exhausted on daily") {
				t.Fatalf("sErr.msg = %q, lost upstream 429 body", sErr.msg)
			}
			if sErr.retryAfter == nil || *sErr.retryAfter != 2500*time.Millisecond {
				t.Fatalf("sErr.retryAfter = %v, want 2.5s", sErr.retryAfter)
			}
		})

		t.Run(mode.name+"/lockdown_403_falls_back_to_next_host", func(t *testing.T) {
			var seen []string
			ctx := cliproxyexecutor.WithRoundTripper(context.Background(), agRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
				seen = append(seen, r.URL.Scheme+"://"+r.URL.Host)
				if len(seen) == 1 {
					return newCtxCheckResponse(r, http.StatusForbidden, "text/html; charset=utf-8", agTestSandboxLockdownHTML), nil
				}
				return agSSEResponse(r), nil
			}))
			exec := NewAntigravityExecutor(newIdleTestCfg(20))
			if mode.nonStream {
				resp, err := exec.Execute(ctx, agTestAuth(""), req, cliproxyexecutor.Options{
					SourceFormat: sdktranslator.FromString("openai"),
				})
				if err != nil {
					t.Fatalf("Execute error = %v, want fallback success", err)
				}
				if len(resp.Payload) == 0 {
					t.Fatal("expected non-empty response payload after fallback")
				}
			} else {
				res, err := exec.ExecuteStream(ctx, agTestAuth(""), req, cliproxyexecutor.Options{
					SourceFormat: sdktranslator.FromString("openai"),
					Stream:       true,
				})
				if err != nil {
					t.Fatalf("ExecuteStream error = %v, want fallback success", err)
				}
				for range res.Chunks {
				}
			}
			if len(seen) != 2 || seen[0] != antigravityBaseURLDaily || seen[1] != antigravitySandboxBaseURLDaily {
				t.Fatalf("hosts = %v, want [%s %s]", seen, antigravityBaseURLDaily, antigravitySandboxBaseURLDaily)
			}
		})
	}

	t.Run("reopener_preserves_error_body", func(t *testing.T) {
		var calls int
		client := &http.Client{
			Transport: agRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					return newCtxCheckResponse(r, http.StatusForbidden, "text/html; charset=utf-8", agTestSandboxLockdownHTML), nil
				}
				return newCtxCheckResponse(r, http.StatusTooManyRequests, "application/json", retry429Body), nil
			}),
		}
		exec := NewAntigravityExecutor(newIdleTestCfg(20))
		reopener := antigravityReopener{
			executor: exec,
			ctx:      context.Background(),
			cfg:      exec.cfg,
			auth:     agTestAuth(""),
			token:    "test-access-token",
			model:    "gemini-4-neon-medium",
			payload:  []byte(`{"request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}}`),
			baseURLs: []string{antigravityBaseURLDaily, antigravitySandboxBaseURLDaily},
			client:   client,
			recorder: UpstreamRecorder{},
		}
		resp, err := reopener.open()
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if err == nil {
			t.Fatal("expected 429 error from reopener.open(), got nil")
		}
		sErr, ok := err.(statusErr)
		if !ok || sErr.code != http.StatusTooManyRequests {
			t.Fatalf("err = %v (%T), want statusErr 429", err, err)
		}
		if !strings.Contains(sErr.msg, "quota exhausted on daily") {
			t.Fatalf("reopener error body = %q, lost upstream 429 body", sErr.msg)
		}
		if calls != 2 {
			t.Fatalf("calls = %d, want 2", calls)
		}
	})
}

func TestStreamIdleFixCodexExecuteCancelsStalledStream(t *testing.T) {
	clock := newFakeIdleClock(t)
	baseGoroutines, _ := liveGoroutinesExcludingUsageManager()
	upstreamCanceled := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-r.Context().Done():
			upstreamCanceled <- struct{}{}
		case <-time.After(5 * time.Second):
		}
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	auth := &cliproxyauth.Auth{
		ID:       "idle-codex-exec",
		Provider: "codex",
		Attributes: map[string]string{
			"base_url": server.URL,
		},
		Metadata: map[string]any{
			"access_token": "test-token",
			"account_id":   "acct-1",
		},
	}
	errCh := make(chan error, 1)
	go func() {
		_, err := NewCodexExecutor(newIdleTestCfg(20)).Execute(ctx, auth, cliproxyexecutor.Request{
			Model:   "gpt-5.4",
			Payload: []byte(`{"model":"gpt-5.4","stream":false,"input":"hi"}`),
		}, cliproxyexecutor.Options{
			SourceFormat: sdktranslator.FormatOpenAIResponse,
		})
		errCh <- err
	}()

	timer := waitForIdleTimerFast(t, clock, cancel)
	if !timer.fire() {
		t.Fatal("expected idle timer to fire")
	}
	select {
	case err := <-errCh:
		assertIdleTimeout504(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("Codex Execute remained blocked after idle timeout fired")
	}
	select {
	case <-upstreamCanceled:
	case <-time.After(time.Second):
		t.Fatal("upstream Codex stream was not canceled")
	}
	server.Close()
	waitForGoroutinesToSettle(t, baseGoroutines)
}

func TestStreamIdleFixXAIExecuteCancelsStalledStream(t *testing.T) {
	clock := newFakeIdleClock(t)
	baseGoroutines, _ := liveGoroutinesExcludingUsageManager()
	var stalled *stalledStreamReadCloser
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reqCtx := cliproxyexecutor.WithRoundTripper(ctx, roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		stalled = newStalledStreamReadCloser(r.Context())
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       stalled,
			Request:    r,
		}, nil
	}))
	errCh := make(chan error, 1)
	go func() {
		_, err := NewXAIExecutor(newIdleTestCfg(20)).Execute(reqCtx, xaiNamespaceTestAuth(), cliproxyexecutor.Request{
			Model:   "grok-4.5",
			Payload: []byte(`{"model":"grok-4.5","stream":false,"input":"hi"}`),
		}, cliproxyexecutor.Options{
			SourceFormat: sdktranslator.FormatOpenAIResponse,
		})
		errCh <- err
	}()

	timer := waitForIdleTimerFast(t, clock, cancel)
	if !timer.fire() {
		t.Fatal("expected idle timer to fire")
	}
	select {
	case err := <-errCh:
		assertIdleTimeout504(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("xAI Execute remained blocked after idle timeout fired")
	}
	if stalled == nil || !stalled.canceled.Load() {
		t.Fatal("upstream xAI stream context was not canceled")
	}
	waitForGoroutinesToSettle(t, baseGoroutines)
}

func TestStreamIdleFixClaudeOpenAIExecuteCancelsStalledStream(t *testing.T) {
	clock := newFakeIdleClock(t)
	baseGoroutines, _ := liveGoroutinesExcludingUsageManager()
	upstreamCanceled := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-r.Context().Done():
			upstreamCanceled <- struct{}{}
		case <-time.After(5 * time.Second):
		}
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	auth := &cliproxyauth.Auth{
		ID:       "idle-claude-openai-exec",
		Provider: "claude",
		Attributes: map[string]string{
			"api_key":                   "sk-ant-test",
			"base_url":                  server.URL,
			"skip_anthropic_processing": "true",
		},
	}
	errCh := make(chan error, 1)
	go func() {
		_, err := NewClaudeExecutor(newIdleTestCfg(20)).Execute(ctx, auth, cliproxyexecutor.Request{
			Model:   "claude-sonnet-4-20250514",
			Payload: []byte(`{"model":"claude-sonnet-4-20250514","stream":false,"messages":[{"role":"user","content":"hi"}]}`),
		}, cliproxyexecutor.Options{
			SourceFormat: sdktranslator.FromString("openai"),
		})
		errCh <- err
	}()

	timer := waitForIdleTimerFast(t, clock, cancel)
	if !timer.fire() {
		t.Fatal("expected idle timer to fire")
	}
	select {
	case err := <-errCh:
		assertIdleTimeout504(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("Claude Execute remained blocked after idle timeout fired")
	}
	select {
	case <-upstreamCanceled:
	case <-time.After(time.Second):
		t.Fatal("upstream Claude SSE stream was not canceled")
	}
	server.Close()
	waitForGoroutinesToSettle(t, baseGoroutines)
}

func TestStreamIdleFixClaudeNativeNonStreamDoesNotArmTimer(t *testing.T) {
	clock := newFakeIdleClock(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-20250514","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer server.Close()

	auth := &cliproxyauth.Auth{
		ID:       "idle-claude-native-exec",
		Provider: "claude",
		Attributes: map[string]string{
			"api_key":                   "sk-ant-test",
			"base_url":                  server.URL,
			"skip_anthropic_processing": "true",
		},
	}
	resp, err := NewClaudeExecutor(newIdleTestCfg(20)).Execute(context.Background(), auth, cliproxyexecutor.Request{
		Model:   "claude-sonnet-4-20250514",
		Payload: []byte(`{"model":"claude-sonnet-4-20250514","stream":false,"max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`),
	}, cliproxyexecutor.Options{
		SourceFormat: sdktranslator.FromString("claude"),
	})
	if err != nil {
		t.Fatalf("Claude native non-stream Execute error: %v", err)
	}
	if !strings.Contains(string(resp.Payload), `"msg_1"`) {
		t.Fatalf("unexpected response payload: %s", resp.Payload)
	}
	if got := clock.count(); got != 0 {
		t.Fatalf("expected 0 idle timers for native Claude non-stream JSON, got %d", got)
	}
}

func TestStreamIdleFixCodexImageViaResponsesCancelsStalledStream(t *testing.T) {
	clock := newFakeIdleClock(t)
	baseGoroutines, _ := liveGoroutinesExcludingUsageManager()
	var calls atomic.Int32
	upstreamCanceled := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-r.Context().Done():
			upstreamCanceled <- struct{}{}
		case <-time.After(5 * time.Second):
		}
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	auth := &cliproxyauth.Auth{
		ID:       "idle-codex-image-responses",
		Provider: "codex",
		Status:   cliproxyauth.StatusActive,
		Attributes: map[string]string{
			"base_url": server.URL + "/backend-api/codex",
		},
		Metadata: map[string]any{
			"access_token": "token",
			"account_id":   "account-1",
		},
	}
	errCh := make(chan error, 1)
	go func() {
		_, err := NewCodexExecutor(newIdleTestCfg(20)).Execute(ctx, auth, cliproxyexecutor.Request{
			Model:   "gpt-image-2",
			Payload: []byte(`{"model":"gpt-image-2","prompt":"draw a fox"}`),
			Format:  sdktranslator.FromString("openai"),
		}, cliproxyexecutor.Options{
			Alt: codexImageGenerationAlt,
		})
		errCh <- err
	}()

	timer := waitForIdleTimerFast(t, clock, cancel)
	if !timer.fire() {
		t.Fatal("expected idle timer to fire")
	}
	select {
	case err := <-errCh:
		assertIdleTimeout504(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("Codex image responses path remained blocked after idle timeout fired")
	}
	select {
	case <-upstreamCanceled:
	case <-time.After(time.Second):
		t.Fatal("upstream Codex image responses stream was not canceled")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("responses image calls = %d, want 1", got)
	}
	server.Close()
	waitForGoroutinesToSettle(t, baseGoroutines)
}

func TestStreamIdleFixCodexImageConversationCancelsStalledStream(t *testing.T) {
	clock := newFakeIdleClock(t)
	baseGoroutines, _ := liveGoroutinesExcludingUsageManager()
	upstreamCanceled := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/backend-api/sentinel/chat-requirements":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"chat-token","arkose":{"required":false},"proofofwork":{"required":false}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/backend-api/conversation/init":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/backend-api/f/conversation/prepare":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"conduit_token":"conduit-token"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/backend-api/f/conversation":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-r.Context().Done():
				upstreamCanceled <- struct{}{}
			case <-time.After(5 * time.Second):
			}
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	originalBaseURL := codexImageChatGPTBaseURL
	codexImageChatGPTBaseURL = server.URL
	defer func() {
		codexImageChatGPTBaseURL = originalBaseURL
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		_, _, err := NewCodexExecutor(newIdleTestCfg(20)).executeCodexImageOnce(
			ctx,
			server.Client(),
			http.Header{},
			&codexImageRequest{Model: "gpt-image-2", Prompt: "draw a fox", N: 1},
			&codexChatRequirements{Token: "chat-token"},
			"",
			0,
		)
		errCh <- err
	}()

	timer := waitForIdleTimerFast(t, clock, cancel)
	if !timer.fire() {
		t.Fatal("expected idle timer to fire")
	}
	select {
	case err := <-errCh:
		assertIdleTimeout504(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("Codex image conversation path remained blocked after idle timeout fired")
	}
	select {
	case <-upstreamCanceled:
	case <-time.After(time.Second):
		t.Fatal("upstream Codex image conversation stream was not canceled")
	}
	server.Close()
	waitForGoroutinesToSettle(t, baseGoroutines)
}
