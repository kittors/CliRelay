package claude

import (
	"testing"

	"github.com/tidwall/gjson"
)

func TestConvertClaudeRequestToCLI_InlineSystemBecomesUserInOrder(t *testing.T) {
	raw := []byte(`{
		"messages": [
			{"role": "system", "content": "leading-1"},
			{"role": "system", "content": [{"type": "text", "text": "leading-2", "cache_control": {"type": "ephemeral", "ttl": "1h"}}]},
			{"role": "user", "content": "user-1"},
			{"role": "system", "content": [{"type": "text", "text": "mid-1", "cache_control": {"type": "ephemeral"}}]},
			{"role": "system", "content": "mid-2"},
			{"role": "assistant", "content": "assistant-1"},
			{"role": "system", "content": "trailing-1"}
		]
	}`)

	out := ConvertClaudeRequestToCLI("gemini-test", raw, false)
	contents := gjson.GetBytes(out, "request.contents").Array()
	wantRoles := []string{"user", "user", "user", "user", "user", "model", "user"}
	wantTexts := []string{"leading-1", "leading-2", "user-1", "mid-1", "mid-2", "assistant-1", "trailing-1"}
	if len(contents) != len(wantRoles) {
		t.Fatalf("request.contents len = %d, want %d: %s", len(contents), len(wantRoles), out)
	}
	for i, item := range contents {
		if got := item.Get("role").String(); got == "system" || got != wantRoles[i] {
			t.Fatalf("request.contents[%d].role = %q, want %q (never system): %s", i, got, wantRoles[i], out)
		}
		if got := item.Get("parts.0.text").String(); got != wantTexts[i] {
			t.Fatalf("request.contents[%d].parts[0].text = %q, want %q: %s", i, got, wantTexts[i], out)
		}
	}
}
