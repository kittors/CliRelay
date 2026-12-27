package executor

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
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

func xaiMinimalCompletedSSE() string {
	return strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_hdr_1","model":"grok-4","created_at":1710000001}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":"ok"}`,
		``,
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"id":"resp_hdr_1","model":"grok-4","status":"completed","usage":{"input_tokens":5,"output_tokens":2,"total_tokens":7}}}`,
		``,
	}, "\n")
}

func TestXAIExecutorStreamSendsRepetitionGuardHeadersForChatResponsesAndClaude(t *testing.T) {
	tests := []struct {
		name         string
		sourceFormat sdktranslator.Format
		payload      string
	}{
		{
			name:         "1.1 chat stream",
			sourceFormat: sdktranslator.FormatOpenAI,
			payload:      `{"model":"grok-4","stream":true,"messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name:         "1.2 responses stream",
			sourceFormat: sdktranslator.FormatOpenAIResponse,
			payload:      `{"model":"grok-4","stream":true,"input":"hi"}`,
		},
		{
			name:         "1.2 claude stream",
			sourceFormat: sdktranslator.FormatClaude,
			payload:      `{"model":"grok-4","stream":true,"messages":[{"role":"user","content":"hi"}]}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var captured http.Header
			ctx := context.WithValue(context.Background(), util.ContextKeyRoundTripper, xaiStreamRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
				wantURL := strings.TrimRight(xaiauth.CLIChatProxyBaseURL, "/") + "/responses"
				if got := req.URL.String(); got != wantURL {
					t.Fatalf("upstream URL = %q, want %q", got, wantURL)
				}
				captured = req.Header.Clone()
				return &http.Response{
					StatusCode: http.StatusOK,
					Status:     "200 OK",
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(xaiMinimalCompletedSSE())),
					Request:    req,
				}, nil
			}))

			auth := grokBuildOAuthAuth("xai-guard-"+tt.name, "guard@example.com")
			auth.Attributes["api_key"] = "oauth-token"
			auth.Attributes["base_url"] = xaiauth.DefaultAPIBaseURL
			auth.Attributes["using_api"] = "false"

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

			if got := captured.Get("X-Grok-Doom-Loop-Check"); got != "1024" {
				t.Fatalf("X-Grok-Doom-Loop-Check = %q, want 1024", got)
			}
			if got := captured.Get("X-Grok-Exact-Repetition-Check"); got != "64" {
				t.Fatalf("X-Grok-Exact-Repetition-Check = %q, want 64", got)
			}
		})
	}
}

func TestXAIExecutorStreamHonorsClientRepetitionGuardHeaders(t *testing.T) {
	var captured http.Header
	inbound := http.Header{}
	inbound.Set("x-grok-doom-loop-check", "2048")
	ctx := contextWithInboundHeaders(http.MethodPost, "/v1/chat/completions", inbound)
	ctx = context.WithValue(ctx, util.ContextKeyRoundTripper, xaiStreamRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		captured = req.Header.Clone()
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(xaiMinimalCompletedSSE())),
			Request:    req,
		}, nil
	}))

	auth := grokBuildOAuthAuth("xai-guard-client", "client@example.com")
	auth.Attributes["api_key"] = "oauth-token"
	auth.Attributes["base_url"] = xaiauth.DefaultAPIBaseURL
	auth.Attributes["using_api"] = "false"

	payload := []byte(`{"model":"grok-4","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	res, err := NewXAIExecutor(&config.Config{}).ExecuteStream(ctx, auth, cliproxyexecutor.Request{
		Model:   "grok-4",
		Payload: payload,
	}, cliproxyexecutor.Options{
		Stream:          true,
		OriginalRequest: payload,
		SourceFormat:    sdktranslator.FormatOpenAI,
	})
	if err != nil {
		t.Fatalf("ExecuteStream error: %v", err)
	}
	for chunk := range res.Chunks {
		if chunk.Err != nil {
			t.Fatalf("stream chunk error: %v", chunk.Err)
		}
	}

	if got := captured.Get("X-Grok-Doom-Loop-Check"); got != "2048" {
		t.Fatalf("X-Grok-Doom-Loop-Check = %q, want 2048", got)
	}
	if got := captured.Get("X-Grok-Exact-Repetition-Check"); got != "64" {
		t.Fatalf("X-Grok-Exact-Repetition-Check = %q, want 64", got)
	}
}

func TestXAIExecutorOmitsRepetitionGuardHeadersWhenInapplicable(t *testing.T) {
	t.Run("using_api=true omits headers even if client sends them", func(t *testing.T) {
		var captured http.Header
		inbound := http.Header{}
		inbound.Set("x-grok-doom-loop-check", "2048")
		inbound.Set("x-grok-exact-repetition-check", "128")
		ctx := contextWithInboundHeaders(http.MethodPost, "/v1/chat/completions", inbound)
		ctx = context.WithValue(ctx, util.ContextKeyRoundTripper, xaiStreamRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
			captured = req.Header.Clone()
			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(xaiMinimalCompletedSSE())),
				Request:    req,
			}, nil
		}))

		auth := &cliproxyauth.Auth{
			Provider: "xai",
			Attributes: map[string]string{
				"auth_kind": "oauth",
				"api_key":   "api-key",
				"base_url":  xaiauth.DefaultAPIBaseURL,
				"using_api": "true",
			},
		}
		payload := []byte(`{"model":"grok-4","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		res, err := NewXAIExecutor(&config.Config{}).ExecuteStream(ctx, auth, cliproxyexecutor.Request{
			Model:   "grok-4",
			Payload: payload,
		}, cliproxyexecutor.Options{
			Stream:          true,
			OriginalRequest: payload,
			SourceFormat:    sdktranslator.FormatOpenAI,
		})
		if err != nil {
			t.Fatalf("ExecuteStream error: %v", err)
		}
		for chunk := range res.Chunks {
			if chunk.Err != nil {
				t.Fatalf("stream chunk error: %v", chunk.Err)
			}
		}

		if got := captured.Get("X-Grok-Doom-Loop-Check"); got != "" {
			t.Fatalf("X-Grok-Doom-Loop-Check = %q, want empty", got)
		}
		if got := captured.Get("X-Grok-Exact-Repetition-Check"); got != "" {
			t.Fatalf("X-Grok-Exact-Repetition-Check = %q, want empty", got)
		}
	})

	t.Run("custom base_url omits headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "https://gateway.example.com/v1/responses", nil)
		auth := &cliproxyauth.Auth{
			Attributes: map[string]string{
				"base_url":  "https://gateway.example.com/v1",
				"using_api": "false",
			},
		}
		applyXAIChatHeadersForRequest(req, nil, auth, "tok", true, "grok-4", "")
		if got := req.Header.Get("X-Grok-Doom-Loop-Check"); got != "" {
			t.Fatalf("X-Grok-Doom-Loop-Check = %q, want empty", got)
		}
		if got := req.Header.Get("X-Grok-Exact-Repetition-Check"); got != "" {
			t.Fatalf("X-Grok-Exact-Repetition-Check = %q, want empty", got)
		}
	})

	t.Run("non-stream upstream request omits headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, xaiauth.CLIChatProxyBaseURL+"/responses", nil)
		auth := grokBuildOAuthAuth("xai-nonstream", "ns@example.com")
		applyXAIChatHeadersForRequest(req, nil, auth, "tok", false, "grok-4", "")
		if got := req.Header.Get("X-Grok-Doom-Loop-Check"); got != "" {
			t.Fatalf("X-Grok-Doom-Loop-Check = %q, want empty", got)
		}
		if got := req.Header.Get("X-Grok-Exact-Repetition-Check"); got != "" {
			t.Fatalf("X-Grok-Exact-Repetition-Check = %q, want empty", got)
		}
	})

	t.Run("responses compact, quota probe, images and videos omit headers", func(t *testing.T) {
		auth := grokBuildOAuthAuth("xai-other-paths", "other@example.com")
		cases := []struct {
			name   string
			method string
			url    string
			stream bool
			chat   bool
		}{
			{name: "compact", method: http.MethodPost, url: xaiauth.CLIChatProxyBaseURL + "/responses/compact", stream: true, chat: true},
			{name: "quota", method: http.MethodGet, url: xaiauth.CLIChatProxyBaseURL + xaiauth.BillingWeeklyPath, stream: false, chat: true},
			{name: "models", method: http.MethodGet, url: xaiauth.CLIChatProxyBaseURL + xaiModelsPath, stream: false, chat: true},
			{name: "images", method: http.MethodPost, url: xaiauth.DefaultAPIBaseURL + "/images/generations", stream: false, chat: false},
			{name: "videos", method: http.MethodPost, url: xaiauth.DefaultAPIBaseURL + "/videos/generations", stream: false, chat: false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				req := httptest.NewRequest(tc.method, tc.url, nil)
				if tc.chat {
					applyXAIChatHeadersForRequest(req, nil, auth, "tok", tc.stream, "grok-4", "")
				} else {
					applyXAIHeaders(req, nil, auth, "tok", tc.stream)
				}
				if got := req.Header.Get("X-Grok-Doom-Loop-Check"); got != "" {
					t.Fatalf("X-Grok-Doom-Loop-Check = %q, want empty", got)
				}
				if got := req.Header.Get("X-Grok-Exact-Repetition-Check"); got != "" {
					t.Fatalf("X-Grok-Exact-Repetition-Check = %q, want empty", got)
				}
			})
		}
	})
}

func TestXAIExecutorStreamHandlesDoomLoopCheckEvent(t *testing.T) {
	const doomLoopData = `{"sequence_number":4176,"type":"response.doom_loop_check","doom_loop_check":{"triggers":["tail_repetition:4@response"]}}`
	upstreamSSE := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_loop_1","model":"grok-4","created_at":1710000001}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":"hello "}`,
		``,
		`event: response.doom_loop_check`,
		`data: ` + doomLoopData,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":"world"}`,
		``,
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"id":"resp_loop_1","model":"grok-4","status":"completed","usage":{"input_tokens":5,"output_tokens":4,"total_tokens":9}}}`,
		``,
	}, "\n")

	auth := grokBuildOAuthAuth("xai-doom-event", "doom@example.com")
	auth.Attributes["api_key"] = "oauth-token"
	auth.Attributes["base_url"] = xaiauth.DefaultAPIBaseURL
	auth.Attributes["using_api"] = "false"

	t.Run("chat client ignores doom_loop_check without extra chunks or interruption", func(t *testing.T) {
		ctx := context.WithValue(context.Background(), util.ContextKeyRoundTripper, xaiStreamRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(upstreamSSE)),
				Request:    req,
			}, nil
		}))
		payload := []byte(`{"model":"grok-4","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		res, err := NewXAIExecutor(&config.Config{}).ExecuteStream(ctx, auth, cliproxyexecutor.Request{
			Model:   "grok-4",
			Payload: payload,
		}, cliproxyexecutor.Options{
			Stream:          true,
			OriginalRequest: payload,
			SourceFormat:    sdktranslator.FormatOpenAI,
		})
		if err != nil {
			t.Fatalf("ExecuteStream error: %v", err)
		}

		var chunks []string
		var content strings.Builder
		finishReason := ""
		for chunk := range res.Chunks {
			if chunk.Err != nil {
				t.Fatalf("unexpected chunk error: %v", chunk.Err)
			}
			raw := string(chunk.Payload)
			if strings.Contains(raw, "doom_loop_check") {
				t.Fatalf("chat stream leaked doom_loop_check: %s", raw)
			}
			chunks = append(chunks, raw)
			content.WriteString(gjson.Get(raw, "choices.0.delta.content").String())
			if fr := gjson.Get(raw, "choices.0.finish_reason").String(); fr != "" {
				finishReason = fr
			}
		}
		if len(chunks) != 4 {
			t.Fatalf("chat chunks count = %d, want 4 (role + 2 deltas + stop); chunks=%v", len(chunks), chunks)
		}
		if got := content.String(); got != "hello world" {
			t.Fatalf("content = %q, want %q", got, "hello world")
		}
		if finishReason != "stop" {
			t.Fatalf("finish_reason = %q, want stop", finishReason)
		}
	})

	t.Run("responses client receives doom_loop_check verbatim and completes normally", func(t *testing.T) {
		ctx := context.WithValue(context.Background(), util.ContextKeyRoundTripper, xaiStreamRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(upstreamSSE)),
				Request:    req,
			}, nil
		}))
		payload := []byte(`{"model":"grok-4","stream":true,"input":"hi"}`)
		res, err := NewXAIExecutor(&config.Config{}).ExecuteStream(ctx, auth, cliproxyexecutor.Request{
			Model:   "grok-4",
			Payload: payload,
		}, cliproxyexecutor.Options{
			Stream:          true,
			OriginalRequest: payload,
			SourceFormat:    sdktranslator.FormatOpenAIResponse,
		})
		if err != nil {
			t.Fatalf("ExecuteStream error: %v", err)
		}

		var out strings.Builder
		for chunk := range res.Chunks {
			if chunk.Err != nil {
				t.Fatalf("unexpected chunk error: %v", chunk.Err)
			}
			out.Write(chunk.Payload)
		}
		got := out.String()
		if !strings.Contains(got, "event: response.doom_loop_check\ndata: "+doomLoopData) {
			t.Fatalf("responses stream missing verbatim doom_loop_check event:\n%s", got)
		}
		if !strings.Contains(got, `"delta":"hello "`) || !strings.Contains(got, `"delta":"world"`) {
			t.Fatalf("responses stream missing text deltas:\n%s", got)
		}
		if !strings.Contains(got, `"type":"response.completed"`) {
			t.Fatalf("responses stream missing response.completed:\n%s", got)
		}
	})
}
