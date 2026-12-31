package translator_test

import (
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/translator/common"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/translator/translator"
	"github.com/tidwall/gjson"
)

// The request bodies a client sends one recording in, by source format. part is
// the content part; gemini wraps it differently, so it takes the MIME type.
func chatAudio(role, part string) string {
	return `{"model":"m","messages":[{"role":"user","content":"hi"},{"role":"` + role + `","content":[{"type":"text","text":"listen"},` + part + `]}]}`
}

func responsesAudio(part string) string {
	return `{"model":"m","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"listen"},` + part + `]}]}`
}

func geminiAudio(role, mime string) string {
	return `{"contents":[{"role":"` + role + `","parts":[{"text":"listen"},{"inlineData":{"mimeType":"` + mime + `","data":"` + testAttAudioB64 + `"}}]}]}`
}

const (
	chatShapeWAV   = `{"type":"input_audio","input_audio":{"data":"` + testAttAudioB64 + `","format":"wav"}}`
	codexShapeMP3  = `{"type":"input_audio","audio_url":"data:audio/mpeg;base64,` + testAttAudioB64 + `"}`
	codexShapeFile = `{"type":"input_audio","file_id":"file_clip"}`
	codexShapeHTTP = `{"type":"input_audio","audio_url":"https://example.com/a.mp3"}`
)

func chatShape(format string) string {
	return `{"type":"input_audio","input_audio":{"data":"` + testAttAudioB64 + `","format":"` + format + `"}}`
}

// TestAudioReachesTargetsThatHearIt sends a recording in each shape clients
// write it in to each upstream that takes audio. What arrives has to be the
// target's own audio part, next to the text it came with.
func TestAudioReachesTargetsThatHearIt(t *testing.T) {
	codexURL := func(mime string) string {
		return `{"type":"input_audio","audio_url":"data:` + mime + `;base64,` + testAttAudioB64 + `"}`
	}
	cases := []struct {
		name, from, to, payload string
		path, want              string // where the part arrives, and its JSON
	}{
		// Chat -> Codex: every format token, named as Codex names the type.
		{"chat wav", "openai", "codex", chatAudio("user", chatShape("wav")), "input.1.content.1", codexURL("audio/wav")},
		{"chat mp3", "openai", "codex", chatAudio("user", chatShape("mp3")), "input.1.content.1", codexURL("audio/mpeg")},
		{"chat m4a", "openai", "codex", chatAudio("user", chatShape("m4a")), "input.1.content.1", codexURL("audio/mp4")},
		{"chat mp4", "openai", "codex", chatAudio("user", chatShape("mp4")), "input.1.content.1", codexURL("audio/mp4")},
		{"chat webm", "openai", "codex", chatAudio("user", chatShape("webm")), "input.1.content.1", codexURL("audio/webm")},
		{"chat ogg", "openai", "codex", chatAudio("user", chatShape("OGG")), "input.1.content.1", codexURL("audio/ogg")},
		{"chat flac", "openai", "codex", chatAudio("user", chatShape("flac")), "input.1.content.1", codexURL("audio/flac")},
		{"chat data is a data URL", "openai", "codex", chatAudio("user", `{"type":"input_audio","input_audio":{"data":"data:audio/x-wav;base64,`+testAttAudioB64+`"}}`), "input.1.content.1", codexURL("audio/wav")},
		{"chat data URL without a type", "openai", "codex", chatAudio("user", `{"type":"input_audio","input_audio":{"data":"data:;base64,`+testAttAudioB64+`","format":"mp3"}}`), "input.1.content.1", codexURL("audio/mpeg")},
		{"chat in codex's own shape", "openai", "codex", chatAudio("user", codexShapeMP3), "input.1.content.1", codexURL("audio/mpeg")},
		{"chat file_id", "openai", "codex", chatAudio("user", codexShapeFile), "input.1.content.1", codexShapeFile},
		// Responses -> Codex: Codex's own shape goes through as it came.
		{"responses audio_url", "openai-response", "codex", responsesAudio(codexShapeMP3), "input.0.content.1", codexShapeMP3},
		{"responses file_id", "openai-response", "codex", responsesAudio(codexShapeFile), "input.0.content.1", codexShapeFile},
		// Gemini -> Codex.
		{"gemini wav", "gemini", "codex", geminiAudio("user", "audio/wav"), "input.0.content.1", codexURL("audio/wav")},
		{"gemini mp3", "gemini", "codex", geminiAudio("user", "audio/mp3"), "input.0.content.1", codexURL("audio/mpeg")},
		{"gemini ogg with parameters", "gemini", "codex", geminiAudio("user", "audio/ogg; codecs=opus"), "input.0.content.1", codexURL("audio/ogg")},
		// Codex's shape -> the other upstreams that hear audio.
		{"audio_url to chat", "openai-response", "openai", responsesAudio(codexShapeMP3), "messages.0.content.1", chatShape("mp3")},
		{"audio_url m4a to chat", "openai-response", "openai", responsesAudio(codexURL("audio/x-m4a")), "messages.0.content.1", chatShape("m4a")},
		{"audio_url to gemini", "openai-response", "gemini", responsesAudio(codexShapeMP3), "contents.0.parts.1.inline_data", `{"mime_type":"audio/mp3","data":"` + testAttAudioB64 + `"}`},
		{"audio_url to gemini-cli", "openai-response", "gemini-cli", responsesAudio(codexShapeMP3), "request.contents.0.parts.1.inline_data", `{"mime_type":"audio/mp3","data":"` + testAttAudioB64 + `"}`},
		{"audio_url to antigravity", "openai-response", "antigravity", responsesAudio(codexShapeMP3), "request.contents.0.parts.1.inline_data", `{"mime_type":"audio/mp3","data":"` + testAttAudioB64 + `"}`},
		{"chat to gemini", "openai", "gemini", chatAudio("user", chatShapeWAV), "contents.1.parts.1.inlineData", `{"mime_type":"audio/wav","data":"` + testAttAudioB64 + `"}`},
		{"chat to gemini-cli", "openai", "gemini-cli", chatAudio("user", chatShapeWAV), "request.contents.1.parts.1.inlineData", `{"mime_type":"audio/wav","data":"` + testAttAudioB64 + `"}`},
		{"chat to antigravity", "openai", "antigravity", chatAudio("user", chatShapeWAV), "request.contents.1.parts.1.inlineData", `{"mimeType":"audio/wav","data":"` + testAttAudioB64 + `"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, stream := range []bool{true, false} {
				if err := common.ValidateRequestAttachments(tc.from, tc.to, []byte(tc.payload)); err != nil {
					t.Fatalf("refused: %v", err)
				}
				out := translator.Request(tc.from, tc.to, "m", []byte(tc.payload), stream)
				if !gjson.ValidBytes(out) {
					t.Fatalf("stream=%t: invalid JSON: %s", stream, out)
				}
				if got := gjson.GetBytes(out, tc.path).Raw; got != tc.want {
					t.Fatalf("stream=%t: %s = %s\nwant %s\nbody %s", stream, tc.path, got, tc.want, out)
				}
				if !strings.Contains(string(out), `"listen"`) {
					t.Fatalf("the text beside the recording was lost: %s", out)
				}
			}
		})
	}
}

// TestAudioRefusedWhereItCannotGo keeps the other half honest: a recording that
// cannot reach the model is refused, never dropped, and the refusal says that
// the gateway made it.
func TestAudioRefusedWhereItCannotGo(t *testing.T) {
	cases := []struct {
		name, from, to, payload string
		want                    []string
	}{
		{"chat to claude", "openai", "claude", chatAudio("user", chatShapeWAV), []string{`"input_audio" in message 2`, "(claude)"}},
		{"responses to claude", "openai-response", "claude", responsesAudio(codexShapeMP3), []string{`"input_audio" in message 1`, "(claude)"}},
		{"chat to grok", "openai", common.AttachmentTargetXAI, chatAudio("user", chatShapeWAV), []string{`"input_audio" in message 2`, "(xai)"}},
		{"responses to grok", "openai-response", common.AttachmentTargetXAI, responsesAudio(codexShapeMP3), []string{`"input_audio" in message 1`, "(xai)"}},
		{"gemini to grok", "gemini", common.AttachmentTargetXAI, geminiAudio("user", "audio/wav"), []string{"audio/wav", "message 1", "(xai)"}},
		{"file_id to gemini", "openai-response", "gemini", responsesAudio(codexShapeFile), []string{"file_id", "(gemini)"}},
		{"file_id to chat", "openai-response", "openai", responsesAudio(codexShapeFile), []string{"file_id", "(openai)"}},
		{"remote audio_url to gemini", "openai-response", "gemini", responsesAudio(codexShapeHTTP), []string{"audio_url", "(gemini)"}},
		{"assistant audio to codex", "openai", "codex", chatAudio("assistant", chatShapeWAV), []string{`"input_audio" in assistant message 2`}},
		{"system audio to codex", "openai", "codex", chatAudio("system", chatShapeWAV), []string{`"input_audio" in system message 2`}},
		{"model audio to codex", "gemini", "codex", geminiAudio("model", "audio/wav"), []string{"audio/wav", "message 1"}},
		{"unknown format to codex", "openai", "codex", chatAudio("user", chatShape("xyz")), []string{"unsupported format", "xyz"}},
		{"unknown type to codex", "gemini", "codex", geminiAudio("user", "audio/midi"), []string{"audio/midi"}},
		{"no data to codex", "openai", "codex", chatAudio("user", `{"type":"input_audio","input_audio":{"format":"wav"}}`), []string{"empty data"}},
		{"nothing to codex", "openai-response", "codex", responsesAudio(`{"type":"input_audio"}`), []string{"empty data"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := common.ValidateRequestAttachments(tc.from, tc.to, []byte(tc.payload))
			if err == nil {
				t.Fatal("accepted, want a refusal")
			}
			for _, want := range append(tc.want, "the gateway did not send this request") {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not say %q", err, want)
				}
			}
		})
	}
}

// Images and files reach Grok under the rules of the Codex format it is sent.
func TestGrokTakesWhatCodexFormatCarriesButAudio(t *testing.T) {
	for name, payload := range map[string]string{
		"image": `{"model":"m","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"` + testAttImageURL + `"}}]}]}`,
		"file":  `{"model":"m","messages":[{"role":"user","content":[{"type":"file","file":{"file_id":"file_1"}}]}]}`,
	} {
		if err := common.ValidateRequestAttachments("openai", common.AttachmentTargetXAI, []byte(payload)); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
	}
}
