package executor

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	"github.com/tidwall/gjson"
)

// A multi-turn agent request as clients without their own caching send it:
// tools, a plain-string system prompt, and several user turns (tool results
// are user turns on the Claude wire).
const cacheProbePayload = `{"model":"claude-sonnet-4-5","max_tokens":16,
	"system":"You are a coding agent. Long instructions follow.",
	"tools":[{"name":"read","input_schema":{"type":"object"}},{"name":"bash","input_schema":{"type":"object"}}],
	"messages":[
		{"role":"user","content":[{"type":"text","text":"first task"}]},
		{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"bash","input":{}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]},
		{"role":"assistant","content":[{"type":"text","text":"done"}]},
		{"role":"user","content":[{"type":"text","text":"next task"}]}
	]}`

func captureClaudeUpstreamBody(t *testing.T, fingerprint bool, payload string) []byte {
	t.Helper()
	var gotBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","model":"claude-sonnet-4-5","role":"assistant","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	t.Cleanup(server.Close)

	cfg := &config.Config{}
	cfg.IdentityFingerprint.Claude = config.ClaudeIdentityFingerprintConfig{
		Enabled:     fingerprint,
		CLIVersion:  "2.1.88",
		Entrypoint:  "cli",
		SessionMode: "fixed",
		SessionID:   "session-fixed-123",
		DeviceID:    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
	auth := &cliproxyauth.Auth{
		Attributes: map[string]string{"api_key": "oauth-access-token", "base_url": server.URL},
		Metadata:   map[string]any{"type": "claude", "account_uuid": "account-uuid-123"},
	}
	if _, err := NewClaudeExecutor(cfg).Execute(context.Background(), auth, cliproxyexecutor.Request{
		Model:   "claude-sonnet-4-5",
		Payload: []byte(payload),
	}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FromString("claude")}); err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	return gotBody
}

// With the fingerprint on, its own breakpoint on the "You are Claude Code"
// block used to count as the client's, so no other breakpoint was ever added
// and nothing was cached. Tools and the conversation must get breakpoints.
func TestClaudeExecutorCachesConversationWithIdentityFingerprint(t *testing.T) {
	body := captureClaudeUpstreamBody(t, true, cacheProbePayload)

	if got := gjson.GetBytes(body, "system.1.text").String(); got != claudeCodeIdentityText {
		t.Fatalf("system.1.text = %q, want the fingerprint identity block", got)
	}
	if !gjson.GetBytes(body, "tools.1.cache_control").Exists() {
		t.Fatalf("last tool has no cache_control: %s", gjson.GetBytes(body, "tools").Raw)
	}
	// The client's system prompt follows the identity block and needs its own
	// breakpoint; the identity block's one does not cover it.
	if !gjson.GetBytes(body, "system.2.cache_control").Exists() {
		t.Fatalf("client system block has no cache_control: %s", gjson.GetBytes(body, "system").Raw)
	}
	// Second-to-last user turn is the tool_result turn (messages.2).
	if !gjson.GetBytes(body, "messages.2.content.0.cache_control").Exists() {
		t.Fatalf("conversation has no breakpoint: %s", gjson.GetBytes(body, "messages").Raw)
	}
	if n := countCacheControls(body); n != 4 {
		t.Fatalf("cache_control breakpoints = %d, want 4 (identity, tools, system, conversation); Anthropic allows at most 4", n)
	}
}

// A single-turn request has no conversation breakpoint, so the system prompt is
// only cached if its own block is marked.
func TestClaudeExecutorCachesSystemOnFirstTurnWithIdentityFingerprint(t *testing.T) {
	payload := `{"model":"claude-sonnet-4-5","max_tokens":16,
		"system":[{"type":"text","text":"part one"},{"type":"text","text":"part two"}],
		"messages":[{"role":"user","content":[{"type":"text","text":"go"}]}]}`
	body := captureClaudeUpstreamBody(t, true, payload)

	system := gjson.GetBytes(body, "system").Array()
	if len(system) != 4 {
		t.Fatalf("system blocks = %d, want billing, identity and the client's two: %s", len(system), gjson.GetBytes(body, "system").Raw)
	}
	if !system[3].Get("cache_control").Exists() {
		t.Fatalf("last client system block has no cache_control: %s", gjson.GetBytes(body, "system").Raw)
	}
	if system[2].Get("cache_control").Exists() {
		t.Fatalf("only the last client system block should be marked: %s", gjson.GetBytes(body, "system").Raw)
	}
}

// Without the fingerprint the behaviour is unchanged: breakpoints are injected.
func TestClaudeExecutorCachesConversationWithoutIdentityFingerprint(t *testing.T) {
	body := captureClaudeUpstreamBody(t, false, cacheProbePayload)
	if !gjson.GetBytes(body, "tools.1.cache_control").Exists() ||
		!gjson.GetBytes(body, "messages.2.content.0.cache_control").Exists() {
		t.Fatalf("breakpoints missing without fingerprint: %s", body)
	}
}

// A client that places its own breakpoints keeps full control; nothing is
// added beyond the fingerprint's identity block.
func TestClaudeExecutorKeepsClientBreakpointsWithIdentityFingerprint(t *testing.T) {
	payload := `{"model":"claude-sonnet-4-5","max_tokens":16,
		"system":[{"type":"text","text":"client system","cache_control":{"type":"ephemeral"}}],
		"tools":[{"name":"read","input_schema":{"type":"object"}}],
		"messages":[{"role":"user","content":[{"type":"text","text":"a"}]},{"role":"assistant","content":[{"type":"text","text":"b"}]},{"role":"user","content":[{"type":"text","text":"c"}]}]}`
	body := captureClaudeUpstreamBody(t, true, payload)

	if gjson.GetBytes(body, "tools.0.cache_control").Exists() {
		t.Fatalf("a breakpoint was added to tools although the client manages caching: %s", body)
	}
	if gjson.GetBytes(body, "messages.0.content.0.cache_control").Exists() {
		t.Fatalf("a breakpoint was added to messages although the client manages caching: %s", body)
	}
}

func TestCountClientCacheControlsIgnoresFingerprintBlock(t *testing.T) {
	payload := []byte(`{"system":[{"type":"text","text":"billing"},{"type":"text","text":"` + claudeCodeIdentityText + `","cache_control":{"type":"ephemeral"}},{"type":"text","text":"client"}]}`)
	if n := countClientCacheControls(payload); n != 0 {
		t.Fatalf("countClientCacheControls = %d, want 0", n)
	}
	payload = []byte(`{"system":[{"type":"text","text":"` + claudeCodeIdentityText + `","cache_control":{"type":"ephemeral"}},{"type":"text","text":"client","cache_control":{"type":"ephemeral"}}]}`)
	if n := countClientCacheControls(payload); n != 1 {
		t.Fatalf("countClientCacheControls = %d, want 1", n)
	}
	payload = []byte(`{"system":[{"type":"text","text":"` + claudeCodeIdentityText + `","cache_control":{"type":"ephemeral","ttl":"1h"}}]}`)
	if n := countClientCacheControls(payload); n != 1 {
		t.Fatalf("countClientCacheControls with client 1h identity = %d, want 1", n)
	}
}

func assertValidClaudeCacheTTLOrder(t *testing.T, body []byte) {
	t.Helper()
	var seen []string
	var maxSeen time.Duration = -1
	check := func(loc string, cc gjson.Result) {
		if !cc.Exists() {
			return
		}
		ttl, ok := parseCacheControlTTL(cc)
		if !ok {
			t.Fatalf("%s has invalid cache_control ttl: %s", loc, cc.Raw)
		}
		if maxSeen >= 0 && ttl > maxSeen {
			t.Fatalf("cache_control TTL increased at %s (%s) after shorter TTL (%s); seen=%v", loc, cc.Raw, maxSeen, seen)
		}
		if maxSeen < 0 || ttl < maxSeen {
			maxSeen = ttl
		}
		seen = append(seen, loc+":"+cc.Raw)
	}
	gjson.GetBytes(body, "tools").ForEach(func(i, tool gjson.Result) bool {
		check("tools."+i.String(), tool.Get("cache_control"))
		return true
	})
	gjson.GetBytes(body, "system").ForEach(func(i, item gjson.Result) bool {
		check("system."+i.String(), item.Get("cache_control"))
		return true
	})
	gjson.GetBytes(body, "messages").ForEach(func(mi, msg gjson.Result) bool {
		content := msg.Get("content")
		if content.IsArray() {
			content.ForEach(func(bi, block gjson.Result) bool {
				check("messages."+mi.String()+".content."+bi.String(), block.Get("cache_control"))
				return true
			})
		}
		return true
	})
	check("cache_control", gjson.GetBytes(body, "cache_control"))
}

func captureClaudeUpstreamBodyMode(t *testing.T, mode string, payload string) []byte {
	t.Helper()
	var gotBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		if mode == "count_tokens" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"input_tokens":12}`))
			return
		}
		if mode == "stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"role\":\"assistant\",\"content\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":0}}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","model":"claude-sonnet-4-5","role":"assistant","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	t.Cleanup(server.Close)

	cfg := &config.Config{}
	cfg.IdentityFingerprint.Claude = config.ClaudeIdentityFingerprintConfig{
		Enabled:     true,
		CLIVersion:  "2.1.88",
		Entrypoint:  "cli",
		SessionMode: "fixed",
		SessionID:   "session-fixed-123",
		DeviceID:    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
	auth := &cliproxyauth.Auth{
		Attributes: map[string]string{"api_key": "oauth-access-token", "base_url": server.URL},
		Metadata:   map[string]any{"type": "claude", "account_uuid": "account-uuid-123"},
	}
	exec := NewClaudeExecutor(cfg)
	req := cliproxyexecutor.Request{Model: "claude-sonnet-4-5", Payload: []byte(payload)}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FromString("claude"), Stream: mode == "stream"}
	switch mode {
	case "count_tokens":
		if _, err := exec.CountTokens(context.Background(), auth, req, opts); err != nil {
			t.Fatalf("CountTokens error: %v", err)
		}
	case "stream":
		res, err := exec.ExecuteStream(context.Background(), auth, req, opts)
		if err != nil {
			t.Fatalf("ExecuteStream error: %v", err)
		}
		for chunk := range res.Chunks {
			if chunk.Err != nil {
				t.Fatalf("stream chunk error: %v", chunk.Err)
			}
		}
	default:
		if _, err := exec.Execute(context.Background(), auth, req, opts); err != nil {
			t.Fatalf("Execute error: %v", err)
		}
	}
	return gotBody
}

func TestClaudeExecutorDropsGateway5mBreakpointBeforeClient1h(t *testing.T) {
	// Reproduces issue #1350: client sends 3 breakpoints with ttl="1h" and does
	// not include the Claude Code banner, so the gateway prepends it.
	payload := `{"model":"claude-sonnet-4-5","max_tokens":16,
		"system":[
			{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.330.d01; cc_entrypoint=local-agent;"},
			{"type":"text","text":"You are a Claude agent, built on Anthropic's Claude Agent SDK.","cache_control":{"type":"ephemeral","ttl":"1h"}},
			{"type":"text","text":"Chat system instructions","cache_control":{"type":"ephemeral","ttl":"1h"}}
		],
		"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral","ttl":"1h"}}]}]}`

	for _, mode := range []string{"nonstream", "stream", "count_tokens"} {
		t.Run(mode, func(t *testing.T) {
			body := captureClaudeUpstreamBodyMode(t, mode, payload)
			assertValidClaudeCacheTTLOrder(t, body)

			if got := gjson.GetBytes(body, "system.1.text").String(); got != claudeCodeIdentityText {
				t.Fatalf("system.1.text = %q, want identity block", got)
			}
			if gjson.GetBytes(body, "system.1.cache_control").Exists() {
				t.Fatalf("gateway 5m cache_control must be dropped before client 1h blocks: %s", gjson.GetBytes(body, "system").Raw)
			}
			if got := gjson.GetBytes(body, "system.2.cache_control.ttl").String(); got != "1h" {
				t.Fatalf("system.2 ttl = %q, want 1h", got)
			}
			if got := gjson.GetBytes(body, "system.3.cache_control.ttl").String(); got != "1h" {
				t.Fatalf("system.3 ttl = %q, want 1h", got)
			}
			if got := gjson.GetBytes(body, "messages.0.content.0.cache_control.ttl").String(); got != "1h" {
				t.Fatalf("messages.0 ttl = %q, want 1h", got)
			}
		})
	}
}

func TestClaudeExecutorIdentityTTLBoundaryCases(t *testing.T) {
	t.Run("tools_and_messages_1h_unmarked_system", func(t *testing.T) {
		payload := `{"model":"claude-sonnet-4-5","max_tokens":16,
			"tools":[{"name":"read","input_schema":{"type":"object"},"cache_control":{"type":"ephemeral","ttl":"1h"}}],
			"system":"plain system",
			"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral","ttl":"1h"}}]}]}`
		body := captureClaudeUpstreamBody(t, true, payload)
		assertValidClaudeCacheTTLOrder(t, body)
		if gjson.GetBytes(body, "system.1.cache_control").Exists() {
			t.Fatalf("gateway 5m cache_control should be dropped before 1h message block: %s", gjson.GetBytes(body, "system").Raw)
		}
	})

	t.Run("automatic_top_level_1h", func(t *testing.T) {
		payload := `{"model":"claude-sonnet-4-5","max_tokens":16,
			"cache_control":{"type":"ephemeral","ttl":"1h"},
			"system":"plain system",
			"messages":[{"role":"user","content":"hi"}]}`
		body := captureClaudeUpstreamBody(t, true, payload)
		assertValidClaudeCacheTTLOrder(t, body)
		if gjson.GetBytes(body, "system.1.cache_control").Exists() {
			t.Fatalf("gateway 5m cache_control should be dropped before top-level 1h cache_control: %s", gjson.GetBytes(body, "system").Raw)
		}
		if got := gjson.GetBytes(body, "cache_control.ttl").String(); got != "1h" {
			t.Fatalf("top-level cache_control.ttl = %q, want 1h", got)
		}
	})

	t.Run("tools_1h_then_messages_5m_keeps_identity_5m", func(t *testing.T) {
		payload := `{"model":"claude-sonnet-4-5","max_tokens":16,
			"tools":[{"name":"read","input_schema":{"type":"object"},"cache_control":{"type":"ephemeral","ttl":"1h"}}],
			"system":"plain system",
			"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}]}`
		body := captureClaudeUpstreamBody(t, true, payload)
		assertValidClaudeCacheTTLOrder(t, body)
		if !gjson.GetBytes(body, "system.1.cache_control").Exists() {
			t.Fatalf("gateway 5m cache_control should remain when no later block uses 1h: %s", gjson.GetBytes(body, "system").Raw)
		}
	})
}

func TestClaudeExecutorPreservesClient1hOnIdentityBlock(t *testing.T) {
	t.Run("preserves_with_other_breakpoints", func(t *testing.T) {
		payload := `{"model":"claude-sonnet-4-5","max_tokens":16,
			"system":[
				{"type":"text","text":"` + claudeCodeIdentityText + `","cache_control":{"type":"ephemeral","ttl":"1h"}},
				{"type":"text","text":"long prompt","cache_control":{"type":"ephemeral","ttl":"1h"}}
			],
			"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral","ttl":"1h"}}]}]}`
		body := captureClaudeUpstreamBody(t, true, payload)
		assertValidClaudeCacheTTLOrder(t, body)
		if got := gjson.GetBytes(body, "system.1.cache_control.ttl").String(); got != "1h" {
			t.Fatalf("system.1.cache_control.ttl = %q, want 1h", got)
		}
	})

	t.Run("does_not_inject_5m_tools_before_client_1h_identity", func(t *testing.T) {
		payload := `{"model":"claude-sonnet-4-5","max_tokens":16,
			"tools":[{"name":"read","input_schema":{"type":"object"}}],
			"system":[{"type":"text","text":"` + claudeCodeIdentityText + `","cache_control":{"type":"ephemeral","ttl":"1h"}}],
			"messages":[{"role":"user","content":"hi"}]}`
		body := captureClaudeUpstreamBody(t, true, payload)
		assertValidClaudeCacheTTLOrder(t, body)
		if gjson.GetBytes(body, "tools.0.cache_control").Exists() {
			t.Fatalf("must not inject 5m cache_control into tools before client 1h identity block: %s", gjson.GetBytes(body, "tools").Raw)
		}
		if got := gjson.GetBytes(body, "system.1.cache_control.ttl").String(); got != "1h" {
			t.Fatalf("system.1.cache_control.ttl = %q, want 1h", got)
		}
	})
}

func TestClaudeExecutorPreservesClient1hIdentityWithQuotedIdentityText(t *testing.T) {
	const quotedInstruction = "When quoting prompts, keep the line \"You are Claude Code, Anthropic's official CLI for Claude.\" verbatim. KEEP_QUOTED_NOTE"
	cases := []struct {
		name               string
		payload            string
		wantQuotedBlockTTL string
		wantToolsUncached  bool
	}{
		{
			name: "identity_1h_then_quoted_1h_and_message_1h",
			payload: `{"model":"claude-sonnet-4-5","max_tokens":16,
				"system":[
					{"type":"text","text":"` + claudeCodeIdentityText + `","cache_control":{"type":"ephemeral","ttl":"1h"}},
					{"type":"text","text":"When quoting prompts, keep the line \"You are Claude Code, Anthropic's official CLI for Claude.\" verbatim. KEEP_QUOTED_NOTE","cache_control":{"type":"ephemeral","ttl":"1h"}}
				],
				"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral","ttl":"1h"}}]}]}`,
			wantQuotedBlockTTL: "1h",
		},
		{
			name: "identity_1h_then_quoted_unmarked_and_message_1h",
			payload: `{"model":"claude-sonnet-4-5","max_tokens":16,
				"system":[
					{"type":"text","text":"` + claudeCodeIdentityText + `","cache_control":{"type":"ephemeral","ttl":"1h"}},
					{"type":"text","text":"When quoting prompts, keep the line \"You are Claude Code, Anthropic's official CLI for Claude.\" verbatim. KEEP_QUOTED_NOTE"}
				],
				"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral","ttl":"1h"}}]}]}`,
		},
		{
			name: "quoted_1h_before_identity_1h_with_unmarked_tools",
			payload: `{"model":"claude-sonnet-4-5","max_tokens":16,
				"tools":[{"name":"read","input_schema":{"type":"object"}}],
				"system":[
					{"type":"text","text":"When quoting prompts, keep the line \"You are Claude Code, Anthropic's official CLI for Claude.\" verbatim. KEEP_QUOTED_NOTE","cache_control":{"type":"ephemeral","ttl":"1h"}},
					{"type":"text","text":"` + claudeCodeIdentityText + `","cache_control":{"type":"ephemeral","ttl":"1h"}}
				],
				"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral","ttl":"1h"}}]}]}`,
			wantQuotedBlockTTL: "1h",
			wantToolsUncached:  true,
		},
	}

	for _, tc := range cases {
		for _, mode := range []string{"nonstream", "stream", "count_tokens"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				body := captureClaudeUpstreamBodyMode(t, mode, tc.payload)
				assertValidClaudeCacheTTLOrder(t, body)

				if tc.wantToolsUncached && gjson.GetBytes(body, "tools.0.cache_control").Exists() {
					t.Fatalf("tools.0 must not receive injected 5m cache_control: %s", gjson.GetBytes(body, "tools").Raw)
				}
				if got := gjson.GetBytes(body, "system.1.text").String(); got != claudeCodeIdentityText {
					t.Fatalf("system.1.text = %q, want identity block", got)
				}
				if got := gjson.GetBytes(body, "system.1.cache_control.ttl").String(); got != "1h" {
					t.Fatalf("system.1.cache_control.ttl = %q, want 1h; system=%s", got, gjson.GetBytes(body, "system").Raw)
				}

				identityCount := 0
				quotedCount := 0
				for _, item := range gjson.GetBytes(body, "system").Array() {
					if item.Get("type").String() != "text" {
						continue
					}
					text := item.Get("text").String()
					if strings.TrimSpace(text) == claudeCodeIdentityText {
						identityCount++
					}
					if text == quotedInstruction {
						quotedCount++
						if tc.wantQuotedBlockTTL != "" {
							if got := item.Get("cache_control.ttl").String(); got != tc.wantQuotedBlockTTL {
								t.Fatalf("quoted instruction ttl = %q, want %q; system=%s", got, tc.wantQuotedBlockTTL, gjson.GetBytes(body, "system").Raw)
							}
						} else if item.Get("cache_control").Exists() {
							t.Fatalf("unmarked quoted instruction unexpectedly gained cache_control: %s", item.Raw)
						}
					}
				}
				if identityCount != 1 {
					t.Fatalf("identity block count = %d, want 1; system=%s", identityCount, gjson.GetBytes(body, "system").Raw)
				}
				if quotedCount != 1 {
					t.Fatalf("quoted instruction block count = %d, want 1; system=%s", quotedCount, gjson.GetBytes(body, "system").Raw)
				}
			})
		}
	}
}
