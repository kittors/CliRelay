package executor

import (
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/usage"
)

// What a request's prompt was billed as: input outside the cache, cache reads
// and writes. Upstreams name these differently; each must end up the same.
type promptSplit struct {
	input    int64
	read     int64
	write    int64
	included bool
	reported bool
}

func promptSplitOf(detail usage.Detail) promptSplit {
	return promptSplit{
		input:    detail.InputTokens,
		read:     detail.CacheReadTokens,
		write:    detail.CacheWriteTokens,
		included: detail.CacheReadIncludedInInput,
		reported: detail.CacheReported,
	}
}

func TestOpenAIUsageReadsEveryUpstreamsCacheCounters(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want promptSplit
	}{
		{
			// prompt_tokens = hit + miss.
			name: "deepseek",
			body: `{"usage":{"prompt_tokens":1000,"completion_tokens":5,"total_tokens":1005,"prompt_cache_hit_tokens":700,"prompt_cache_miss_tokens":300}}`,
			want: promptSplit{input: 1000, read: 700, included: true, reported: true},
		},
		{
			name: "kimi",
			body: `{"usage":{"prompt_tokens":1000,"completion_tokens":5,"total_tokens":1005,"cached_tokens":600}}`,
			want: promptSplit{input: 1000, read: 600, included: true, reported: true},
		},
		{
			// prompt_tokens counts the writes too; they come out of the input.
			name: "openrouter with cache writes",
			body: `{"usage":{"prompt_tokens":1000,"completion_tokens":5,"total_tokens":1005,"prompt_tokens_details":{"cached_tokens":300,"cache_write_tokens":500}}}`,
			want: promptSplit{input: 500, read: 300, write: 500, included: true, reported: true},
		},
		{
			// A relay passing on Anthropic's names with Anthropic's counts:
			// prompt_tokens is only what was neither read nor written.
			name: "anthropic names, anthropic counts",
			body: `{"usage":{"prompt_tokens":20,"completion_tokens":5,"total_tokens":25,"cache_read_input_tokens":9000,"cache_creation_input_tokens":1000}}`,
			want: promptSplit{input: 20, read: 9000, write: 1000, reported: true},
		},
		{
			// The same names on a relay that counts the whole prompt.
			name: "anthropic names, whole prompt",
			body: `{"usage":{"prompt_tokens":10020,"completion_tokens":5,"total_tokens":10025,"cache_read_input_tokens":9000,"cache_creation_input_tokens":1000}}`,
			want: promptSplit{input: 9020, read: 9000, write: 1000, included: true, reported: true},
		},
		{
			// Anthropic's names inside OpenAI's details object, with OpenAI's
			// own counter there but zero.
			name: "anthropic names in the details",
			body: `{"usage":{"prompt_tokens":3000,"completion_tokens":5,"total_tokens":3005,"prompt_tokens_details":{"cached_tokens":0,"cache_creation_input_tokens":2000}}}`,
			want: promptSplit{input: 1000, write: 2000, included: true, reported: true},
		},
		{
			name: "openai's own counter wins",
			body: `{"usage":{"prompt_tokens":1000,"completion_tokens":5,"total_tokens":1005,"prompt_tokens_details":{"cached_tokens":400},"prompt_cache_hit_tokens":700}}`,
			want: promptSplit{input: 1000, read: 400, included: true, reported: true},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := promptSplitOf(parseOpenAIUsage([]byte(tc.body))); got != tc.want {
				t.Fatalf("parsed %+v, want %+v", got, tc.want)
			}
			stream, ok := parseOpenAIStreamUsage([]byte("data: " + tc.body))
			if !ok {
				t.Fatal("stream parser rejected the usage chunk")
			}
			if got := promptSplitOf(stream); got != tc.want {
				t.Fatalf("stream parsed %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestClaudeUsageTotalIncludesCacheReadsAndWrites(t *testing.T) {
	detail := parseClaudeUsage([]byte(`{"usage":{"input_tokens":2,"cache_read_input_tokens":87689,"cache_creation_input_tokens":7812,"output_tokens":5634}}`))
	if detail.TotalTokens != 101137 {
		t.Fatalf("total tokens = %d, want 101137", detail.TotalTokens)
	}
}

func TestClaudeUsageSplitsCacheWritesByLifetime(t *testing.T) {
	detail := parseClaudeUsage([]byte(`{"usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":0,"cache_creation_input_tokens":1000,"cache_creation":{"ephemeral_5m_input_tokens":400,"ephemeral_1h_input_tokens":600}}}`))
	if detail.CacheWriteTokens != 1000 || detail.CacheWrite1hTokens != 600 {
		t.Fatalf("writes = %d, one-hour = %d; want 1000 and 600", detail.CacheWriteTokens, detail.CacheWrite1hTokens)
	}

	onlySplit := parseClaudeUsage([]byte(`{"usage":{"input_tokens":10,"output_tokens":5,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":800}}}`))
	if onlySplit.CacheWriteTokens != 800 || onlySplit.CacheWrite1hTokens != 800 || !onlySplit.CacheReported {
		t.Fatalf("split alone = %+v, want 800 one-hour writes", onlySplit)
	}
	if onlySplit.TotalTokens != 815 {
		t.Fatalf("total tokens with split writes alone = %d, want 815", onlySplit.TotalTokens)
	}
}

func TestClaudeStreamUsageTakesThePromptFromMessageStart(t *testing.T) {
	start := `data: {"type":"message_start","message":{"id":"msg_1","usage":{"input_tokens":36,"output_tokens":1,"cache_read_input_tokens":5000,"cache_creation_input_tokens":1000,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":1000}}}}`
	for _, tc := range []struct {
		name  string
		delta string
	}{
		// Bedrock and some relays: the final event has the output alone.
		{name: "output only", delta: `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":145}}`},
		// Anthropic repeats the counts, without the split.
		{name: "cumulative counts", delta: `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":36,"cache_read_input_tokens":5000,"cache_creation_input_tokens":1000,"output_tokens":145}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := &claudeStreamUsage{}
			if _, ok := stream.observe([]byte(start)); ok {
				t.Fatal("message_start produced a usage record; the reporter would keep it and lose the output count")
			}
			detail, ok := stream.observe([]byte(tc.delta))
			if !ok {
				t.Fatal("message_delta produced no usage record")
			}
			want := usage.Detail{
				InputTokens: 36, OutputTokens: 145, TotalTokens: 6181,
				CacheReadTokens: 5000, CacheWriteTokens: 1000, CacheWrite1hTokens: 1000, CachedTokens: 5000,
				CacheReported: true,
			}
			if detail != want {
				t.Fatalf("usage = %+v, want %+v", detail, want)
			}
		})
	}
}

func TestClaudeUsageDoesNotDoubleCount5mAnd1hWritesOrOpenAICachedTotals(t *testing.T) {
	// Non-streaming Claude payload with both aggregate cache_creation_input_tokens and 5m+1h split.
	detail := parseClaudeUsage([]byte(`{"usage":{"input_tokens":20,"output_tokens":70,"cache_read_input_tokens":2400,"cache_creation_input_tokens":600,"cache_creation":{"ephemeral_5m_input_tokens":250,"ephemeral_1h_input_tokens":350}}}`))
	if detail.CacheWriteTokens != 600 || detail.CacheWrite1hTokens != 350 || detail.TotalTokens != 3090 {
		t.Fatalf("non-stream mixed 5m+1h = %+v, want writes=600 1h=350 total=3090", detail)
	}

	// Streaming payload where message_start splits 5m+1h without top-level cache_creation_input_tokens,
	// followed by a Bedrock-style output-only message_delta and then a cumulative message_delta.
	stream := &claudeStreamUsage{}
	if _, ok := stream.observe([]byte(`data: {"type":"message_start","message":{"usage":{"input_tokens":20,"output_tokens":1,"cache_read_input_tokens":2400,"cache_creation":{"ephemeral_5m_input_tokens":250,"ephemeral_1h_input_tokens":350}}}}`)); ok {
		t.Fatal("message_start must not emit usage")
	}
	mid, ok := stream.observe([]byte(`data: {"type":"message_delta","usage":{"output_tokens":22}}`))
	if !ok || mid.TotalTokens != 3042 || mid.CacheWriteTokens != 600 || mid.CacheWrite1hTokens != 350 {
		t.Fatalf("mid delta = %+v (ok=%t), want total=3042 writes=600 1h=350", mid, ok)
	}
	final, ok := stream.observe([]byte(`data: {"type":"message_delta","usage":{"input_tokens":20,"cache_read_input_tokens":2400,"cache_creation_input_tokens":600,"output_tokens":70}}`))
	if !ok || final.TotalTokens != 3090 || final.CacheWriteTokens != 600 || final.CacheWrite1hTokens != 350 {
		t.Fatalf("final delta = %+v (ok=%t), want total=3090 writes=600 1h=350", final, ok)
	}

	// OpenAI-format payload where prompt_tokens already includes cached tokens must keep total_tokens=3200.
	openAI := parseOpenAIUsage([]byte(`{"usage":{"prompt_tokens":3100,"completion_tokens":100,"total_tokens":3200,"prompt_tokens_details":{"cached_tokens":2800}}}`))
	if openAI.TotalTokens != 3200 {
		t.Fatalf("openai total_tokens = %d, want 3200 (must not double-count cache)", openAI.TotalTokens)
	}
}
