package executor_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/runtime/executor"
	_ "github.com/router-for-me/CLIProxyAPI/v6/internal/translator"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers/claude"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers/openai"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	coreusage "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/usage"
	"github.com/tidwall/gjson"
)

type xaiUsageRecordPlugin struct {
	records chan coreusage.Record
}

func (p *xaiUsageRecordPlugin) HandleUsage(_ context.Context, record coreusage.Record) {
	select {
	case p.records <- record:
	default:
	}
}

func drainXAIUsageRecords(t *testing.T, p *xaiUsageRecordPlugin, authID string) []coreusage.Record {
	t.Helper()
	marker := "xai-incomplete-barrier-" + authID
	coreusage.PublishRecord(context.Background(), coreusage.Record{Provider: marker})
	var out []coreusage.Record
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for {
		select {
		case r := <-p.records:
			if r.Provider == marker {
				return out
			}
			if r.AuthID == authID {
				out = append(out, r)
			}
		case <-timer.C:
			t.Fatal("timed out waiting for usage record barrier")
			return out
		}
	}
}

func xaiIncompleteMaxOutputTokensSSE() string {
	return strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_inc_1","object":"response","created_at":1710000001,"status":"in_progress","model":"grok-4","output":[]}}`,
		``,
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_1","status":"in_progress","role":"assistant","content":[]}}`,
		``,
		`event: response.content_part.added`,
		`data: {"type":"response.content_part.added","item_id":"msg_1","output_index":0,"content_index":0,"part":{"type":"output_text","text":"","annotations":[]}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"cut short"}`,
		``,
		`event: response.output_item.done`,
		`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg_1","status":"incomplete","role":"assistant","content":[{"type":"output_text","text":"cut short","annotations":[]}]}}`,
		``,
		`event: response.incomplete`,
		`data: {"type":"response.incomplete","response":{"id":"resp_inc_1","object":"response","created_at":1710000001,"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"model":"grok-4","output":[],"usage":{"input_tokens":15,"output_tokens":32,"total_tokens":47}}}`,
		``,
	}, "\n")
}

func xaiCompletedFollowupSSE() string {
	return strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_ok_2","object":"response","created_at":1710000002,"status":"in_progress","model":"grok-4","output":[]}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":"followup ok"}`,
		``,
		`event: response.output_item.done`,
		`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"msg_2","status":"completed","role":"assistant","content":[{"type":"output_text","text":"followup ok","annotations":[]}]}}`,
		``,
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"id":"resp_ok_2","object":"response","created_at":1710000002,"status":"completed","model":"grok-4","output":[],"usage":{"input_tokens":5,"output_tokens":2,"total_tokens":7}}}`,
		``,
	}, "\n")
}

func TestXAIIncompleteResponseHandledAcrossClientsAndDoesNotCooldown(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name      string
		path      string
		body      string
		checkBody func(t *testing.T, body string)
	}{
		{
			name: "4.4 chat stream",
			path: "/v1/chat/completions",
			body: `{"model":"grok-4","stream":true,"max_tokens":16384,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"hi"}]}`,
			checkBody: func(t *testing.T, body string) {
				t.Helper()
				if !strings.Contains(body, `"finish_reason":"length"`) {
					t.Fatalf("chat stream missing finish_reason length: %s", body)
				}
				if !strings.Contains(body, `"completion_tokens":32`) {
					t.Fatalf("chat stream missing usage completion_tokens=32: %s", body)
				}
				if strings.Contains(body, `"error"`) {
					t.Fatalf("chat stream unexpectedly carried error: %s", body)
				}
			},
		},
		{
			name: "4.4 claude stream",
			path: "/v1/messages",
			body: `{"model":"grok-4","stream":true,"max_tokens":16384,"messages":[{"role":"user","content":"hi"}]}`,
			checkBody: func(t *testing.T, body string) {
				t.Helper()
				if !strings.Contains(body, `"stop_reason":"max_tokens"`) {
					t.Fatalf("claude stream missing stop_reason max_tokens: %s", body)
				}
				if !strings.Contains(body, `"type":"message_stop"`) {
					t.Fatalf("claude stream missing message_stop: %s", body)
				}
				if strings.Contains(body, "event: error") {
					t.Fatalf("claude stream unexpectedly errored: %s", body)
				}
			},
		},
		{
			name: "4.4 responses stream",
			path: "/v1/responses",
			body: `{"model":"grok-4","stream":true,"max_output_tokens":16384,"input":"hi"}`,
			checkBody: func(t *testing.T, body string) {
				t.Helper()
				if !strings.Contains(body, `"type":"response.incomplete"`) {
					t.Fatalf("responses stream missing response.incomplete: %s", body)
				}
				if !strings.Contains(body, `"reason":"max_output_tokens"`) {
					t.Fatalf("responses stream missing incomplete reason: %s", body)
				}
				if strings.Contains(body, "event: error") || strings.Contains(body, "event: response.failed") {
					t.Fatalf("responses stream unexpectedly errored: %s", body)
				}
			},
		},
		{
			name: "4.4 chat non-stream",
			path: "/v1/chat/completions",
			body: `{"model":"grok-4","stream":false,"max_tokens":16384,"messages":[{"role":"user","content":"hi"}]}`,
			checkBody: func(t *testing.T, body string) {
				t.Helper()
				parsed := gjson.Parse(body)
				if got := parsed.Get("choices.0.finish_reason").String(); got != "length" {
					t.Fatalf("chat non-stream finish_reason = %q, want length; body=%s", got, body)
				}
				if got := parsed.Get("choices.0.message.content").String(); got != "cut short" {
					t.Fatalf("chat non-stream content = %q, want cut short; body=%s", got, body)
				}
				if got := parsed.Get("usage.completion_tokens").Int(); got != 32 {
					t.Fatalf("chat non-stream usage.completion_tokens = %d, want 32; body=%s", got, body)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				if n == 1 {
					_, _ = io.WriteString(w, xaiIncompleteMaxOutputTokensSSE())
					return
				}
				_, _ = io.WriteString(w, xaiCompletedFollowupSSE())
			}))
			t.Cleanup(upstream.Close)

			usagePlugin := &xaiUsageRecordPlugin{records: make(chan coreusage.Record, 32)}
			coreusage.RegisterPlugin(usagePlugin)

			manager := coreauth.NewManager(nil, nil, nil)
			manager.RegisterExecutor(executor.NewXAIExecutor(&config.Config{}))
			authID := "xai-inc-" + strings.ReplaceAll(tc.name, " ", "-")
			auth := &coreauth.Auth{
				ID:       authID,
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

			base := handlers.NewBaseAPIHandlers(&config.SDKConfig{}, manager)
			chatH := openai.NewOpenAIAPIHandler(base)
			respH := openai.NewOpenAIResponsesAPIHandler(base)
			claudeH := claude.NewClaudeCodeAPIHandler(base)
			router := gin.New()
			router.POST("/v1/chat/completions", chatH.ChatCompletions)
			router.POST("/v1/responses", respH.Responses)
			router.POST("/v1/messages", claudeH.ClaudeMessages)
			downstream := httptest.NewServer(router)
			t.Cleanup(downstream.Close)

			client := &http.Client{Timeout: 5 * time.Second}
			resp1, err := client.Post(downstream.URL+tc.path, "application/json", strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			b1, err := io.ReadAll(resp1.Body)
			_ = resp1.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if resp1.StatusCode != http.StatusOK {
				t.Fatalf("first request status = %d, want 200; body=%s", resp1.StatusCode, string(b1))
			}
			tc.checkBody(t, string(b1))

			records := drainXAIUsageRecords(t, usagePlugin, authID)
			foundUsage := false
			for _, rec := range records {
				if !rec.Failed && rec.Detail.InputTokens == 15 && rec.Detail.OutputTokens == 32 && rec.Detail.TotalTokens == 47 {
					foundUsage = true
					break
				}
			}
			if !foundUsage {
				t.Fatalf("usage log missing expected non-failed usage record (15/32/47), got %+v", records)
			}

			if stored, ok := manager.GetByID(authID); !ok || stored.Unavailable || !stored.NextRetryAfter.IsZero() {
				t.Fatalf("account cooled down after response.incomplete: ok=%v unavailable=%v nextRetry=%v", ok, stored.Unavailable, stored.NextRetryAfter)
			}

			// Second request immediately succeeds with 200.
			resp2, err := client.Post(downstream.URL+tc.path, "application/json", strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			b2, err := io.ReadAll(resp2.Body)
			_ = resp2.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if resp2.StatusCode != http.StatusOK {
				t.Fatalf("second request status = %d, want 200; body=%s", resp2.StatusCode, string(b2))
			}
			if !strings.Contains(string(b2), "followup ok") {
				t.Fatalf("second request missing followup ok: %s", string(b2))
			}
		})
	}
}
