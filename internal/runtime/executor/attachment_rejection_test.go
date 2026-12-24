package executor_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/runtime/executor"
	_ "github.com/router-for-me/CLIProxyAPI/v6/internal/translator"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
)

// TestUnsupportedAttachmentReturns400WithoutTouchingUpstreamOrAccount verifies
// that unsupported cross-format attachments fail fast with HTTP 400 pointing at
// the offending part and message, make zero upstream calls, and leave every
// account in the pool untouched.
func TestUnsupportedAttachmentReturns400WithoutTouchingUpstreamOrAccount(t *testing.T) {
	zstdOff := false
	tests := []struct {
		name     string
		provider string
		executor coreauth.ProviderExecutor
		model    string
		format   string
		badBody  string
		goodBody string
		wantSubs []string
		answer   string
	}{
		{
			name:     "openai_input_audio_to_claude",
			provider: "claude",
			executor: executor.NewClaudeExecutor(&config.Config{}),
			model:    "claude-opus-5-6",
			format:   "openai",
			badBody:  `{"model":"claude-opus-5-6","messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"UklGRgAA","format":"wav"}}]},{"role":"assistant","content":"ok"},{"role":"user","content":"retry"}]}`,
			goodBody: `{"model":"claude-opus-5-6","messages":[{"role":"user","content":"hi"}]}`,
			wantSubs: []string{"input_audio", "message 1"},
			answer:   `{"id":"m","type":"message","role":"assistant","model":"claude-opus-5-6","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`,
		},
		{
			name:     "openai_file_id_to_gemini",
			provider: "gemini",
			executor: executor.NewGeminiExecutor(&config.Config{}),
			model:    "gemini-2.5-pro",
			format:   "openai",
			badBody:  `{"model":"gemini-2.5-pro","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"ok"},{"role":"user","content":[{"type":"file","file":{"file_id":"file_only_123"}}]}]}`,
			goodBody: `{"model":"gemini-2.5-pro","messages":[{"role":"user","content":"hi"}]}`,
			wantSubs: []string{"file", "file_id", "message 3"},
			answer:   `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1,"totalTokenCount":2}}`,
		},
		{
			name:     "claude_document_url_to_codex",
			provider: "codex",
			executor: executor.NewCodexExecutor(&config.Config{CodexRequestZstd: &zstdOff}),
			model:    "gpt-6.3-astra",
			format:   "claude",
			badBody:  `{"model":"gpt-6.3-astra","max_tokens":64,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"url","url":"https://example.com/spec.pdf"}}]}]}`,
			goodBody: `{"model":"gpt-6.3-astra","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`,
			wantSubs: []string{"document", "url", "message 1"},
			answer:   "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"ok\"}]}],\"usage\":{\"input_tokens\":1,\"output_tokens\":1,\"total_tokens\":2}}}\n\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int64
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				if !strings.HasPrefix(tt.answer, "{") {
					w.Header().Set("Content-Type", "text/event-stream")
				} else {
					w.Header().Set("Content-Type", "application/json")
				}
				_, _ = io.WriteString(w, tt.answer)
			}))
			defer upstream.Close()

			manager := coreauth.NewManager(nil, nil, nil)
			manager.SetRetryConfig(2, 0)
			manager.RegisterExecutor(tt.executor)
			var authIDs []string
			for _, name := range []string{"a", "b"} {
				id := "att-reject-" + tt.provider + "-" + name
				authIDs = append(authIDs, id)
				if _, err := manager.Register(context.Background(), &coreauth.Auth{
					ID: id, Provider: tt.provider, Status: coreauth.StatusActive,
					Attributes: map[string]string{
						"base_url": upstream.URL,
						"api_key":  "key-" + name,
					},
					Metadata: map[string]any{
						"access_token": "token-" + name,
						"account_id":   name,
						"email":        name + "@example.test",
						"expired":      time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339),
					},
				}); err != nil {
					t.Fatalf("Register(%s): %v", id, err)
				}
				registry.GetGlobalRegistry().RegisterClient(id, tt.provider, []*registry.ModelInfo{{ID: tt.model, Object: "model", OwnedBy: tt.provider}})
				t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(id) })
			}

			send := func(raw string) error {
				payload := []byte(raw)
				format := sdktranslator.FromString(tt.format)
				_, err := manager.Execute(
					coreexecutor.WithRoundTripper(context.Background(), redirectTransport{to: upstream.URL}),
					[]string{tt.provider},
					coreexecutor.Request{Model: tt.model, Payload: payload, Format: format},
					coreexecutor.Options{SourceFormat: format, OriginalRequest: payload},
				)
				return err
			}

			err := send(tt.badBody)
			if err == nil {
				t.Fatal("expected HTTP 400 error, got nil")
			}
			var status interface{ StatusCode() int }
			if !errors.As(err, &status) || status.StatusCode() != http.StatusBadRequest {
				t.Fatalf("got err = %#v, want StatusCode() == 400", err)
			}
			for _, sub := range tt.wantSubs {
				if !strings.Contains(err.Error(), sub) {
					t.Fatalf("error %q missing %q", err.Error(), sub)
				}
			}
			if got := calls.Load(); got != 0 {
				t.Fatalf("upstream called %d times, want 0", got)
			}
			for _, id := range authIDs {
				auth, ok := manager.GetByID(id)
				if !ok {
					t.Fatalf("auth %s disappeared from manager", id)
				}
				if auth.Status != coreauth.StatusActive || auth.Unavailable || auth.LastError != nil || !auth.NextRetryAfter.IsZero() {
					t.Fatalf("auth %s mutated after client 400: status=%v unavailable=%v lastErr=%v nextRetry=%v", id, auth.Status, auth.Unavailable, auth.LastError, auth.NextRetryAfter)
				}
				if state := auth.ModelStates[tt.model]; state != nil && (state.Unavailable || state.LastError != nil || !state.NextRetryAfter.IsZero()) {
					t.Fatalf("auth %s model state mutated after client 400: %+v", id, state)
				}
			}

			if err := send(tt.goodBody); err != nil {
				t.Fatalf("plain-text request after rejected attachment failed: %v", err)
			}
			if got := calls.Load(); got != 1 {
				t.Fatalf("plain-text request reached upstream %d times, want 1", got)
			}
		})
	}
}
