package executor

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"math/rand"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
)

// A coding conversation with screenshots is tens of megabytes, sent whole with
// every turn. Each look for a member of it used to walk all of it one byte at a
// time and most copied what they found; with some eighty looks, a turn of 57 MB
// spent seven seconds in the relay before anything went upstream (2026-12-30).
//
// The limits below are far above what a turn costs now and far below what it
// cost then. A change that trips them asks the whole conversation a question
// more than once: read it with sdk/jsonview once, or look at the small members
// only.
const (
	// largeConversationPasses is the time a turn may take, counted in passes
	// that read the request one byte at a time on the same machine. It was 60 to
	// 100; it is about 3.
	largeConversationPasses = 20
	// largeConversationCopies is how many times the size of the request a turn
	// may allocate. It was 25 to 45; it is about 5.
	largeConversationCopies = 10
)

func TestALargeConversationIsNotReadOverAndOver(t *testing.T) {
	if testing.Short() {
		t.Skip("sends 10 MB conversations")
	}
	rng := rand.New(rand.NewSource(1))
	screenshot := func() string {
		raw := make([]byte, 210<<10)
		rng.Read(raw)
		return base64.StdEncoding.EncodeToString(raw)
	}
	const screenshots = 36
	chat := []string{`{"role":"system","content":"You are a coding agent."}`}
	responses := []string{`{"type":"message","role":"developer","content":[{"type":"input_text","text":"You are a coding agent."}]}`}
	for i := range screenshots {
		shot := screenshot()
		chat = append(chat,
			fmt.Sprintf(`{"role":"assistant","content":"step %d"}`, i),
			fmt.Sprintf(`{"role":"user","content":[{"type":"text","text":"look at %d"},{"type":"image_url","image_url":{"url":"data:image/png;base64,%s"}}]}`, i, shot))
		responses = append(responses,
			fmt.Sprintf(`{"type":"function_call","name":"view_image","call_id":"call_%d","arguments":"{}"}`, i),
			fmt.Sprintf(`{"type":"function_call_output","call_id":"call_%d","output":[{"type":"input_image","image_url":"data:image/png;base64,%s"}]}`, i, shot))
	}
	conversations := map[string]struct {
		body  func(items []string) []byte
		items []string
		next  []string
	}{
		"openai": {
			body: func(items []string) []byte {
				return []byte(`{"model":"gpt-5.4","stream":true,"messages":[` + strings.Join(items, ",") + `],"tools":` + incChatTools + `}`)
			},
			items: chat,
			next:  []string{`{"role":"assistant","content":"Checking."}`, `{"role":"user","content":"next"}`},
		},
		"openai-response": {
			body: func(items []string) []byte {
				return []byte(`{"model":"gpt-5.4","instructions":"You are Codex.","input":[` + strings.Join(items, ",") + `],"tools":[],"reasoning":{"effort":"high"},"store":false,"stream":true,"prompt_cache_key":"large"}`)
			},
			items: responses,
			next:  []string{`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Checking."}]}`, `{"type":"message","role":"user","content":[{"type":"input_text","text":"next"}]}`},
		},
	}
	for name, conversation := range conversations {
		t.Run(name, func(t *testing.T) {
			upstream := newIncUpstream(t, []string{incReplyText1})
			upstream.announce, upstream.readLimit = "268435456", 268435456
			exec, _ := newIncExecutor(t, config.CodexUpstreamIncrementalConfig{Mode: "on", MaxFirstRequestMB: 250})
			auth := upstream.auth()
			format := sdktranslator.FromString(name)
			items := conversation.items
			// The best of a few turns: other tests and the garbage collector
			// can only make one slower.
			best, least := time.Hour, uint64(1)<<62
			var size int
			for turn := range 5 {
				payload := conversation.body(items)
				size = len(payload)
				original := bytes.Clone(payload)
				var before, after runtime.MemStats
				runtime.GC()
				runtime.ReadMemStats(&before)
				start := time.Now()
				stream, err := exec.ExecuteStream(incCtx(), auth, cliproxyexecutor.Request{Model: "gpt-5.4", Payload: payload, Format: format}, cliproxyexecutor.Options{SourceFormat: format, Stream: true, OriginalRequest: payload})
				if err != nil {
					t.Fatal(err)
				}
				for chunk := range stream.Chunks {
					if chunk.Err != nil {
						t.Fatal(chunk.Err)
					}
				}
				took := time.Since(start)
				runtime.ReadMemStats(&after)
				if !bytes.Equal(payload, original) {
					t.Fatal("the request was modified; its memory is shared by everything read from it")
				}
				sent := upstream.websocketMessages()
				if turn > 0 {
					if last := sent[len(sent)-1].raw; len(last) > 64<<10 {
						t.Fatalf("turn %d sent %d bytes upstream", turn, len(last))
					}
					best, least = min(best, took), min(least, after.TotalAlloc-before.TotalAlloc)
				}
				items = append(items, conversation.next...)
			}
			pass := bytewisePass(conversation.body(items))
			passes, copies := float64(best)/float64(pass), float64(least)/float64(size)
			t.Logf("%.1f MB: %v, %.1f passes of %v; allocated %.1f times its size", float64(size)/1e6, best.Round(time.Millisecond), passes, pass.Round(time.Millisecond), copies)
			if passes > largeConversationPasses {
				t.Errorf("a turn took as long as reading the request %.0f times, limit %d", passes, largeConversationPasses)
			}
			if copies > largeConversationCopies {
				t.Errorf("a turn allocated %.0f times the size of the request, limit %d", copies, largeConversationCopies)
			}
		})
	}
}

// bytewisePass is the time it takes to look at every byte of body once.
func bytewisePass(body []byte) time.Duration {
	best := time.Hour
	for range 5 {
		start, quotes := time.Now(), 0
		for i := 0; i < len(body); i++ {
			if body[i] == '"' || body[i] == '\\' {
				quotes++
			}
		}
		runtime.KeepAlive(quotes)
		best = min(best, time.Since(start))
	}
	return best
}
