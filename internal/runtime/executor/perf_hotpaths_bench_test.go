package executor

import (
	"bytes"
	"encoding/json"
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
	words := []string{"Claude", "ClaudeCode", "CursorIDE"}
	matcher := buildSensitiveWordMatcher(words)
	if matcher == nil || !matcher.asciiFast {
		t.Fatalf("expected asciiFast matcher, got %+v", matcher)
	}
	cases := []string{
		"plain text without hits",
		"Using claudecode and CLAUDE with cursoride!",
		"nested ClaudeCodeClaude overlap check",
		"中文与 ClaudeCode 混合文本",
	}
	for _, tc := range cases {
		got := matcher.obfuscateText(tc)
		want := matcher.regex.ReplaceAllStringFunc(tc, obfuscateWord)
		if got != want {
			t.Fatalf("obfuscateText(%q) = %q, want %q", tc, got, want)
		}
	}

	// Non-ASCII sensitive word must cleanly fall back to regex path.
	unicodeMatcher := buildSensitiveWordMatcher([]string{"测试词", "Claude"})
	if unicodeMatcher == nil || unicodeMatcher.asciiFast {
		t.Fatalf("expected non-ascii matcher fallback, got %+v", unicodeMatcher)
	}
	if got, want := unicodeMatcher.obfuscateText("这是测试词和Claude"), unicodeMatcher.regex.ReplaceAllStringFunc("这是测试词和Claude", obfuscateWord); got != want {
		t.Fatalf("unicode obfuscateText = %q, want %q", got, want)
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
