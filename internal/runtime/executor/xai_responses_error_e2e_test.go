package executor_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/runtime/executor"
	_ "github.com/router-for-me/CLIProxyAPI/v6/internal/translator"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers/openai"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	"github.com/tidwall/gjson"
)

func xaiResponsesHTTPPost(t *testing.T, s *httptest.Server) *http.Response {
	t.Helper()
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Post(s.URL+"/v1/responses", "application/json", strings.NewReader(`{"model":"grok-4","input":"fixture","stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestXAIResponsesHTTPFailoverHidesSplitBareError(t *testing.T) {
	gin.SetMode(gin.TestMode)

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
				_, _ = io.WriteString(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"service_unavailable_error\",\"code\":\"server_is_overloaded\",\"headers\":{\"retry-after\":\"373\"},\"message\":\"Grok servers are currently overloaded.\"}}\n\n")
				return
			}
			_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_xai_failover_ok\",\"status\":\"completed\",\"output\":[]}}\n\n")
		}))
		t.Cleanup(s.Close)
		return s
	}

	upstreamA := makeUpstream("xai-failover-a")
	upstreamB := makeUpstream("xai-failover-b")

	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(executor.NewXAIExecutor(&config.Config{}))
	for _, entry := range []struct {
		id  string
		url string
	}{
		{id: "xai-failover-a", url: upstreamA.URL},
		{id: "xai-failover-b", url: upstreamB.URL},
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
	handler := openai.NewOpenAIResponsesAPIHandler(handlers.NewBaseAPIHandlers(sdkCfg, manager))
	router := gin.New()
	router.POST("/v1/responses", handler.Responses)
	downstream := httptest.NewServer(router)
	t.Cleanup(downstream.Close)

	resp := xaiResponsesHTTPPost(t, downstream)
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	body := string(b)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%q", resp.StatusCode, body)
	}
	if strings.Contains(body, "event: error") || strings.Contains(body, "event: response.failed") {
		t.Fatalf("retryable xAI bare error leaked to client: %q", body)
	}
	if !strings.Contains(body, "resp_xai_failover_ok") || !strings.Contains(body, "response.completed") {
		t.Fatalf("expected second xAI account completion, got %q", body)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(hits) != 2 {
		t.Fatalf("expected failover across 2 xAI accounts, got hits=%v", hits)
	}
}

func TestXAIResponsesHTTPSingleAccountEmitsFailedThenError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"service_unavailable_error\",\"code\":\"server_is_overloaded\",\"headers\":{\"retry-after\":\"373\"},\"message\":\"Grok overloaded.\"}}\n\n")
	}))
	t.Cleanup(upstream.Close)

	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(executor.NewXAIExecutor(&config.Config{}))
	auth := &coreauth.Auth{
		ID:       "xai-single-err",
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

	handler := openai.NewOpenAIResponsesAPIHandler(handlers.NewBaseAPIHandlers(&config.SDKConfig{}, manager))
	router := gin.New()
	router.POST("/v1/responses", handler.Responses)
	downstream := httptest.NewServer(router)
	t.Cleanup(downstream.Close)

	resp := xaiResponsesHTTPPost(t, downstream)
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	body := string(b)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 SSE; body=%q", resp.StatusCode, body)
	}
	events := codexResponsesHTTPParseEvents(body)
	if len(events) != 2 {
		t.Fatalf("events count = %d, want 2; events=%+v; body=%q", len(events), events, body)
	}
	if events[0].name != "response.failed" || events[1].name != "error" {
		t.Fatalf("events order = [%s, %s], want [response.failed, error]; body=%q", events[0].name, events[1].name, body)
	}
	failed := gjson.Parse(events[0].data)
	if got := failed.Get("response.error.code").String(); got != "server_is_overloaded" {
		t.Fatalf("response.failed code = %q, want server_is_overloaded; data=%s", got, events[0].data)
	}
	if got := failed.Get("response.error.message").String(); got != "Grok overloaded." {
		t.Fatalf("response.failed message = %q, want Grok overloaded.; data=%s", got, events[0].data)
	}
	if got := failed.Get("response.error.headers.retry-after").String(); got != "373" {
		t.Fatalf("response.failed headers.retry-after = %q, want 373; data=%s", got, events[0].data)
	}
	if got := gjson.Get(events[1].data, "error.headers.retry-after").String(); got != "373" {
		t.Fatalf("error headers.retry-after = %q, want 373; data=%s", got, events[1].data)
	}
}

func TestXAIResponsesHTTPNormalizesResponseDone(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: response.done\ndata: {\"type\":\"response.done\",\"response\":{\"id\":\"resp_xai_done\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":3,\"output_tokens\":2,\"total_tokens\":5}}}\n\n")
	}))
	t.Cleanup(upstream.Close)

	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(executor.NewXAIExecutor(&config.Config{}))
	auth := &coreauth.Auth{
		ID:       "xai-done-ok",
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

	handler := openai.NewOpenAIResponsesAPIHandler(handlers.NewBaseAPIHandlers(&config.SDKConfig{}, manager))
	router := gin.New()
	router.POST("/v1/responses", handler.Responses)
	downstream := httptest.NewServer(router)
	t.Cleanup(downstream.Close)

	resp := xaiResponsesHTTPPost(t, downstream)
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	body := string(b)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%q", resp.StatusCode, body)
	}
	if strings.Contains(body, "event: error") || strings.Contains(body, "event: response.failed") {
		t.Fatalf("unexpected error after response.done: %q", body)
	}
	if !strings.Contains(body, "event: response.completed") || !strings.Contains(body, `"type":"response.completed"`) {
		t.Fatalf("expected normalized response.completed event, got %q", body)
	}
}

func TestXAIResponsesHTTPStreamSanitizesReasoningInput(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const grokBlob = "Ytt1ZaAt1jB3eqJ3fR93iSdgCUka8/gEBOqXBnyAH8pNrppkcpUNdkyHB4OVTrUSjUqo1w7V7Ygwf2Ef"
	var captured []byte
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		captured, err = io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read upstream request: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_xai_sanitized\",\"status\":\"completed\",\"output\":[]}}\n\n")
	}))
	t.Cleanup(upstream.Close)

	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(executor.NewXAIExecutor(&config.Config{}))
	auth := &coreauth.Auth{
		ID:       "xai-sanitize-req",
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

	handler := openai.NewOpenAIResponsesAPIHandler(handlers.NewBaseAPIHandlers(&config.SDKConfig{}, manager))
	router := gin.New()
	router.POST("/v1/responses", handler.Responses)
	downstream := httptest.NewServer(router)
	t.Cleanup(downstream.Close)

	reqBody := `{"model":"grok-4","stream":true,"input":[` +
		`{"type":"reasoning","id":"rs_grok","summary":[{"type":"summary_text","text":"grok"}],"content":null,"encrypted_content":"` + grokBlob + `"},` +
		`{"type":"reasoning","id":"rs_foreign","summary":[{"type":"summary_text","text":"foreign"}],"encrypted_content":"gAAAAABm3n9Xk1J8fS0mQ0Z2r6c9tY3w8p1v5u7x2y4z6A0b1C2d3E4f5G6h7I8j9K"},` +
		`{"type":"reasoning","id":"rs_null","summary":[{"type":"summary_text","text":"null"}],"encrypted_content":null}` +
		`]}`
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Post(downstream.URL+"/v1/responses", "application/json", strings.NewReader(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	item0 := gjson.GetBytes(captured, "input.0")
	if item0.Get("summary.0.text").String() != "grok" || item0.Get("content").Exists() || item0.Get("encrypted_content").String() != grokBlob {
		t.Fatalf("grok reasoning item mismatch: %s", item0.Raw)
	}
	item1 := gjson.GetBytes(captured, "input.1")
	if item1.Get("summary.0.text").String() != "foreign" || item1.Get("encrypted_content").Exists() {
		t.Fatalf("foreign reasoning item mismatch: %s", item1.Raw)
	}
	item2 := gjson.GetBytes(captured, "input.2")
	if item2.Get("summary.0.text").String() != "null" || item2.Get("encrypted_content").Exists() {
		t.Fatalf("null encrypted_content survived: %s", item2.Raw)
	}
}
