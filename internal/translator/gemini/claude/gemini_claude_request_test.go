package claude

import (
	"testing"

	"github.com/tidwall/gjson"
)

func TestConvertClaudeRequestToGeminiSkipsEmptyPartsAndKeepsImages(t *testing.T) {
	raw := []byte(`{
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": ""}]},
			{"role": "user", "content": [
				{"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": "AAAA"}},
				{"type": "text", "text": "describe it"}
			]}
		]
	}`)

	out := ConvertClaudeRequestToGemini("gemini-test", raw, true)
	if !gjson.ValidBytes(out) {
		t.Fatalf("invalid json: %s", out)
	}
	contents := gjson.GetBytes(out, "contents").Array()
	if len(contents) != 1 {
		t.Fatalf("contents len = %d, want 1", len(contents))
	}
	parts := contents[0].Get("parts").Array()
	if len(parts) != 2 {
		t.Fatalf("parts len = %d, want 2", len(parts))
	}
	if got := parts[0].Get("inlineData.mimeType").String(); got != "image/png" {
		t.Fatalf("image mimeType = %q, want image/png", got)
	}
	if got := parts[1].Get("text").String(); got != "describe it" {
		t.Fatalf("text = %q, want describe it", got)
	}
}

func TestConvertClaudeRequestToGemini_InlineSystemBecomesUserInOrder(t *testing.T) {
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

	out := ConvertClaudeRequestToGemini("gemini-test", raw, false)
	contents := gjson.GetBytes(out, "contents").Array()
	wantRoles := []string{"user", "user", "user", "user", "user", "model", "user"}
	wantTexts := []string{"leading-1", "leading-2", "user-1", "mid-1", "mid-2", "assistant-1", "trailing-1"}
	if len(contents) != len(wantRoles) {
		t.Fatalf("contents len = %d, want %d: %s", len(contents), len(wantRoles), out)
	}
	for i, item := range contents {
		if got := item.Get("role").String(); got == "system" || got != wantRoles[i] {
			t.Fatalf("contents[%d].role = %q, want %q (never system): %s", i, got, wantRoles[i], out)
		}
		if got := item.Get("parts.0.text").String(); got != wantTexts[i] {
			t.Fatalf("contents[%d].parts[0].text = %q, want %q: %s", i, got, wantTexts[i], out)
		}
	}
}
