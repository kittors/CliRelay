package executor

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	xaiauth "github.com/router-for-me/CLIProxyAPI/v6/internal/auth/xai"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	"github.com/tidwall/gjson"
)

func TestXAIPrepareResponsesRequestPreservesClampedMaxOutputTokens(t *testing.T) {
	tests := []struct {
		name         string
		sourceFormat sdktranslator.Format
		payload      string
		wantExists   bool
		wantValue    int64
	}{
		{
			name:         "4.1 max_tokens 500000 clamps to 128000",
			sourceFormat: sdktranslator.FormatOpenAI,
			payload:      `{"model":"grok-4","stream":true,"max_tokens":500000,"messages":[{"role":"user","content":"hi"}]}`,
			wantExists:   true,
			wantValue:    128000,
		},
		{
			name:         "4.1 max_tokens 32000 kept as 32000",
			sourceFormat: sdktranslator.FormatOpenAI,
			payload:      `{"model":"grok-4","stream":true,"max_tokens":32000,"messages":[{"role":"user","content":"hi"}]}`,
			wantExists:   true,
			wantValue:    32000,
		},
		{
			name:         "4.1 max_tokens 256 raises to 16384",
			sourceFormat: sdktranslator.FormatOpenAI,
			payload:      `{"model":"grok-4","stream":true,"max_tokens":256,"messages":[{"role":"user","content":"hi"}]}`,
			wantExists:   true,
			wantValue:    16384,
		},
		{
			name:         "4.1 omitted leaves field absent",
			sourceFormat: sdktranslator.FormatOpenAI,
			payload:      `{"model":"grok-4","stream":true,"messages":[{"role":"user","content":"hi"}]}`,
			wantExists:   false,
		},
		{
			name:         "zero negative float and non-number omitted",
			sourceFormat: sdktranslator.FormatOpenAI,
			payload:      `{"model":"grok-4","stream":true,"max_output_tokens":0,"max_completion_tokens":-100,"max_tokens":"32000","messages":[{"role":"user","content":"hi"}]}`,
			wantExists:   false,
		},
		{
			name:         "fractional number skipped",
			sourceFormat: sdktranslator.FormatOpenAI,
			payload:      `{"model":"grok-4","stream":true,"max_tokens":20000.5,"messages":[{"role":"user","content":"hi"}]}`,
			wantExists:   false,
		},
		{
			name:         "precedence picks first positive integer across fields",
			sourceFormat: sdktranslator.FormatOpenAI,
			payload:      `{"model":"grok-4","stream":true,"max_output_tokens":0,"max_completion_tokens":40000,"max_tokens":50000,"messages":[{"role":"user","content":"hi"}]}`,
			wantExists:   true,
			wantValue:    40000,
		},
		{
			name:         "4.2 responses max_output_tokens 20000 kept as 20000",
			sourceFormat: sdktranslator.FormatOpenAIResponse,
			payload:      `{"model":"grok-4","stream":true,"max_output_tokens":20000,"input":"hi"}`,
			wantExists:   true,
			wantValue:    20000,
		},
		{
			name:         "claude max_tokens 24000 kept as 24000",
			sourceFormat: sdktranslator.FormatClaude,
			payload:      `{"model":"grok-4","stream":true,"max_tokens":24000,"messages":[{"role":"user","content":"hi"}]}`,
			wantExists:   true,
			wantValue:    24000,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, usingAPI := range []bool{false, true} {
				mode := "cli-chat-proxy"
				if usingAPI {
					mode = "api.x.ai"
				}
				t.Run(mode, func(t *testing.T) {
					var captured []byte
					ctx := context.WithValue(context.Background(), util.ContextKeyRoundTripper, xaiStreamRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
						var err error
						captured, err = io.ReadAll(req.Body)
						if err != nil {
							t.Fatalf("read upstream body: %v", err)
						}
						return &http.Response{
							StatusCode: http.StatusOK,
							Status:     "200 OK",
							Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
							Body:       io.NopCloser(strings.NewReader(xaiMinimalCompletedSSE())),
							Request:    req,
						}, nil
					}))

					usingAPIStr := "false"
					if usingAPI {
						usingAPIStr = "true"
					}
					auth := &cliproxyauth.Auth{
						Provider: "xai",
						Attributes: map[string]string{
							"auth_kind": "oauth",
							"api_key":   "tok",
							"base_url":  xaiauth.DefaultAPIBaseURL,
							"using_api": usingAPIStr,
						},
					}
					rawPayload := []byte(tt.payload)
					res, err := NewXAIExecutor(&config.Config{}).ExecuteStream(ctx, auth, cliproxyexecutor.Request{
						Model:   "grok-4",
						Payload: rawPayload,
					}, cliproxyexecutor.Options{
						Stream:          true,
						OriginalRequest: rawPayload,
						SourceFormat:    tt.sourceFormat,
					})
					if err != nil {
						t.Fatalf("ExecuteStream error: %v", err)
					}
					for chunk := range res.Chunks {
						if chunk.Err != nil {
							t.Fatalf("stream chunk error: %v", chunk.Err)
						}
					}

					node := gjson.GetBytes(captured, "max_output_tokens")
					if node.Exists() != tt.wantExists {
						t.Fatalf("max_output_tokens exists = %v (raw=%q), want %v; body=%s", node.Exists(), node.Raw, tt.wantExists, captured)
					}
					if tt.wantExists && node.Int() != tt.wantValue {
						t.Fatalf("max_output_tokens = %d, want %d; body=%s", node.Int(), tt.wantValue, captured)
					}
					if gjson.GetBytes(captured, "max_tokens").Exists() || gjson.GetBytes(captured, "max_completion_tokens").Exists() {
						t.Fatalf("unexpected legacy token limit fields in body: %s", captured)
					}
				})
			}
		})
	}
}

func TestCodexExecutorStillStripsMaxOutputTokens(t *testing.T) {
	var captured []byte
	ctx := context.WithValue(context.Background(), util.ContextKeyRoundTripper, xaiStreamRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		var err error
		captured, err = io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read upstream body: %v", err)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(xaiMinimalCompletedSSE())),
			Request:    req,
		}, nil
	}))

	auth := &cliproxyauth.Auth{
		ID:         "codex-strip-max-tokens",
		Provider:   "codex",
		Status:     cliproxyauth.StatusActive,
		Attributes: map[string]string{"base_url": "https://chatgpt.com/backend-api/codex"},
		Metadata:   map[string]any{"access_token": "tok", "account_id": "acct-1"},
	}
	payload := []byte(`{"model":"gpt-5.4","stream":true,"max_output_tokens":20000,"max_completion_tokens":20000,"max_tokens":20000,"input":"hi"}`)
	res, err := NewCodexExecutor(&config.Config{}).ExecuteStream(ctx, auth, cliproxyexecutor.Request{
		Model:   "gpt-5.4",
		Payload: payload,
		Format:  sdktranslator.FormatOpenAIResponse,
	}, cliproxyexecutor.Options{
		Stream:          true,
		OriginalRequest: payload,
		SourceFormat:    sdktranslator.FormatOpenAIResponse,
	})
	if err != nil {
		t.Fatalf("Codex ExecuteStream error: %v", err)
	}
	for chunk := range res.Chunks {
		if chunk.Err != nil {
			t.Fatalf("stream chunk error: %v", chunk.Err)
		}
	}

	for _, field := range []string{"max_output_tokens", "max_completion_tokens", "max_tokens"} {
		if gjson.GetBytes(captured, field).Exists() {
			t.Fatalf("Codex upstream body must omit %s, got: %s", field, captured)
		}
	}
}
