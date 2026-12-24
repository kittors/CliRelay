package executor

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
)

type fakeIdleTimer struct {
	mu      sync.Mutex
	stopped bool
	fired   bool
	delay   time.Duration
	fn      func()
}

func (t *fakeIdleTimer) Stop() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped || t.fired {
		return false
	}
	t.stopped = true
	return true
}

func (t *fakeIdleTimer) fire() bool {
	t.mu.Lock()
	if t.stopped || t.fired {
		t.mu.Unlock()
		return false
	}
	t.fired = true
	fn := t.fn
	t.mu.Unlock()
	fn()
	return true
}

func (t *fakeIdleTimer) isStopped() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stopped
}

type fakeIdleClock struct {
	mu      sync.Mutex
	timers  []*fakeIdleTimer
	armedCh chan *fakeIdleTimer
}

func newFakeIdleClock(t *testing.T) *fakeIdleClock {
	t.Helper()
	clock := &fakeIdleClock{
		armedCh: make(chan *fakeIdleTimer, 16),
	}
	prev := streamIdleAfterFunc
	streamIdleAfterFunc = func(d time.Duration, f func()) streamIdleTimer {
		timer := &fakeIdleTimer{delay: d, fn: f}
		clock.mu.Lock()
		clock.timers = append(clock.timers, timer)
		clock.mu.Unlock()
		clock.armedCh <- timer
		return timer
	}
	t.Cleanup(func() {
		streamIdleAfterFunc = prev
	})
	return clock
}

func (c *fakeIdleClock) nextTimer(t *testing.T) *fakeIdleTimer {
	t.Helper()
	select {
	case timer := <-c.armedCh:
		return timer
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for stream idle timer to arm")
		return nil
	}
}

func (c *fakeIdleClock) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

func waitForGoroutinesToSettle(t *testing.T, before int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		count, _ := liveGoroutinesExcludingUsageManager()
		if count <= before {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	count, stack := liveGoroutinesExcludingUsageManager()
	t.Fatalf("goroutines did not exit: before=%d after=%d\n%s", before, count, stack)
}

// liveGoroutinesExcludingUsageManager excludes process-wide background workers
// started lazily via sync.Once in a test binary (usage.Manager and Codex cache cleanup).
func liveGoroutinesExcludingUsageManager() (int, string) {
	buf := make([]byte, 64*1024)
	n := runtime.Stack(buf, true)
	raw := string(buf[:n])
	blocks := strings.Split(raw, "\n\n")
	count := 0
	for _, block := range blocks {
		block = strings.TrimSpace(block)
		if block == "" {
			continue
		}
		if strings.Contains(block, "sdk/cliproxy/usage.(*Manager).run(") ||
			strings.Contains(block, "internal/runtime/executor.startCodexCacheCleanup.func1(") {
			continue
		}
		count++
	}
	return count, raw
}

func newIdleTestCfg(seconds int) *config.Config {
	return &config.Config{
		SDKConfig: config.SDKConfig{
			Streaming: config.StreamingConfig{
				IdleTimeoutSeconds: new(seconds),
			},
		},
	}
}

func newIdleOpenAIAuth(baseURL string) *cliproxyauth.Auth {
	return &cliproxyauth.Auth{
		ID:       "idle-openai-compat",
		Provider: "openai-compatibility",
		Attributes: map[string]string{
			"api_key":  "test-key",
			"base_url": baseURL,
		},
	}
}

func newIdleOpenAIReq() cliproxyexecutor.Request {
	return cliproxyexecutor.Request{
		Model:   "gpt-4o-mini",
		Payload: []byte(`{"model":"gpt-4o-mini","stream":true,"messages":[{"role":"user","content":"hi"}]}`),
	}
}

func TestStreamIdleTimeoutCancelsHungOpenAICompatStream(t *testing.T) {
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

	exec := NewOpenAICompatExecutor("openai-compatibility", newIdleTestCfg(600))
	res, err := exec.ExecuteStream(ctx, newIdleOpenAIAuth(server.URL), newIdleOpenAIReq(), cliproxyexecutor.Options{
		SourceFormat: sdktranslator.FromString("openai"),
		Stream:       true,
	})
	if err != nil {
		t.Fatalf("ExecuteStream error: %v", err)
	}

	timer := clock.nextTimer(t)
	if timer.delay != 10*time.Minute {
		t.Fatalf("timer delay = %v, want 10m", timer.delay)
	}
	if !timer.fire() {
		t.Fatal("expected first idle timer to fire")
	}

	var gotErr error
	for chunk := range res.Chunks {
		if chunk.Err != nil {
			gotErr = chunk.Err
		}
		if bytes.Contains(chunk.Payload, []byte("[DONE]")) {
			t.Fatalf("unexpected [DONE] payload before idle timeout: %q", chunk.Payload)
		}
	}
	if !isUpstreamStreamIdleTimeout(gotErr) {
		t.Fatalf("expected ErrUpstreamStreamIdleTimeout, got %T (%v)", gotErr, gotErr)
	}
	if errors.Is(gotErr, context.Canceled) || errors.Is(gotErr, context.DeadlineExceeded) {
		t.Fatalf("idle timeout error must not unwrap to context cancellation: %v", gotErr)
	}
	if sc, ok := gotErr.(interface{ StatusCode() int }); !ok || sc.StatusCode() != http.StatusGatewayTimeout {
		t.Fatalf("expected HTTP 504 idle timeout error, got %T (%v)", gotErr, gotErr)
	}
	if ctx.Err() != nil {
		t.Fatalf("outer request context must not be canceled: %v", ctx.Err())
	}
	select {
	case <-upstreamCanceled:
	case <-time.After(time.Second):
		t.Fatal("upstream request context was not canceled after stream idle timeout")
	}
	server.Close()
	waitForGoroutinesToSettle(t, baseGoroutines)
}

func TestStreamIdleTimeoutMidStreamAndNoFakeDone(t *testing.T) {
	cases := []struct {
		name      string
		run       func(ctx context.Context, baseURL string) (*cliproxyexecutor.StreamResult, error)
		firstLine string
	}{
		{
			name: "openai-compat",
			run: func(ctx context.Context, baseURL string) (*cliproxyexecutor.StreamResult, error) {
				return NewOpenAICompatExecutor("openai-compatibility", newIdleTestCfg(12)).ExecuteStream(ctx, newIdleOpenAIAuth(baseURL), newIdleOpenAIReq(), cliproxyexecutor.Options{
					SourceFormat: sdktranslator.FromString("openai"),
					Stream:       true,
				})
			},
			firstLine: "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n",
		},
		{
			name: "gemini-skips-fake-done",
			run: func(ctx context.Context, baseURL string) (*cliproxyexecutor.StreamResult, error) {
				auth := &cliproxyauth.Auth{
					ID:       "idle-gemini",
					Provider: "gemini",
					Attributes: map[string]string{
						"api_key":  "test-key",
						"base_url": baseURL,
					},
				}
				return NewGeminiExecutor(newIdleTestCfg(12)).ExecuteStream(ctx, auth, cliproxyexecutor.Request{
					Model:   "gemini-2.5-flash",
					Payload: []byte(`{"model":"gemini-2.5-flash","stream":true,"messages":[{"role":"user","content":"hi"}]}`),
				}, cliproxyexecutor.Options{
					SourceFormat: sdktranslator.FromString("openai"),
					Stream:       true,
				})
			},
			firstLine: "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hi\"}]},\"index\":0}]}\n\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clock := newFakeIdleClock(t)
			baseGoroutines, _ := liveGoroutinesExcludingUsageManager()
			upstreamCanceled := make(chan struct{}, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, tc.firstLine)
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

			res, err := tc.run(context.Background(), server.URL)
			if err != nil {
				t.Fatalf("ExecuteStream error: %v", err)
			}

			// Wait until the first payload chunk arrives and the reader blocks waiting
			// for the next upstream line, then fire that stalled read's timer.
			var sawPayload bool
			select {
			case chunk, ok := <-res.Chunks:
				if !ok {
					t.Fatal("stream closed before first chunk")
				}
				if chunk.Err != nil {
					t.Fatalf("unexpected error before payload: %v", chunk.Err)
				}
				sawPayload = len(chunk.Payload) > 0
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for first chunk")
			}
			if !sawPayload {
				t.Fatal("expected non-empty first payload chunk")
			}

			var lastTimer *fakeIdleTimer
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				select {
				case tm := <-clock.armedCh:
					lastTimer = tm
				default:
					if lastTimer != nil && !lastTimer.isStopped() {
						goto fire
					}
					time.Sleep(5 * time.Millisecond)
				}
			}
		fire:
			if lastTimer == nil || !lastTimer.fire() {
				t.Fatalf("failed to fire stalled mid-stream idle timer (lastTimer=%v)", lastTimer)
			}

			var gotErr error
			for chunk := range res.Chunks {
				if chunk.Err != nil {
					gotErr = chunk.Err
				}
				if bytes.Contains(chunk.Payload, []byte("[DONE]")) {
					t.Fatalf("unexpected fake [DONE] on idle timeout: %q", chunk.Payload)
				}
			}
			if !isUpstreamStreamIdleTimeout(gotErr) {
				t.Fatalf("expected ErrUpstreamStreamIdleTimeout, got %T (%v)", gotErr, gotErr)
			}
			select {
			case <-upstreamCanceled:
			case <-time.After(time.Second):
				t.Fatal("upstream was not canceled after mid-stream idle timeout")
			}
			server.Close()
			waitForGoroutinesToSettle(t, baseGoroutines)
		})
	}
}

func TestStreamIdleTimeoutResetsOnHeartbeats(t *testing.T) {
	clock := newFakeIdleClock(t)
	baseGoroutines, _ := liveGoroutinesExcludingUsageManager()

	sendNext := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		for {
			select {
			case <-r.Context().Done():
				return
			case msg, ok := <-sendNext:
				if !ok {
					return
				}
				_, _ = io.WriteString(w, msg)
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
			}
		}
	}))
	defer server.Close()

	res, err := NewOpenAICompatExecutor("openai-compatibility", newIdleTestCfg(15)).ExecuteStream(
		context.Background(),
		newIdleOpenAIAuth(server.URL),
		newIdleOpenAIReq(),
		cliproxyexecutor.Options{
			SourceFormat: sdktranslator.FromString("openai"),
			Stream:       true,
		},
	)
	if err != nil {
		t.Fatalf("ExecuteStream error: %v", err)
	}

	t1 := clock.nextTimer(t)
	sendNext <- ": keepalive 1\n\n"
	t2 := clock.nextTimer(t)
	if !t1.isStopped() {
		t.Fatal("first timer must be stopped after heartbeat comment")
	}
	sendNext <- ": keepalive 2\n\n"
	t3 := clock.nextTimer(t)
	if !t2.isStopped() {
		t.Fatal("second timer must be stopped after second heartbeat comment")
	}
	sendNext <- "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"done\"}}]}\n\n"
	close(sendNext)

	var gotPayload []byte
	for chunk := range res.Chunks {
		if chunk.Err != nil {
			t.Fatalf("unexpected stream error: %v", chunk.Err)
		}
		gotPayload = append(gotPayload, chunk.Payload...)
	}
	if !strings.Contains(string(gotPayload), "done") {
		t.Fatalf("expected payload containing 'done', got %q", gotPayload)
	}
	if !t3.isStopped() {
		t.Fatal("timer after heartbeat must be stopped once stream finishes")
	}
	server.Close()
	waitForGoroutinesToSettle(t, baseGoroutines)
}

func TestStreamIdleTimeoutDoesNotFireWhileDownstreamIsSlow(t *testing.T) {
	clock := newFakeIdleClock(t)
	baseGoroutines, _ := liveGoroutinesExcludingUsageManager()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"first\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"second\"}}]}\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}))
	defer server.Close()

	res, err := NewOpenAICompatExecutor("openai-compatibility", newIdleTestCfg(10)).ExecuteStream(
		context.Background(),
		newIdleOpenAIAuth(server.URL),
		newIdleOpenAIReq(),
		cliproxyexecutor.Options{
			SourceFormat: sdktranslator.FromString("openai"),
			Stream:       true,
		},
	)
	if err != nil {
		t.Fatalf("ExecuteStream error: %v", err)
	}

	// Do not read res.Chunks yet: the producer goroutine blocks sending the first
	// chunk to the slow downstream consumer. Every timer armed so far must be stopped.
	t1 := clock.nextTimer(t)
	deadline := time.Now().Add(2 * time.Second)
	for !t1.isStopped() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !t1.isStopped() {
		t.Fatal("read timer must be stopped while blocked writing to slow downstream")
	}
	// Attempting to fire the stopped timer during downstream backpressure must be a no-op.
	if t1.fire() {
		t.Fatal("stopped timer must not fire while downstream is slow")
	}

	var got strings.Builder
	for chunk := range res.Chunks {
		if chunk.Err != nil {
			t.Fatalf("unexpected error with slow downstream: %v", chunk.Err)
		}
		got.Write(chunk.Payload)
	}
	if !strings.Contains(got.String(), "first") || !strings.Contains(got.String(), "second") {
		t.Fatalf("expected both chunks, got %q", got.String())
	}
	server.Close()
	waitForGoroutinesToSettle(t, baseGoroutines)
}

func TestStreamIdleTimeoutDisabledWhenZero(t *testing.T) {
	clock := newFakeIdleClock(t)
	baseGoroutines, _ := liveGoroutinesExcludingUsageManager()

	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-release:
			_, _ = io.WriteString(w, "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"late\"}}]}\n\n")
		case <-r.Context().Done():
		}
	}))
	defer server.Close()

	res, err := NewOpenAICompatExecutor("openai-compatibility", newIdleTestCfg(0)).ExecuteStream(
		context.Background(),
		newIdleOpenAIAuth(server.URL),
		newIdleOpenAIReq(),
		cliproxyexecutor.Options{
			SourceFormat: sdktranslator.FromString("openai"),
			Stream:       true,
		},
	)
	if err != nil {
		t.Fatalf("ExecuteStream error: %v", err)
	}

	time.Sleep(50 * time.Millisecond)
	if clock.count() != 0 {
		t.Fatalf("expected no idle timer when idle-timeout-seconds=0, got %d", clock.count())
	}
	close(release)

	var got strings.Builder
	for chunk := range res.Chunks {
		if chunk.Err != nil {
			t.Fatalf("unexpected stream error: %v", chunk.Err)
		}
		got.Write(chunk.Payload)
	}
	if !strings.Contains(got.String(), "late") {
		t.Fatalf("expected late payload when timeout disabled, got %q", got.String())
	}
	server.Close()
	waitForGoroutinesToSettle(t, baseGoroutines)
}

func TestStreamIdleBodySynchronousClockDoesNotDeadlock(t *testing.T) {
	prev := streamIdleAfterFunc
	streamIdleAfterFunc = func(_ time.Duration, f func()) streamIdleTimer {
		f()
		return &fakeIdleTimer{}
	}
	defer func() { streamIdleAfterFunc = prev }()

	var canceled atomic.Bool
	var closed atomic.Bool
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-ctx.Done()
		canceled.Store(true)
	}()
	attempt := streamIdleAttempt{timeout: time.Second, cancel: cancel, owned: true}
	wrapped := attempt.Wrap(&trackingReadCloser{
		onClose: func() error {
			closed.Store(true)
			return nil
		},
	})
	buf := make([]byte, 8)
	_, err := wrapped.Read(buf)
	if !isUpstreamStreamIdleTimeout(err) {
		t.Fatalf("expected idle timeout error, got %v", err)
	}
	if !closed.Load() {
		t.Fatal("expected wrapped reader to be closed")
	}
	if errClose := wrapped.Close(); errClose != nil {
		t.Fatalf("second Close() returned error: %v", errClose)
	}
	deadline := time.Now().Add(time.Second)
	for !canceled.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !canceled.Load() {
		t.Fatal("expected derived stream context to be canceled")
	}
}

type trackingReadCloser struct {
	onClose func() error
}

func (r *trackingReadCloser) Read(_ []byte) (int, error) {
	return 0, io.EOF
}

func (r *trackingReadCloser) Close() error {
	if r.onClose != nil {
		return r.onClose()
	}
	return nil
}

func TestStreamIdleTimeoutCoversCompressedClaudeStream(t *testing.T) {
	clock := newFakeIdleClock(t)
	baseGoroutines, _ := liveGoroutinesExcludingUsageManager()

	upstreamCanceled := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Content-Encoding", "gzip")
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

	auth := &cliproxyauth.Auth{
		ID:       "idle-claude",
		Provider: "claude",
		Attributes: map[string]string{
			"api_key":                   "sk-ant-test",
			"base_url":                  server.URL,
			"skip_anthropic_processing": "true",
		},
	}
	exec := NewClaudeExecutor(newIdleTestCfg(20))
	type execOutcome struct {
		res *cliproxyexecutor.StreamResult
		err error
	}
	done := make(chan execOutcome, 1)
	go func() {
		res, err := exec.ExecuteStream(context.Background(), auth, cliproxyexecutor.Request{
			Model:   "claude-sonnet-4-20250514",
			Payload: []byte(`{"model":"claude-sonnet-4-20250514","stream":true,"max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`),
		}, cliproxyexecutor.Options{
			SourceFormat: sdktranslator.FromString("claude"),
			Stream:       true,
		})
		done <- execOutcome{res: res, err: err}
	}()

	// gzip.NewReader reads the gzip header synchronously before ExecuteStream returns,
	// so idle.Wrap underneath decodeResponseBody must cancel that stalled read too.
	timer := clock.nextTimer(t)
	if !timer.fire() {
		t.Fatal("expected gzip header idle timer to fire")
	}
	var gotErr error
	select {
	case out := <-done:
		if out.err != nil {
			gotErr = out.err
		} else {
			for chunk := range out.res.Chunks {
				if chunk.Err != nil {
					gotErr = chunk.Err
				}
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ExecuteStream remained blocked after gzip header idle timeout fired")
	}
	if !isUpstreamStreamIdleTimeout(gotErr) {
		t.Fatalf("expected ErrUpstreamStreamIdleTimeout for stalled gzip claude stream, got %v", gotErr)
	}
	select {
	case <-upstreamCanceled:
	case <-time.After(time.Second):
		t.Fatal("upstream gzip claude stream was not canceled")
	}
	server.Close()
	waitForGoroutinesToSettle(t, baseGoroutines)
}
