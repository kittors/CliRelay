package apitools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

func TestTokenTargetAllowed(t *testing.T) {
	account := func(provider, baseURL string) *coreauth.Auth {
		auth := &coreauth.Auth{Provider: provider}
		if baseURL != "" {
			auth.Attributes = map[string]string{"base_url": baseURL}
		}
		return auth
	}
	cases := []struct {
		name   string
		auth   *coreauth.Auth
		target string
		want   bool
	}{
		// Every target the panel sends a token to today.
		{"codex usage", account("codex", ""), "https://chatgpt.com/backend-api/wham/usage", true},
		{"claude usage", account("claude", ""), "https://api.anthropic.com/api/oauth/usage", true},
		{"antigravity models", account("antigravity", ""), "https://daily-cloudcode-pa.sandbox.googleapis.com/v1internal:fetchAvailableModels", true},
		{"gemini cli quota", account("gemini-cli", ""), "https://cloudcode-pa.googleapis.com/v1internal:retrieveUserQuota", true},
		{"kiro usage", account("kiro", ""), "https://codewhisperer.us-east-1.amazonaws.com", true},

		{"case and trailing dot", account("Codex", ""), "https://API.OpenAI.com./v1/models", true},
		{"own base url", account("openai-compatibility", "https://relay.example.com/v1"), "https://relay.example.com/v1/models", true},
		{"base url in metadata", &coreauth.Auth{Provider: "custom", Metadata: map[string]any{"base_url": "https://gw.example.com"}}, "https://gw.example.com/x", true},

		{"somebody else's server", account("codex", ""), "https://collector.example.com/", false},
		{"another provider", account("codex", ""), "https://api.anthropic.com/", false},
		{"lookalike suffix", account("codex", ""), "https://chatgpt.com.example.com/", false},
		{"lookalike prefix", account("codex", ""), "https://badopenai.com/", false},
		{"userinfo trick", account("codex", ""), "https://chatgpt.com@collector.example.com/", false},
		{"subdomain of the base url", account("openai-compatibility", "https://relay.example.com/v1"), "https://x.relay.example.com/", false},
		{"unknown provider without base url", account("custom", ""), "https://api.example.com/", false},
		{"aws virtual machine", account("kiro", ""), "https://ec2-1-2-3-4.compute-1.amazonaws.com/", false},
		{"aws api gateway", account("bedrock", ""), "https://abc123.execute-api.us-east-1.amazonaws.com/", false},
		{"aws bucket", account("bedrock", ""), "https://bedrock.s3.us-east-1.amazonaws.com/", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target, err := url.Parse(tc.target)
			if err != nil {
				t.Fatal(err)
			}
			if got := tokenTargetAllowed(tc.auth, target, nil); got != tc.want {
				t.Fatalf("tokenTargetAllowed(%s, %s) = %v, want %v", tc.auth.Provider, tc.target, got, tc.want)
			}
		})
	}

	allowlist := parseAPICallAllowlist("probe.example.com, 203.0.113.7")
	for target, want := range map[string]bool{
		"https://probe.example.com/":  true,
		"http://203.0.113.7/":         true,
		"https://other.example.com/":  false,
		"https://a.probe.example.com": false,
	} {
		parsed, _ := url.Parse(target)
		if got := tokenTargetAllowed(account("codex", ""), parsed, allowlist); got != want {
			t.Errorf("with the allow list: tokenTargetAllowed(%s) = %v, want %v", target, got, want)
		}
	}
}

// Whoever may call the tool must not be able to read an account's token by
// having it sent to a server of their own.
func TestAPICallRefusesToSendTokenElsewhere(t *testing.T) {
	var hits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(proxy.Close)

	auth := &coreauth.Auth{ID: "codex.json", Provider: "codex", ProxyURL: proxy.URL, Metadata: map[string]any{"access_token": "tok-1"}}
	manager := coreauth.NewManager(nil, nil, nil)
	if _, err := manager.Register(context.Background(), auth); err != nil {
		t.Fatal(err)
	}
	idx := auth.EnsureIndex()
	svc := New(&config.Config{}, manager, Dependencies{})
	call := func(header map[string]string) (int, any) {
		return svc.APICall(context.Background(), APICallRequest{
			AuthIndexSnake: &idx, Method: http.MethodGet, URL: "http://collector.example.com/", Header: header,
		})
	}

	status, payload := call(map[string]string{"X-Anything": "$TOKEN$"})
	apiErr, ok := payload.(APIErrorPayload)
	if status != http.StatusBadRequest || !ok || apiErr.Error.Code != "token_target_not_allowed" {
		t.Fatalf("got %d %#v, want 400 token_target_not_allowed", status, payload)
	}
	if hits.Load() != 0 {
		t.Fatal("the request left the server")
	}
	// Without the token the tool still reaches any public address.
	if status, payload = call(map[string]string{"X-Anything": "plain"}); status != http.StatusOK {
		t.Fatalf("got %d %#v, want 200", status, payload)
	}
}
