package executor

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	_ "github.com/router-for-me/CLIProxyAPI/v6/internal/translator"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	"github.com/tidwall/gjson"
)

const (
	testAudioData  = "SUQzBAAAAAAAI1RTU0U="
	testCodexAudio = `{"type":"input_audio","audio_url":"data:audio/mpeg;base64,` + testAudioData + `"}`
	testSDKAudio   = `{"type":"input_audio","input_audio":{"data":"` + testAudioData + `","format":"mp3"}}`
)

func responsesAudioRequest(part string) string {
	return `{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"listen"},` + part + `]}]}`
}

// audioClientRequests are one recording as each kind of client sends it. A
// client in front of the gateway may translate Codex's request to Chat
// Completions first; both ways were refused until 2026-12-31.
var audioClientRequests = []struct{ name, from, payload string }{
	{"codex", "openai-response", responsesAudioRequest(testCodexAudio)},
	{"openai sdk responses", "openai-response", responsesAudioRequest(testSDKAudio)},
	{"chat completions", "openai", `{"model":"gpt-6.3-astra","messages":[{"role":"user","content":[{"type":"text","text":"listen"},` + testSDKAudio + `]}]}`},
	{"gemini", "gemini", `{"contents":[{"role":"user","parts":[{"text":"listen"},{"inlineData":{"mimeType":"audio/mp3","data":"` + testAudioData + `"}}]}]}`},
}

func checkUpstreamAudio(t *testing.T, body []byte) {
	t.Helper()
	content := gjson.GetBytes(body, "input.0.content")
	if got := content.Get("1").Raw; got != testCodexAudio {
		t.Errorf("upstream got the recording as %s\nwant %s\nbody %s", got, testCodexAudio, body)
	}
	if got := content.Get("0.text").String(); got != "listen" {
		t.Errorf("upstream got the text %q, want listen", got)
	}
}

func TestCodexUpstreamHearsAudioOverHTTP(t *testing.T) {
	for _, tc := range audioClientRequests {
		for _, stream := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/stream=%t", tc.name, stream), func(t *testing.T) {
				env := newCodexExecEnv(t, nil)
				if _, err := env.Do(t, codexCall{Auth: codexOAuthAuth(), From: tc.from, Payload: tc.payload, Stream: stream}); err != nil {
					t.Fatal(err)
				}
				calls := env.Upstream.Calls()
				if len(calls) != 1 {
					t.Fatalf("upstream asked %d times, want once", len(calls))
				}
				checkUpstreamAudio(t, calls[0].Plain(t))
			})
		}
	}
	t.Run("compact", func(t *testing.T) {
		env := newCodexExecEnv(t, nil)
		_, _ = env.Do(t, codexCall{Auth: codexOAuthAuth(), From: "openai-response", Payload: responsesAudioRequest(testSDKAudio), Alt: "responses/compact"})
		calls := env.Upstream.Calls()
		if len(calls) != 1 {
			t.Fatalf("upstream asked %d times, want once", len(calls))
		}
		checkUpstreamAudio(t, calls[0].Plain(t))
	})
}

// The websocket transport forwards a stream's body without translating it.
func TestCodexUpstreamHearsAudioOverWebsocket(t *testing.T) {
	for _, tc := range audioClientRequests[:2] {
		for _, stream := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/stream=%t", tc.name, stream), func(t *testing.T) {
				captured := make(chan []byte, 1)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
					if err != nil {
						return
					}
					defer conn.Close()
					_, body, err := conn.ReadMessage()
					if err != nil {
						return
					}
					captured <- body
					_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"resp_audio","object":"response","status":"completed","output":[]}}`))
				}))
				defer server.Close()
				auth := codexOAuthAuth()
				auth.Attributes = map[string]string{"base_url": server.URL}
				executor := NewCodexWebsocketsExecutor(&config.Config{})
				req := cliproxyexecutor.Request{Model: "gpt-6.3-astra", Payload: []byte(tc.payload)}
				opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse, Stream: stream}
				if stream {
					result, err := executor.ExecuteStream(context.Background(), auth, req, opts)
					if err != nil {
						t.Fatal(err)
					}
					for chunk := range result.Chunks {
						if chunk.Err != nil {
							t.Fatal(chunk.Err)
						}
					}
				} else if _, err := executor.Execute(context.Background(), auth, req, opts); err != nil {
					t.Fatal(err)
				}
				checkUpstreamAudio(t, <-captured)
			})
		}
	}
}

func TestNormalizeCodexInputAudio(t *testing.T) {
	// Codex's own requests, and those without audio, must not be touched: the
	// upstream's prompt cache is keyed on their bytes.
	for _, body := range []string{
		`{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"about \"input_audio\""}]}]}`,
		` { "input" : [ {"role":"user","content":[ ` + testCodexAudio + ` ]} ] }`,
		`{"input":[{"role":"user","content":[{"type":"input_audio","file_id":"file_1"}]}]}`,
		// Nothing in it to convert: the upstream says what is wrong with it.
		`{"input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"","format":"mp3"}}]}]}`,
		`{"input":"input_audio"}`,
		`{"input":"\"input_audio\""}`,
	} {
		if got := normalizeCodexInputAudio([]byte(body)); string(got) != body {
			t.Errorf("changed\n%s\nto\n%s", body, got)
		}
	}

	body := []byte(`{"model":"m","input":[{"role":"user","content":[{"type":"input_text","text":"a"},` + testSDKAudio + `,{"type":"input_text","text":"b"}],"n":9007199254740993},` +
		`{"type":"function_call_output","call_id":"c","output":[` + testSDKAudio + `]},{"type":"function_call_output","call_id":"d","output":"text"}],"store":false}`)
	want := strings.ReplaceAll(string(body), testSDKAudio, testCodexAudio)
	got := normalizeCodexInputAudio(bytes.Clone(body))
	for _, path := range []string{"model", "store", "input.0.content", "input.0.n", "input.1.output", "input.1.call_id", "input.2.output", "input.#"} {
		if g, w := gjson.GetBytes(got, path).Raw, gjson.Get(want, path).Raw; g != w {
			t.Errorf("%s = %s, want %s", path, g, w)
		}
	}
	if twice := normalizeCodexInputAudio(got); !bytes.Equal(twice, got) {
		t.Errorf("a second pass changed %s\nto %s", got, twice)
	}
}
