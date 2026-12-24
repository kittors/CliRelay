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
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	"github.com/tidwall/gjson"
)

func TestCodexResponsesHTTPFailoverHidesBareOverloadError(t *testing.T) {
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
				_, _ = io.WriteString(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"service_unavailable_error\",\"code\":\"server_is_overloaded\",\"headers\":{\"retry-after\":\"373\"},\"message\":\"Our servers are currently overloaded.\"}}\n\n")
				return
			}
			_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_failover_ok\",\"status\":\"completed\",\"output\":[]}}\n\n")
		}))
		t.Cleanup(s.Close)
		return s
	}

	upstreamA := makeUpstream("codex-failover-a")
	upstreamB := makeUpstream("codex-failover-b")

	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(executor.NewCodexExecutor(&config.Config{}))
	for _, entry := range []struct {
		id  string
		url string
	}{
		{id: "codex-failover-a", url: upstreamA.URL + "/backend-api/codex"},
		{id: "codex-failover-b", url: upstreamB.URL + "/backend-api/codex"},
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
		registry.GetGlobalRegistry().RegisterClient(auth.ID, "codex", []*registry.ModelInfo{{ID: "gpt-5.5", Object: "model", OwnedBy: "openai"}})
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(auth.ID) })
	}

	retries := 1
	sdkCfg := &config.SDKConfig{Streaming: config.StreamingConfig{BootstrapRetries: &retries}}
	handler := openai.NewOpenAIResponsesAPIHandler(handlers.NewBaseAPIHandlers(sdkCfg, manager))
	router := gin.New()
	router.POST("/v1/responses", handler.Responses)
	downstream := httptest.NewServer(router)
	t.Cleanup(downstream.Close)

	resp := codexResponsesHTTPPost(t, downstream)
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
		t.Fatalf("retryable bare error leaked to client: %q", body)
	}
	if !strings.Contains(body, "resp_failover_ok") || !strings.Contains(body, "response.completed") {
		t.Fatalf("expected second account completion, got %q", body)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(hits) != 2 {
		t.Fatalf("expected failover across 2 accounts, got hits=%v", hits)
	}
}

func TestCodexResponsesHTTPNonStreamPropagatesOverloadRetryAfter(t *testing.T) {
	cases := []struct {
		name      string
		wire      string
		wantRetry string
	}{
		{
			name:      "retry-after seconds",
			wire:      "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"service_unavailable_error\",\"code\":\"server_is_overloaded\",\"headers\":{\"retry-after\":\"373\"},\"message\":\"Our servers are currently overloaded.\"}}\n\n",
			wantRetry: "373",
		},
		{
			name:      "retry-after-ms rounds up to seconds",
			wire:      "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"service_unavailable_error\",\"code\":\"server_is_overloaded\",\"headers\":{\"retry-after-ms\":\"1500\"},\"message\":\"Our servers are currently overloaded.\"}}\n\n",
			wantRetry: "2",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := codexResponsesHTTPServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tc.wire)
			})
			client := &http.Client{Timeout: 3 * time.Second}
			resp, err := client.Post(s.URL+"/v1/responses", "application/json", strings.NewReader(`{"model":"gpt-5.5","input":"fixture","stream":false}`))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503; body=%q", resp.StatusCode, body)
			}
			if got := resp.Header.Get("Retry-After"); got != tc.wantRetry {
				t.Fatalf("Retry-After = %q, want %q; body=%q", got, tc.wantRetry, body)
			}
		})
	}
}

func TestCodexExecutorOpenAIClientSuppressesBareErrorEvent(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"service_unavailable_error\",\"code\":\"server_is_overloaded\",\"headers\":{\"retry-after\":\"373\"},\"message\":\"Our servers are currently overloaded.\"}}\n\n")
	}))
	t.Cleanup(upstream.Close)

	exec := executor.NewCodexExecutor(&config.Config{})
	auth := &coreauth.Auth{
		ID:         "codex-openai-client",
		Provider:   "codex",
		Status:     coreauth.StatusActive,
		Attributes: map[string]string{"base_url": upstream.URL + "/backend-api/codex"},
		Metadata:   map[string]any{"access_token": "fixture", "account_id": "fixture"},
	}
	payload := []byte(`{"model":"gpt-5.5","messages":[{"role":"user","content":"hi"}],"stream":true}`)
	stream, err := exec.ExecuteStream(context.Background(), auth, coreexecutor.Request{
		Model:   "gpt-5.5",
		Payload: payload,
	}, coreexecutor.Options{
		Stream:          true,
		SourceFormat:    sdktranslator.FormatOpenAI,
		OriginalRequest: payload,
	})
	if err != nil {
		t.Fatalf("ExecuteStream failed: %v", err)
	}

	var payloads []string
	var terminalErr error
	for chunk := range stream.Chunks {
		if len(chunk.Payload) > 0 {
			payloads = append(payloads, string(chunk.Payload))
		}
		if chunk.Err != nil {
			terminalErr = chunk.Err
		}
	}
	if len(payloads) != 0 {
		t.Fatalf("expected no bare error payload for OpenAI client, got %v", payloads)
	}
	se, ok := terminalErr.(interface {
		StatusCode() int
		RetryAfter() *time.Duration
	})
	if !ok {
		t.Fatalf("expected statusErr with RetryAfter, got %T (%v)", terminalErr, terminalErr)
	}
	if se.StatusCode() != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", se.StatusCode())
	}
	if ra := se.RetryAfter(); ra == nil || *ra != 373*time.Second {
		t.Fatalf("RetryAfter = %v, want 373s", ra)
	}
}

func TestCodexResponsesHTTPStreamPreservesBareErrorDetails(t *testing.T) {
	cases := []struct {
		name           string
		errEvent       string
		wantCode       string
		wantHeaderKey  string
		wantHeaderVal  string
		wantMisaligned string
	}{
		{
			name:          "retry-after seconds",
			errEvent:      `event: error` + "\n" + `data: {"type":"error","error":{"type":"service_unavailable_error","code":"server_is_overloaded","headers":{"retry-after":"373"},"message":"Our servers are currently overloaded."}}` + "\n\n",
			wantCode:      "server_is_overloaded",
			wantHeaderKey: "retry-after",
			wantHeaderVal: "373",
		},
		{
			name:          "retry-after-ms",
			errEvent:      `event: error` + "\n" + `data: {"type":"error","error":{"type":"service_unavailable_error","code":"server_is_overloaded","headers":{"retry-after-ms":"1500"},"message":"Our servers are currently overloaded."}}` + "\n\n",
			wantCode:      "server_is_overloaded",
			wantHeaderKey: "retry-after-ms",
			wantHeaderVal: "1500",
		},
		{
			name:           "misalignment 400",
			errEvent:       `event: error` + "\n" + `data: {"type":"error","error":{"type":"invalid_request_error","code":"misalignment_policy_violation","message":"Blocked by safety systems.","misalignment":{"detailed_explanation":"policy detail"}}}` + "\n\n",
			wantCode:       "misalignment_policy_violation",
			wantMisaligned: "policy detail",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := codexResponsesHTTPServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_stream_err\",\"model\":\"gpt-5.5\",\"created_at\":1700000001}}\n\n")
				_, _ = io.WriteString(w, "event: response.in_progress\ndata: {\"type\":\"response.in_progress\",\"response\":{\"id\":\"resp_stream_err\",\"model\":\"gpt-5.5\",\"created_at\":1700000001}}\n\n")
				_, _ = io.WriteString(w, tc.errEvent)
			})
			resp := codexResponsesHTTPPost(t, s)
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
			if len(events) != 4 {
				t.Fatalf("events count = %d, want 4; events=%+v; body=%q", len(events), events, body)
			}
			wantOrder := []string{"response.created", "response.in_progress", "response.failed", "error"}
			for i, want := range wantOrder {
				if events[i].name != want {
					t.Fatalf("event[%d].name = %q, want %q; body=%q", i, events[i].name, want, body)
				}
			}
			failedJSON := gjson.Parse(events[2].data)
			if got := failedJSON.Get("response.id").String(); got != "resp_stream_err" {
				t.Fatalf("response.failed id = %q, want resp_stream_err; data=%s", got, events[2].data)
			}
			if got := failedJSON.Get("response.error.code").String(); got != tc.wantCode {
				t.Fatalf("response.failed code = %q, want %q; data=%s", got, tc.wantCode, events[2].data)
			}
			errJSON := gjson.Parse(events[3].data)
			if tc.wantHeaderKey != "" {
				if got := failedJSON.Get("response.error.headers." + tc.wantHeaderKey).String(); got != tc.wantHeaderVal {
					t.Fatalf("response.failed headers.%s = %q, want %q; data=%s", tc.wantHeaderKey, got, tc.wantHeaderVal, events[2].data)
				}
				if got := errJSON.Get("error.headers." + tc.wantHeaderKey).String(); got != tc.wantHeaderVal {
					t.Fatalf("error headers.%s = %q, want %q; data=%s", tc.wantHeaderKey, got, tc.wantHeaderVal, events[3].data)
				}
			}
			if tc.wantMisaligned != "" {
				if got := errJSON.Get("error.misalignment.detailed_explanation").String(); got != tc.wantMisaligned {
					t.Fatalf("error misalignment.detailed_explanation = %q, want %q; data=%s", got, tc.wantMisaligned, events[3].data)
				}
			}
		})
	}
}
