package executor

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

func BenchmarkParseOpenAIStreamUsageDeltaStream(b *testing.B) {
	deltas := make([][]byte, 200)
	for i := range deltas {
		deltas[i] = []byte(`data: {"id":"chatcmpl-123","object":"chat.completion.chunk","created":1730000000,"model":"gpt-5","choices":[{"index":0,"delta":{"content":"hello token chunk "},"finish_reason":null}]}`)
	}
	finalChunk := []byte(`data: {"id":"chatcmpl-123","object":"chat.completion.chunk","created":1730000000,"model":"gpt-5","choices":[],"usage":{"prompt_tokens":1200,"completion_tokens":350,"total_tokens":1550,"prompt_tokens_details":{"cached_tokens":400}}}`)

	b.ReportAllocs()
	b.ResetTimer()
	var totalTokens int64
	for i := 0; i < b.N; i++ {
		for _, chunk := range deltas {
			if d, ok := parseOpenAIStreamUsage(chunk); ok {
				totalTokens += d.TotalTokens
			}
		}
		d, ok := parseOpenAIStreamUsage(finalChunk)
		if !ok || d.TotalTokens != 1550 {
			b.Fatalf("unexpected final usage: %+v ok=%v", d, ok)
		}
		totalTokens += d.TotalTokens
	}
	if totalTokens == 0 {
		b.Fatal("benchmark work eliminated")
	}
}

func TestCloakASCIIFastPathMatchesRegexSemantics(t *testing.T) {
	words := []string{"Claude", "claude", "ClaudeCode", "CursorIDE"}
	matcher := buildSensitiveWordMatcher(words)
	if matcher == nil || !matcher.asciiFast {
		t.Fatalf("expected asciiFast matcher, got %+v", matcher)
	}
	if matcher.regex != nil {
		t.Fatal("asciiFast matcher must not compile unused regexp")
	}
	// Deduplicated lowercase entries for 'c': claudecode, cursoride, claude (3, not 4).
	if got := len(matcher.byFirst['c']); got != 3 {
		t.Fatalf("byFirst['c'] len = %d (%v), want 3 deduplicated entries", got, matcher.byFirst['c'])
	}
	refRe := regexp.MustCompile(`(?i)ClaudeCode|CursorIDE|Claude`)
	cases := []string{
		"plain text without hits",
		"Using claudecode and CLAUDE with cursoride!",
		"nested ClaudeCodeClaude overlap check",
		"中文与 ClaudeCode 混合文本",
	}
	for _, tc := range cases {
		got := matcher.obfuscateText(tc)
		want := refRe.ReplaceAllStringFunc(tc, obfuscateWord)
		if got != want {
			t.Fatalf("obfuscateText(%q) = %q, want %q", tc, got, want)
		}
	}

	// Non-ASCII sensitive word must cleanly fall back to regex path.
	unicodeMatcher := buildSensitiveWordMatcher([]string{"测试词", "Claude"})
	if unicodeMatcher == nil || unicodeMatcher.asciiFast || unicodeMatcher.regex == nil {
		t.Fatalf("expected non-ascii matcher fallback, got %+v", unicodeMatcher)
	}
	if got, want := unicodeMatcher.obfuscateText("这是测试词和Claude"), unicodeMatcher.regex.ReplaceAllStringFunc("这是测试词和Claude", obfuscateWord); got != want {
		t.Fatalf("unicode obfuscateText = %q, want %q", got, want)
	}
}

func TestObfuscateMessagesPreservesHTMLCharacters(t *testing.T) {
	matcher := buildSensitiveWordMatcher([]string{"ClaudeCode"})
	payload := []byte(`{"system":"Use ClaudeCode & <tag>","messages":[{"role":"user","content":"Check <script>alert(1)</script> & ClaudeCode > 0"},{"role":"assistant","content":[{"type":"text","text":"Reply <b>ClaudeCode</b> & a < b"}]}]}`)

	out := obfuscateSensitiveWords(payload, matcher)
	for _, escaped := range []string{`\u003c`, `\u003e`, `\u0026`} {
		if bytes.Contains(out, []byte(escaped)) {
			t.Fatalf("obfuscated JSON unexpectedly HTML-escaped characters (%s): %s", escaped, string(out))
		}
	}
	if !bytes.Contains(out, []byte(`<script>alert(1)</script> & C`+zeroWidthSpace+`laudeCode > 0`)) {
		t.Fatalf("string message missing expected obfuscated literal content: %s", string(out))
	}
	if !bytes.Contains(out, []byte(`<b>C`+zeroWidthSpace+`laudeCode</b> & a < b`)) {
		t.Fatalf("block message missing expected obfuscated literal content: %s", string(out))
	}
	var parsed map[string]any
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("obfuscated output is not valid JSON: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), zeroWidthSpace) {
		t.Fatal("expected zero-width space obfuscation in output")
	}

	// Verify appendJSONStringNoEscape matches encoding/json with SetEscapeHTML(false) byte-for-byte.
	samples := []string{
		`plain <script> & "quotes" \ backslash`,
		"controls:\x00\x08\x0c\n\r\t\x1f",
		"unicode: 中文 🚀 \u2028 \u2029",
		string([]byte{'b', 'a', 'd', 0xff, 'x'}),
	}
	for _, s := range samples {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(s); err != nil {
			t.Fatalf("json.Encoder.Encode(%q): %v", s, err)
		}
		want := bytes.TrimSuffix(buf.Bytes(), []byte{'\n'})
		got := appendJSONStringNoEscape(nil, s)
		if !bytes.Equal(got, want) {
			t.Fatalf("appendJSONStringNoEscape(%q) = %s, want %s", s, got, want)
		}
	}
}

func TestParseOpenAIStreamUsageHandlesUnicodeEscapedKey(t *testing.T) {
	line := []byte(`data: {"\u0075sage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`)
	detail, ok := parseOpenAIStreamUsage(line)
	if !ok || detail.TotalTokens != 15 {
		t.Fatalf("parseOpenAIStreamUsage unicode escape = %+v ok=%v, want total=15", detail, ok)
	}
}

func BenchmarkCloakBuildAndObfuscateLongHistory(b *testing.B) {
	words := []string{
		"Anthropic", "ClaudeCode", "CursorIDE", "Windsurf", "Antigravity",
		"OpenCode", "ClineAgent", "RooCode", "ContinueDev", "AiderCLI",
		"CopilotChat", "AugmentCode", "KiroAgent", "TraeIDE", "DevinAI",
		"Codeium", "Tabnine", "Sourcegraph", "Supermaven", "ZedEditor",
	}

	msgs := make([]map[string]any, 0, 80)
	for i := 0; i < 80; i++ {
		msgs = append(msgs, map[string]any{
			"role":    "user",
			"content": "Please inspect this long repository diff from CursorIDE and ClaudeCode while keeping latency low and avoiding regressions across 50 files.",
		})
	}
	payload, err := json.Marshal(map[string]any{
		"model":    "claude-sonnet-4-6",
		"system":   []map[string]any{{"type": "text", "text": "You are running inside Anthropic ClaudeCode."}},
		"messages": msgs,
	})
	if err != nil {
		b.Fatalf("marshal payload: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		matcher := buildSensitiveWordMatcher(words)
		out := obfuscateSensitiveWords(payload, matcher)
		if len(out) <= len(payload) || !bytes.Contains(out, []byte(zeroWidthSpace)) {
			b.Fatalf("expected obfuscated output, got len=%d vs %d", len(out), len(payload))
		}
	}
}
