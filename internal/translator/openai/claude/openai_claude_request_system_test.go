package claude

import (
	"testing"

	"github.com/tidwall/gjson"
)

func TestConvertClaudeRequestToOpenAI_InlineSystemMessagesPreservedInOrder(t *testing.T) {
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
			{"role": "system", "content": "trailing-1"}
		]
	}`)

	out := ConvertClaudeRequestToOpenAI("gpt-test", input, false)
	msgs := gjson.GetBytes(out, "messages").Array()
	wantRoles := []string{"system", "system", "system", "user", "system", "system", "assistant", "system"}
	if len(msgs) != len(wantRoles) {
		t.Fatalf("messages len = %d, want %d: %s", len(msgs), len(wantRoles), out)
	}
	for i, wantRole := range wantRoles {
		if got := msgs[i].Get("role").String(); got != wantRole {
			t.Fatalf("messages[%d].role = %q, want %q: %s", i, got, wantRole, out)
		}
	}
	if got := msgs[4].Get("content.0.text").String(); got != "mid-1" {
		t.Fatalf("messages[4].content[0].text = %q, want mid-1: %s", got, msgs[4].Raw)
	}
	if got := msgs[4].Get("content.1.text").String(); got != "mid-2" {
		t.Fatalf("messages[4].content[1].text = %q, want mid-2: %s", got, msgs[4].Raw)
	}
	if got := msgs[5].Get("content").String(); got != "mid-3" {
		t.Fatalf("messages[5].content = %q, want mid-3: %s", got, msgs[5].Raw)
	}
	if got := msgs[7].Get("content").String(); got != "trailing-1" {
		t.Fatalf("messages[7].content = %q, want trailing-1: %s", got, msgs[7].Raw)
	}
}
