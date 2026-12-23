package executor_test

import (
	"context"
	"errors"
	"fmt"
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

// A request that names a file no account holds is the caller's mistake. Through
// the real scheduler and executors, with only the upstream stubbed, it must
// reach one account, come back with the upstream's own answer, and leave the
// pool serving everyone else, however often it is repeated.
func TestDeadFileReferenceLeavesThePoolUsable(t *testing.T) {
	const deadFile = "file_dead0000000000000000"
	zstdOff := false
	tests := []struct {
		provider string
		executor coreauth.ProviderExecutor
		model    string
		format   string
		// request is a format string taking the session number and an optional
		// content part that names the file.
		request string
		file    string
		status  int
		refusal string
		wording string
		answer  string
	}{
		{
			// The refusal is the Codex backend's own answer, seen on 2026-12-22.
			provider: "codex",
			executor: executor.NewCodexExecutor(&config.Config{CodexRequestZstd: &zstdOff}),
			model:    "gpt-6.3-astra",
			format:   "openai-response",
			request:  `{"model":"gpt-6.3-astra","prompt_cache_key":"019a0000-0000-7000-8000-%012d","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}%s]}]}`,
			file:     `,{"type":"input_image","file_id":"` + deadFile + `"}`,
			status:   http.StatusBadRequest,
			refusal:  `{"error":{"message":"Failed to download file. File URL is invalid.","type":"invalid_request_error","param":"url","code":"invalid_value"}}`,
			wording:  "Failed to download file",
			answer:   "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"ok\"}]}],\"usage\":{\"input_tokens\":1,\"output_tokens\":1,\"total_tokens\":2}}}\n\n",
		},
		{
			// The refusal is the sample in Anthropic's Files API documentation.
			provider: "claude",
			executor: executor.NewClaudeExecutor(&config.Config{}),
			model:    "claude-opus-5-6",
			format:   "claude",
			request:  `{"model":"claude-opus-5-6","max_tokens":64,"metadata":{"user_id":"session-%d"},"messages":[{"role":"user","content":[{"type":"text","text":"hi"}%s]}]}`,
			file:     `,{"type":"image","source":{"type":"file","file_id":"` + deadFile + `"}}`,
			status:   http.StatusNotFound,
			refusal:  "{\"type\":\"error\",\"error\":{\"type\":\"not_found_error\",\"message\":\"File `" + deadFile + "` not found.\"}}",
			wording:  "not found",
			answer:   `{"id":"m","type":"message","role":"assistant","model":"claude-opus-5-6","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`,
		},
		{
			// The refusal is the one the Gemini API gives for an expired file.
			provider: "antigravity",
			executor: executor.NewAntigravityExecutor(&config.Config{}),
			model:    "gemini-3.8-flash-high",
			format:   "gemini",
			request:  `{"sessionId":"%d","contents":[{"role":"user","parts":[{"text":"hi"}%s]}]}`,
			file:     `,{"fileData":{"mimeType":"image/png","fileUri":"https://files.invalid/v1beta/files/` + deadFile + `"}}`,
			status:   http.StatusForbidden,
			refusal:  `{"error":{"code":403,"message":"You do not have permission to access the File ` + deadFile + ` or it may not exist.","status":"PERMISSION_DENIED"}}`,
			wording:  "it may not exist",
			answer:   "data: {\"response\":{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"ok\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":1,\"candidatesTokenCount\":1,\"totalTokenCount\":2},\"responseId\":\"r\"}}\n\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.provider, func(t *testing.T) {
			var calls atomic.Int64
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				body, _ := io.ReadAll(r.Body)
				if strings.Contains(string(body), deadFile) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tt.status)
					_, _ = io.WriteString(w, tt.refusal)
					return
				}
				if !strings.HasPrefix(tt.answer, "{") {
					w.Header().Set("Content-Type", "text/event-stream")
				}
				_, _ = io.WriteString(w, tt.answer)
			}))
			defer upstream.Close()

			manager := coreauth.NewManager(nil, nil, nil)
			manager.SetRetryConfig(0, 0)
			manager.RegisterExecutor(tt.executor)
			for _, name := range []string{"a", "b"} {
				id := "dead-file-" + tt.provider + "-" + name
				if _, err := manager.Register(context.Background(), &coreauth.Auth{
					ID: id, Provider: tt.provider, Status: coreauth.StatusActive,
					Attributes: map[string]string{"base_url": upstream.URL},
					Metadata: map[string]any{
						"access_token": "token-" + name, "account_id": name, "email": name + "@example.test", "project_id": "test",
						"expired": time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339),
					},
				}); err != nil {
					t.Fatalf("Register(%s): %v", id, err)
				}
				registry.GetGlobalRegistry().RegisterClient(id, tt.provider, []*registry.ModelInfo{{ID: tt.model, Object: "model", OwnedBy: tt.provider}})
				t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(id) })
			}
			ask := func(session int, file string) error {
				payload := []byte(fmt.Sprintf(tt.request, session, file))
				format := sdktranslator.FromString(tt.format)
				_, err := manager.Execute(
					coreexecutor.WithRoundTripper(context.Background(), redirectTransport{to: upstream.URL}),
					[]string{tt.provider},
					coreexecutor.Request{Model: tt.model, Payload: payload, Format: format},
					coreexecutor.Options{SourceFormat: format, OriginalRequest: payload},
				)
				return err
			}

			// Enough repeats, across sessions, to trip every per-account limit.
			for i := 1; i <= 16; i++ {
				before := calls.Load()
				err := ask(i%4, tt.file)
				if err == nil || !strings.Contains(err.Error(), tt.wording) {
					t.Fatalf("request %d with a dead file: err = %v, want the upstream's refusal", i, err)
				}
				var status interface{ StatusCode() int }
				if !errors.As(err, &status) || status.StatusCode() != tt.status {
					t.Fatalf("request %d with a dead file: err = %#v, want status %d", i, err, tt.status)
				}
				if got := calls.Load() - before; got != 1 {
					t.Fatalf("request %d with a dead file reached the upstream %d times, want 1: another account cannot read it either", i, got)
				}
			}
			if err := ask(99, ""); err != nil {
				t.Fatalf("an ordinary request after the dead ones failed: %v", err)
			}
		})
	}
}
