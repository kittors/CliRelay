package claude

import (
	"testing"

	"github.com/tidwall/gjson"
)

func TestConvertClaudeRequestToCodex_StripsDeferLoading(t *testing.T) {
	input := []byte(`{
		"model": "claude-sonnet-4-6",
		"messages": [{"role": "user", "content": "hi"}],
		"tools": [
			{"name": "WebSearch", "description": "search", "input_schema": {"type": "object"}, "defer_loading": true},
			{"name": "Read", "description": "read", "input_schema": {"type": "object"}}
		]
	}`)

	out := ConvertClaudeRequestToCodex("gpt-5.2", input, true)

	// Ensure defer_loading is removed from all tools in the output
	tools := gjson.GetBytes(out, "tools")
	if !tools.IsArray() {
		t.Fatal("expected tools to be an array")
	}
	tools.ForEach(func(i, tool gjson.Result) bool {
		if tool.Get("defer_loading").Exists() {
			t.Fatalf("tool %d still has defer_loading: %s", i.Int(), tool.Raw)
		}
		return true
	})
}

func TestConvertClaudeRequestToCodex_EmptyToolsOmitsToolChoice(t *testing.T) {
	input := []byte(`{
		"model":"claude-haiku-4-5",
		"messages":[{"role":"user","content":"Create a title"}],
		"tools":[],
		"tool_choice":{"type":"auto"}
	}`)

	out := ConvertClaudeRequestToCodex("grok-4", input, false)
	if gjson.GetBytes(out, "tool_choice").Exists() {
		t.Fatalf("empty tools must not emit tool_choice: %s", out)
	}
	if tools := gjson.GetBytes(out, "tools"); tools.Exists() && len(tools.Array()) != 0 {
		t.Fatalf("unexpected translated tools: %s", out)
	}
}

func TestConvertClaudeRequestToCodex_InlineSystemBecomesDeveloper(t *testing.T) {
	input := []byte(`{
		"model": "claude-sonnet-4-6",
		"messages": [
			{"role": "user", "content": "hello"},
			{"role": "system", "content": [{"type": "text", "text": "inline reminder"}]},
			{"role": "assistant", "content": "working on it"},
			{"role": "system", "content": "follow up note"}
		]
	}`)

	out := ConvertClaudeRequestToCodex("gpt-test", input, false)
	items := gjson.GetBytes(out, "input").Array()
	if len(items) != 4 {
		t.Fatalf("expected 4 input items, got %d: %s", len(items), out)
	}
	wantRoles := []string{"user", "developer", "assistant", "developer"}
	for i, wantRole := range wantRoles {
		if got := items[i].Get("role").String(); got != wantRole {
			t.Fatalf("input[%d].role = %q, want %q: %s", i, got, wantRole, out)
		}
	}
	if got := items[1].Get("content.0.type").String(); got != "input_text" {
		t.Fatalf("input[1].content[0].type = %q, want input_text: %s", got, out)
	}
	if got := items[1].Get("content.0.text").String(); got != "inline reminder" {
		t.Fatalf("input[1].content[0].text = %q, want inline reminder: %s", got, out)
	}
	if got := items[3].Get("content.0.text").String(); got != "follow up note" {
		t.Fatalf("input[3].content[0].text = %q, want follow up note: %s", got, out)
	}
}

func TestConvertClaudeRequestToCodex_SystemForms(t *testing.T) {
	t.Run("string_matches_single_text_block", func(t *testing.T) {
		strReq := []byte(`{"model":"gpt-6.2-astra","system":"WORKSPACE_AGENT_POLICY_R2 <a>&b","messages":[{"role":"user","content":"ping"}]}`)
		arrReq := []byte(`{"model":"gpt-6.2-astra","system":[{"type":"text","text":"WORKSPACE_AGENT_POLICY_R2 <a>&b"}],"messages":[{"role":"user","content":"ping"}]}`)

		strOut := ConvertClaudeRequestToCodex("gpt-6.2-astra", strReq, false)
		arrOut := ConvertClaudeRequestToCodex("gpt-6.2-astra", arrReq, false)

		if got, want := gjson.GetBytes(strOut, "input").Raw, gjson.GetBytes(arrOut, "input").Raw; got != want {
			t.Fatalf("string system input = %s, want identical to single block %s", got, want)
		}
		items := gjson.GetBytes(strOut, "input").Array()
		if len(items) != 2 {
			t.Fatalf("expected 2 input items, got %d: %s", len(items), strOut)
		}
		if items[0].Get("role").String() != "developer" ||
			items[0].Get("content.0.type").String() != "input_text" ||
			items[0].Get("content.0.text").String() != "WORKSPACE_AGENT_POLICY_R2 <a>&b" {
			t.Fatalf("unexpected developer system item: %s", items[0].Raw)
		}
	})

	t.Run("multiple_text_blocks_and_non_text_skipped", func(t *testing.T) {
		req := []byte(`{
			"model": "gpt-6.2-astra",
			"system": [
				{"type": "text", "text": "x-anthropic-billing-header: cc_version=2.1.300.abc; cc_entrypoint=cli;"},
				{"type": "custom", "data": "ignored"},
				{"type": "text", "text": "SECOND_BLOCK", "cache_control": {"type": "ephemeral", "ttl": "1h"}}
			],
			"messages": [{"role": "user", "content": "ping"}]
		}`)
		out := ConvertClaudeRequestToCodex("gpt-6.2-astra", req, false)
		items := gjson.GetBytes(out, "input").Array()
		if len(items) != 2 {
			t.Fatalf("expected 2 input items, got %d: %s", len(items), out)
		}
		parts := items[0].Get("content").Array()
		if len(parts) != 2 {
			t.Fatalf("expected 2 compacted text parts (no null hole), got %d: %s", len(parts), items[0].Raw)
		}
		if parts[0].Get("text").String() != "x-anthropic-billing-header: cc_version=2.1.300.abc; cc_entrypoint=cli;" {
			t.Fatalf("parts[0] = %s, want billing text kept under existing codex translator rule", parts[0].Raw)
		}
		if parts[1].Get("text").String() != "SECOND_BLOCK" {
			t.Fatalf("parts[1] = %s, want SECOND_BLOCK", parts[1].Raw)
		}
	})

	t.Run("empty_string_and_empty_array_omit_developer_message", func(t *testing.T) {
		for _, systemJSON := range []string{`""`, `[]`} {
			req := []byte(`{"model":"gpt-6.2-astra","system":` + systemJSON + `,"messages":[{"role":"user","content":"ping"}]}`)
			out := ConvertClaudeRequestToCodex("gpt-6.2-astra", req, false)
			items := gjson.GetBytes(out, "input").Array()
			if len(items) != 1 || items[0].Get("role").String() != "user" {
				t.Fatalf("system=%s produced unexpected input: %s", systemJSON, out)
			}
		}
	})
}

func TestConvertClaudeRequestToCodex_InlineSystemPositionsAndShapes(t *testing.T) {
	input := []byte(`{
		"model": "claude-sonnet-4-6",
		"system": [{"type": "text", "text": "top-system"}],
		"messages": [
			{"role": "system", "content": "leading-1"},
			{"role": "system", "content": [{"type": "text", "text": "leading-2", "cache_control": {"type": "ephemeral", "ttl": "1h"}}]},
			{"role": "user", "content": "user-1"},
			{"role": "system", "content": [{"type": "text", "text": "mid-1", "cache_control": {"type": "ephemeral"}}, {"type": "text", "text": "mid-2"}]},
			{"role": "system", "content": "mid-3"},
			{"role": "assistant", "content": "assistant-1"},
			{"role": "system", "content": "trailing-1"},
			{"role": "system", "content": [{"type": "text", "text": "trailing-2", "cache_control": {"type": "ephemeral", "ttl": "1h"}}]}
		]
	}`)

	out := ConvertClaudeRequestToCodex("gpt-test", input, false)
	items := gjson.GetBytes(out, "input").Array()
	wantRoles := []string{"developer", "developer", "developer", "user", "developer", "developer", "assistant", "developer", "developer"}
	wantTexts := []string{"top-system", "leading-1", "leading-2", "user-1", "mid-1", "mid-3", "assistant-1", "trailing-1", "trailing-2"}
	if len(items) != len(wantRoles) {
		t.Fatalf("input len = %d, want %d: %s", len(items), len(wantRoles), out)
	}
	for i, item := range items {
		if got := item.Get("role").String(); got == "system" || got != wantRoles[i] {
			t.Fatalf("input[%d].role = %q, want %q (never system): %s", i, got, wantRoles[i], out)
		}
		if got := item.Get("content.0.text").String(); got != wantTexts[i] {
			t.Fatalf("input[%d].content[0].text = %q, want %q: %s", i, got, wantTexts[i], out)
		}
		if item.Get("content.0.cache_control").Exists() {
			t.Fatalf("input[%d] unexpectedly kept cache_control: %s", i, item.Raw)
		}
	}
	if got := items[4].Get("content.1.text").String(); got != "mid-2" {
		t.Fatalf("input[4].content[1].text = %q, want mid-2: %s", got, items[4].Raw)
	}
}
