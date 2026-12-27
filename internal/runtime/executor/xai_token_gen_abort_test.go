package executor_test

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/usagelogs"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/runtime/executor"
	_ "github.com/router-for-me/CLIProxyAPI/v6/internal/translator"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers/openai"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/routetrace"
)

type recordingResultHook struct {
	mu      sync.Mutex
	results []coreauth.Result
}

func (h *recordingResultHook) OnAuthRegistered(context.Context, *coreauth.Auth) {}
func (h *recordingResultHook) OnAuthUpdated(context.Context, *coreauth.Auth)    {}
func (h *recordingResultHook) OnResult(_ context.Context, result coreauth.Result) {
	h.mu.Lock()
	h.results = append(h.results, result)
	h.mu.Unlock()
}

func (h *recordingResultHook) snapshot() []coreauth.Result {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]coreauth.Result, len(h.results))
	copy(out, h.results)
	return out
}

func xaiChatPost(t *testing.T, baseURL string, stream bool) *http.Response {
	t.Helper()
	streamStr := "false"
	if stream {
		streamStr = "true"
	}
	body := `{"model":"grok-4","stream":` + streamStr + `,"messages":[{"role":"user","content":"hi"}]}`
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post(baseURL+"/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestXAITokenGenerationAbortDoesNotCooldownAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("2.1 stream partial text then abort error does not cooldown single account", func(t *testing.T) {
		var calls atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			if n == 1 {
				_, _ = io.WriteString(w, strings.Join([]string{
					`event: response.created`,
					`data: {"type":"response.created","response":{"id":"resp_abort_1","model":"grok-4","created_at":1710000001}}`,
					``,
					`event: response.output_text.delta`,
					`data: {"type":"response.output_text.delta","delta":"partial text"}`,
					``,
					`event: response.failed`,
					`data: {"type":"response.failed","response":{"id":"resp_abort_1","status":"failed","error":{"code":"server_error","message":"Internal Error During Token Generation"}}}`,
					``,
				}, "\n"))
				return
			}
			_, _ = io.WriteString(w, strings.Join([]string{
				`event: response.created`,
				`data: {"type":"response.created","response":{"id":"resp_ok_2","model":"grok-4","created_at":1710000002}}`,
				``,
				`event: response.output_text.delta`,
				`data: {"type":"response.output_text.delta","delta":"second reply ok"}`,
				``,
				`event: response.completed`,
				`data: {"type":"response.completed","response":{"id":"resp_ok_2","model":"grok-4","status":"completed","usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8}}}`,
				``,
			}, "\n"))
		}))
		t.Cleanup(upstream.Close)

		hook := &recordingResultHook{}
		manager := coreauth.NewManager(nil, nil, hook)
		manager.RegisterExecutor(executor.NewXAIExecutor(&config.Config{}))
		auth := &coreauth.Auth{
			ID:       "xai-single-abort-stream",
			Provider: "xai",
			Status:   coreauth.StatusActive,
			Attributes: map[string]string{
				"api_key":   "fixture-xai",
				"base_url":  upstream.URL,
				"using_api": "true",
			},
		}
		if _, err := manager.Register(context.Background(), auth); err != nil {
			t.Fatal(err)
		}
		registry.GetGlobalRegistry().RegisterClient(auth.ID, "xai", []*registry.ModelInfo{{ID: "grok-4", Object: "model", OwnedBy: "xai"}})
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(auth.ID) })

		handler := openai.NewOpenAIAPIHandler(handlers.NewBaseAPIHandlers(&config.SDKConfig{}, manager))
		router := gin.New()
		router.POST("/v1/chat/completions", handler.ChatCompletions)
		downstream := httptest.NewServer(router)
		t.Cleanup(downstream.Close)

		// First request receives partial text + error.
		resp1 := xaiChatPost(t, downstream.URL, true)
		b1, err := io.ReadAll(resp1.Body)
		_ = resp1.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		body1 := string(b1)
		if !strings.Contains(body1, "partial text") {
			t.Fatalf("first stream missing partial text: %q", body1)
		}
		if !strings.Contains(strings.ToLower(body1), "internal error during token generation") {
			t.Fatalf("first stream missing error payload: %q", body1)
		}

		// Failure must still be recorded via hook, and account must not enter cooldown.
		results := hook.snapshot()
		if len(results) == 0 || results[0].Success {
			t.Fatalf("expected recorded failure result, got %+v", results)
		}
		if stored, ok := manager.GetByID(auth.ID); !ok || stored.Unavailable || !stored.NextRetryAfter.IsZero() {
			t.Fatalf("account unexpectedly cooled down: ok=%v unavailable=%v nextRetry=%v", ok, stored.Unavailable, stored.NextRetryAfter)
		}

		// Second request immediately succeeds with 200 (not 503).
		resp2 := xaiChatPost(t, downstream.URL, true)
		b2, err := io.ReadAll(resp2.Body)
		_ = resp2.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if resp2.StatusCode != http.StatusOK {
			t.Fatalf("second request status = %d, want 200; body=%q", resp2.StatusCode, string(b2))
		}
		if !strings.Contains(string(b2), "second reply ok") {
			t.Fatalf("second request missing expected text: %q", string(b2))
		}
	})

	t.Run("2.2 non-stream abort error does not cooldown single account", func(t *testing.T) {
		var calls atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			if n == 1 {
				_, _ = io.WriteString(w, strings.Join([]string{
					`event: response.created`,
					`data: {"type":"response.created","response":{"id":"resp_ns_1","model":"grok-4","created_at":1710000001}}`,
					``,
					`event: response.output_text.delta`,
					`data: {"type":"response.output_text.delta","delta":"looping..."}`,
					``,
					`event: error`,
					`data: {"type":"error","error":{"type":"server_error","code":"server_error","message":"Internal error during token generation"}}`,
					``,
				}, "\n"))
				return
			}
			_, _ = io.WriteString(w, strings.Join([]string{
				`event: response.created`,
				`data: {"type":"response.created","response":{"id":"resp_ns_2","model":"grok-4","created_at":1710000002}}`,
				``,
				`event: response.completed`,
				`data: {"type":"response.completed","response":{"id":"resp_ns_2","model":"grok-4","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"non-stream ok"}]}],"usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8}}}`,
				``,
			}, "\n"))
		}))
		t.Cleanup(upstream.Close)

		hook := &recordingResultHook{}
		manager := coreauth.NewManager(nil, nil, hook)
		manager.RegisterExecutor(executor.NewXAIExecutor(&config.Config{}))
		auth := &coreauth.Auth{
			ID:       "xai-single-abort-nonstream",
			Provider: "xai",
			Status:   coreauth.StatusActive,
			Attributes: map[string]string{
				"api_key":   "fixture-xai",
				"base_url":  upstream.URL,
				"using_api": "true",
			},
		}
		if _, err := manager.Register(context.Background(), auth); err != nil {
			t.Fatal(err)
		}
		registry.GetGlobalRegistry().RegisterClient(auth.ID, "xai", []*registry.ModelInfo{{ID: "grok-4", Object: "model", OwnedBy: "xai"}})
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(auth.ID) })

		handler := openai.NewOpenAIAPIHandler(handlers.NewBaseAPIHandlers(&config.SDKConfig{}, manager))
		router := gin.New()
		router.POST("/v1/chat/completions", handler.ChatCompletions)
		downstream := httptest.NewServer(router)
		t.Cleanup(downstream.Close)

		resp1 := xaiChatPost(t, downstream.URL, false)
		b1, _ := io.ReadAll(resp1.Body)
		_ = resp1.Body.Close()
		if resp1.StatusCode < http.StatusInternalServerError {
			t.Fatalf("first non-stream status = %d, want 5xx; body=%q", resp1.StatusCode, string(b1))
		}
		if !strings.Contains(strings.ToLower(string(b1)), "internal error during token generation") {
			t.Fatalf("first non-stream body = %q, want token generation error", string(b1))
		}
		if results := hook.snapshot(); len(results) == 0 || results[0].Success {
			t.Fatalf("expected recorded failure result for non-stream, got %+v", results)
		}

		resp2 := xaiChatPost(t, downstream.URL, false)
		b2, _ := io.ReadAll(resp2.Body)
		_ = resp2.Body.Close()
		if resp2.StatusCode != http.StatusOK {
			t.Fatalf("second non-stream status = %d, want 200; body=%q", resp2.StatusCode, string(b2))
		}
		if !strings.Contains(string(b2), "non-stream ok") {
			t.Fatalf("second non-stream body = %q, want non-stream ok", string(b2))
		}
	})

	t.Run("2.3 server_is_overloaded still cools down account", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"service_unavailable_error\",\"code\":\"server_is_overloaded\",\"headers\":{\"retry-after\":\"373\"},\"message\":\"Grok overloaded.\"}}\n\n")
		}))
		t.Cleanup(upstream.Close)

		manager := coreauth.NewManager(nil, nil, nil)
		manager.RegisterExecutor(executor.NewXAIExecutor(&config.Config{}))
		auth := &coreauth.Auth{
			ID:       "xai-single-overloaded",
			Provider: "xai",
			Status:   coreauth.StatusActive,
			Attributes: map[string]string{
				"api_key":   "fixture-xai",
				"base_url":  upstream.URL,
				"using_api": "true",
			},
		}
		if _, err := manager.Register(context.Background(), auth); err != nil {
			t.Fatal(err)
		}
		registry.GetGlobalRegistry().RegisterClient(auth.ID, "xai", []*registry.ModelInfo{{ID: "grok-4", Object: "model", OwnedBy: "xai"}})
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(auth.ID) })

		handler := openai.NewOpenAIAPIHandler(handlers.NewBaseAPIHandlers(&config.SDKConfig{}, manager))
		router := gin.New()
		router.POST("/v1/chat/completions", handler.ChatCompletions)
		downstream := httptest.NewServer(router)
		t.Cleanup(downstream.Close)

		resp1 := xaiChatPost(t, downstream.URL, true)
		_, _ = io.ReadAll(resp1.Body)
		_ = resp1.Body.Close()

		resp2 := xaiChatPost(t, downstream.URL, true)
		b2, _ := io.ReadAll(resp2.Body)
		_ = resp2.Body.Close()
		if resp2.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("second request after server_is_overloaded status = %d, want 503; body=%q", resp2.StatusCode, string(b2))
		}
	})

	t.Run("2.4 mid-stream error after text does not failover or splice two replies", func(t *testing.T) {
		var mu sync.Mutex
		hits := map[string]int{}
		makeUpstream := func(id string) *httptest.Server {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				hits[id]++
				mu.Unlock()
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, strings.Join([]string{
					`event: response.created`,
					`data: {"type":"response.created","response":{"id":"resp_mid_` + id + `","model":"grok-4","created_at":1710000001}}`,
					``,
					`event: response.output_text.delta`,
					`data: {"type":"response.output_text.delta","delta":"from-` + id + `"}`,
					``,
					`event: response.failed`,
					`data: {"type":"response.failed","response":{"id":"resp_mid_` + id + `","status":"failed","error":{"code":"server_error","message":"Internal error during token generation"}}}`,
					``,
				}, "\n"))
			}))
			t.Cleanup(s.Close)
			return s
		}

		upA := makeUpstream("acct-a")
		upB := makeUpstream("acct-b")

		manager := coreauth.NewManager(nil, nil, nil)
		manager.RegisterExecutor(executor.NewXAIExecutor(&config.Config{}))
		for _, entry := range []struct {
			id  string
			url string
		}{
			{id: "xai-mid-a", url: upA.URL},
			{id: "xai-mid-b", url: upB.URL},
		} {
			auth := &coreauth.Auth{
				ID:       entry.id,
				Provider: "xai",
				Status:   coreauth.StatusActive,
				Attributes: map[string]string{
					"api_key":   "fixture-" + entry.id,
					"base_url":  entry.url,
					"using_api": "true",
				},
			}
			if _, err := manager.Register(context.Background(), auth); err != nil {
				t.Fatal(err)
			}
			registry.GetGlobalRegistry().RegisterClient(auth.ID, "xai", []*registry.ModelInfo{{ID: "grok-4", Object: "model", OwnedBy: "xai"}})
			t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(auth.ID) })
		}

		retries := 1
		sdkCfg := &config.SDKConfig{Streaming: config.StreamingConfig{BootstrapRetries: &retries}}
		handler := openai.NewOpenAIAPIHandler(handlers.NewBaseAPIHandlers(sdkCfg, manager))
		router := gin.New()
		router.POST("/v1/chat/completions", handler.ChatCompletions)
		downstream := httptest.NewServer(router)
		t.Cleanup(downstream.Close)

		resp := xaiChatPost(t, downstream.URL, true)
		b, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		body := string(b)
		mu.Lock()
		hitsCopy := maps.Clone(hits)
		mu.Unlock()
		if len(hitsCopy) != 1 {
			t.Fatalf("expected no failover after partial output, hits=%v body=%q", hitsCopy, body)
		}
		if strings.Contains(body, "from-acct-a") && strings.Contains(body, "from-acct-b") {
			t.Fatalf("spliced replies from two accounts: %q", body)
		}
		if !strings.Contains(strings.ToLower(body), "internal error during token generation") {
			t.Fatalf("missing mid-stream error in body: %q", body)
		}
	})

	t.Run("other 5xx error on xai still cools down account", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"upstream exploded\"}}}\n\n")
		}))
		t.Cleanup(upstream.Close)

		manager := coreauth.NewManager(nil, nil, nil)
		manager.RegisterExecutor(executor.NewXAIExecutor(&config.Config{}))
		auth := &coreauth.Auth{
			ID:       "xai-single-5xx",
			Provider: "xai",
			Status:   coreauth.StatusActive,
			Attributes: map[string]string{
				"api_key":   "fixture-xai",
				"base_url":  upstream.URL,
				"using_api": "true",
			},
		}
		if _, err := manager.Register(context.Background(), auth); err != nil {
			t.Fatal(err)
		}
		registry.GetGlobalRegistry().RegisterClient(auth.ID, "xai", []*registry.ModelInfo{{ID: "grok-4", Object: "model", OwnedBy: "xai"}})
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(auth.ID) })

		handler := openai.NewOpenAIAPIHandler(handlers.NewBaseAPIHandlers(&config.SDKConfig{}, manager))
		router := gin.New()
		router.POST("/v1/chat/completions", handler.ChatCompletions)
		downstream := httptest.NewServer(router)
		t.Cleanup(downstream.Close)

		resp1 := xaiChatPost(t, downstream.URL, false)
		_, _ = io.ReadAll(resp1.Body)
		_ = resp1.Body.Close()

		resp2 := xaiChatPost(t, downstream.URL, false)
		b2, _ := io.ReadAll(resp2.Body)
		_ = resp2.Body.Close()
		if resp2.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("second request after generic 5xx status = %d, want 503; body=%q", resp2.StatusCode, string(b2))
		}
	})
}

func TestBootstrapFailoverDistinguishesExplicitRequestFaultFromOtherRefusals(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("codex cyber_policy without type before first byte still fails over to second account", func(t *testing.T) {
		const modelID = "gpt-5.5-cyber-bootstrap"
		var mu sync.Mutex
		firstAuth := ""
		hits := map[string]int{}
		makeUpstream := func(authID string) *httptest.Server {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				if firstAuth == "" {
					firstAuth = authID
				}
				isFirst := authID == firstAuth
				hits[authID]++
				mu.Unlock()

				w.Header().Set("Content-Type", "text/event-stream")
				if isFirst {
					// No "type" field: codexResponsesFailedHTTPStatus maps this to 502 (not 400).
					_, _ = io.WriteString(w, "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_cyber_1\",\"status\":\"failed\",\"error\":{\"code\":\"cyber_policy\",\"message\":\"This content was flagged for possible cybersecurity risk.\"}}}\n\n")
					return
				}
				_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_cyber_failover_ok\",\"status\":\"completed\",\"output\":[]}}\n\n")
			}))
			t.Cleanup(s.Close)
			return s
		}

		upA := makeUpstream("codex-cyber-a")
		upB := makeUpstream("codex-cyber-b")

		manager := coreauth.NewManager(nil, nil, nil)
		manager.RegisterExecutor(executor.NewCodexExecutor(&config.Config{}))
		for _, entry := range []struct {
			id  string
			url string
		}{
			{id: "codex-cyber-a", url: upA.URL + "/backend-api/codex"},
			{id: "codex-cyber-b", url: upB.URL + "/backend-api/codex"},
		} {
			auth := &coreauth.Auth{
				ID:         entry.id,
				Provider:   "codex",
				Status:     coreauth.StatusActive,
				Attributes: map[string]string{"base_url": entry.url},
				Metadata:   map[string]any{"access_token": "fixture-" + entry.id, "account_id": entry.id},
			}
			if _, err := manager.Register(context.Background(), auth); err != nil {
				t.Fatal(err)
			}
			registry.GetGlobalRegistry().RegisterClient(auth.ID, "codex", []*registry.ModelInfo{{ID: modelID, Object: "model", OwnedBy: "openai"}})
			t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(auth.ID) })
		}

		retries := 1
		sdkCfg := &config.SDKConfig{Streaming: config.StreamingConfig{BootstrapRetries: &retries}}
		handler := openai.NewOpenAIResponsesAPIHandler(handlers.NewBaseAPIHandlers(sdkCfg, manager))
		router := gin.New()
		router.POST("/v1/responses", handler.Responses)
		downstream := httptest.NewServer(router)
		t.Cleanup(downstream.Close)

		client := &http.Client{Timeout: 5 * time.Second}
		reqBody := `{"model":"` + modelID + `","stream":true,"input":"hello"}`
		resp, err := client.Post(downstream.URL+"/v1/responses", "application/json", strings.NewReader(reqBody))
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		body := string(b)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200 after failover; body=%q", resp.StatusCode, body)
		}
		if !strings.Contains(body, "resp_cyber_failover_ok") {
			t.Fatalf("expected second account completion, got %q", body)
		}
		mu.Lock()
		hitsCopy := maps.Clone(hits)
		mu.Unlock()
		if len(hitsCopy) != 2 {
			t.Fatalf("expected failover across 2 codex accounts, got hits=%v", hitsCopy)
		}
	})

	t.Run("grok token generation abort before first byte stays on single account", func(t *testing.T) {
		const modelID = "grok-4-pre-first-byte-abort"
		var mu sync.Mutex
		hits := map[string]int{}
		makeUpstream := func(authID string) *httptest.Server {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				hits[authID]++
				mu.Unlock()

				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_abort_0\",\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"Internal error during token generation\"}}}\n\n")
			}))
			t.Cleanup(s.Close)
			return s
		}

		upA := makeUpstream("xai-pre-a")
		upB := makeUpstream("xai-pre-b")

		manager := coreauth.NewManager(nil, nil, nil)
		manager.RegisterExecutor(executor.NewXAIExecutor(&config.Config{}))
		for _, entry := range []struct {
			id  string
			url string
		}{
			{id: "xai-pre-a", url: upA.URL},
			{id: "xai-pre-b", url: upB.URL},
		} {
			auth := &coreauth.Auth{
				ID:       entry.id,
				Provider: "xai",
				Status:   coreauth.StatusActive,
				Attributes: map[string]string{
					"api_key":   "fixture-" + entry.id,
					"base_url":  entry.url,
					"using_api": "true",
				},
			}
			if _, err := manager.Register(context.Background(), auth); err != nil {
				t.Fatal(err)
			}
			registry.GetGlobalRegistry().RegisterClient(auth.ID, "xai", []*registry.ModelInfo{{ID: modelID, Object: "model", OwnedBy: "xai"}})
			t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(auth.ID) })
		}

		retries := 1
		sdkCfg := &config.SDKConfig{Streaming: config.StreamingConfig{BootstrapRetries: &retries}}
		handler := openai.NewOpenAIAPIHandler(handlers.NewBaseAPIHandlers(sdkCfg, manager))
		router := gin.New()
		router.POST("/v1/chat/completions", handler.ChatCompletions)
		downstream := httptest.NewServer(router)
		t.Cleanup(downstream.Close)

		client := &http.Client{Timeout: 5 * time.Second}
		reqBody := `{"model":"` + modelID + `","stream":true,"messages":[{"role":"user","content":"hi"}]}`
		resp, err := client.Post(downstream.URL+"/v1/chat/completions", "application/json", strings.NewReader(reqBody))
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		body := string(b)

		mu.Lock()
		hitsCopy := maps.Clone(hits)
		totalHits := 0
		for _, n := range hitsCopy {
			totalHits += n
		}
		mu.Unlock()
		if len(hitsCopy) != 1 || totalHits != 1 {
			t.Fatalf("expected request to hit only 1 account once, got hits=%v body=%q", hitsCopy, body)
		}
		if !strings.Contains(strings.ToLower(body), "internal error during token generation") {
			t.Fatalf("expected token generation abort error in response, status=%d body=%q", resp.StatusCode, body)
		}
	})
}

func TestXAITokenGenerationAbortRouteTraceReason(t *testing.T) {
	gin.SetMode(gin.TestMode)

	runCase := func(t *testing.T, authID string, modelID string, serve func(http.ResponseWriter, *http.Request)) (routetrace.Step, usagelogs.PublicRouteAttempt, *coreauth.Auth) {
		t.Helper()
		upstream := httptest.NewServer(http.HandlerFunc(serve))
		t.Cleanup(upstream.Close)

		manager := coreauth.NewManager(nil, nil, nil)
		manager.RegisterExecutor(executor.NewXAIExecutor(&config.Config{}))
		auth := &coreauth.Auth{
			ID:       authID,
			Provider: "xai",
			Status:   coreauth.StatusActive,
			Attributes: map[string]string{
				"api_key":   "fixture-" + authID,
				"base_url":  upstream.URL,
				"using_api": "true",
			},
		}
		if _, err := manager.Register(context.Background(), auth); err != nil {
			t.Fatal(err)
		}
		registry.GetGlobalRegistry().RegisterClient(auth.ID, "xai", []*registry.ModelInfo{{ID: modelID, Object: "model", OwnedBy: "xai"}})
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(auth.ID) })

		rec := routetrace.New()
		handler := openai.NewOpenAIAPIHandler(handlers.NewBaseAPIHandlers(&config.SDKConfig{}, manager))
		router := gin.New()
		router.Use(func(c *gin.Context) {
			c.Request = c.Request.WithContext(routetrace.WithRecorder(c.Request.Context(), rec))
			c.Next()
		})
		router.POST("/v1/chat/completions", handler.ChatCompletions)
		downstream := httptest.NewServer(router)
		t.Cleanup(downstream.Close)

		client := &http.Client{Timeout: 5 * time.Second}
		reqBody := `{"model":"` + modelID + `","stream":true,"messages":[{"role":"user","content":"hi"}]}`
		resp, err := client.Post(downstream.URL+"/v1/chat/completions", "application/json", strings.NewReader(reqBody))
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}

		snap := rec.Snapshot()
		var attempt routetrace.Step
		found := false
		for _, step := range snap.Steps {
			if step.Kind == routetrace.KindAttempt && step.Outcome == routetrace.OutcomeFailed {
				attempt = step
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected failed attempt in route trace, got %+v", snap.Steps)
		}
		detail, err := json.Marshal(map[string]any{"diagnostic": map[string]any{"route_trace": snap}})
		if err != nil {
			t.Fatal(err)
		}
		summary := usagelogs.BuildPublicRouteSummary(1, string(detail))
		if len(summary.Attempts) != 1 {
			t.Fatalf("expected 1 public route attempt, got %+v", summary.Attempts)
		}
		stored, ok := manager.GetByID(auth.ID)
		if !ok {
			t.Fatalf("missing auth %s", auth.ID)
		}
		return attempt, summary.Attempts[0], stored
	}

	t.Run("1.1 grok token generation abort records upstream_error and does not cooldown", func(t *testing.T) {
		attempt, publicAttempt, stored := runCase(t, "xai-trace-abort", "grok-4-trace-abort", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_trace_abort\",\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"Internal error during token generation\"}}}\n\n")
		})
		if attempt.Cause != coreauth.CooldownReasonUpstreamError {
			t.Fatalf("attempt.Cause = %q, want %q (status=%d)", attempt.Cause, coreauth.CooldownReasonUpstreamError, attempt.Status)
		}
		if publicAttempt.Reason != "upstream_error" {
			t.Fatalf("publicAttempt.Reason = %q, want %q (status=%d)", publicAttempt.Reason, "upstream_error", publicAttempt.Status)
		}
		if stored.Unavailable || !stored.NextRetryAfter.IsZero() {
			t.Fatalf("account unexpectedly cooled down: unavailable=%v nextRetry=%v", stored.Unavailable, stored.NextRetryAfter)
		}
	})

	t.Run("1.2 genuine 400 client request error still records invalid_request", func(t *testing.T) {
		attempt, publicAttempt, _ := runCase(t, "xai-trace-bad-request", "grok-4-trace-400", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","code":"invalid_request_error","message":"messages: invalid field"}}`)
		})
		if attempt.Cause != routetrace.CauseRequestInvalid {
			t.Fatalf("attempt.Cause = %q, want %q (status=%d)", attempt.Cause, routetrace.CauseRequestInvalid, attempt.Status)
		}
		if publicAttempt.Reason != "invalid_request" {
			t.Fatalf("publicAttempt.Reason = %q, want %q (status=%d)", publicAttempt.Reason, "invalid_request", publicAttempt.Status)
		}
	})
}
