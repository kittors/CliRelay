package translator_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/translator/common"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/translator/translator"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	testAttImageURL = "https://example.com/pic.png"
	testAttPNGB64   = "iVBORw0KGgo="
	testAttPDFB64   = "JVBERi0xLjQK"
	testAttAudioB64 = "UklGRgAA"
	testAttTextB64  = "aGVsbG8="
)

// TestAttachmentPlainTextBaselineBytes locks byte-for-byte translation output
// for plain-text requests across every conversion pair so attachment handling
// never perturbs text-only traffic.
func TestAttachmentPlainTextBaselineBytes(t *testing.T) {
	claudePlain := `{"model":"claude-sonnet-4-5","max_tokens":128,"system":"You are helpful.","messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"hi"},{"role":"user","content":"ping"}]}`
	chatPlain := `{"model":"gpt-4o","messages":[{"role":"system","content":"You are helpful."},{"role":"user","content":"hello"},{"role":"assistant","content":"hi"},{"role":"user","content":"ping"}]}`
	responsesPlain := `{"model":"gpt-5","instructions":"You are helpful.","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hi"}]},{"type":"message","role":"user","content":[{"type":"input_text","text":"ping"}]}]}`
	geminiPlain := `{"systemInstruction":{"parts":[{"text":"You are helpful."}]},"contents":[{"role":"user","parts":[{"text":"hello"}]},{"role":"model","parts":[{"text":"hi"}]},{"role":"user","parts":[{"text":"ping"}]}]}`

	cases := []struct {
		name     string
		from, to string
		payload  string
		wantHash string
	}{
		{"claude->openai", "claude", "openai", claudePlain, "6d187888641fe6cb9caa45cf2bf39780606c97cb51fe0a66dd04bc85ebd96d47"},
		{"claude->codex", "claude", "codex", claudePlain, "4d7a51539c85ccb7ca0209458d4645e456a02ae0d44ffcd914baac77dba80432"},
		{"claude->gemini", "claude", "gemini", claudePlain, "df0d58f1b45dff723d2ef74b232ee8e200b77c8749be2d4fb9543f687aba75d8"},
		{"claude->gemini-cli", "claude", "gemini-cli", claudePlain, "5ff05f9e1d894c1277ad537bcbbab59a533b1aa98d18da96a9348f75321b467b"},
		{"claude->antigravity", "claude", "antigravity", claudePlain, "60afa97dca7a91a860a7448635b3a9787c7d1425936f15da301140b9816243f9"},
		{"openai->claude", "openai", "claude", chatPlain, "d9ea95d082c5f354b1c9aa526cb94e7c966e256a56c6aba7acfaee8359d3b2be"},
		{"openai->codex", "openai", "codex", chatPlain, "e5b50fe90bc5cfdff1cc0028b3ff78474400b600e464a8e17e553b683ea05c74"},
		{"openai->gemini", "openai", "gemini", chatPlain, "d1a446db1e08fd0260ac9bb0ee241f7c7ea5d3b500da5b5ef628c967bd43f702"},
		{"openai->gemini-cli", "openai", "gemini-cli", chatPlain, "ed17e5a71dca7d1cc6d670e2470d1a7fe5edc56e358acaef97e0347befdfae8c"},
		{"openai->antigravity", "openai", "antigravity", chatPlain, "ed17e5a71dca7d1cc6d670e2470d1a7fe5edc56e358acaef97e0347befdfae8c"},
		{"openai-response->claude", "openai-response", "claude", responsesPlain, "86a36fa6e8fa5e56ed07adedc29515a2e5132c2b3d4f7fa243bc8e69baff9823"},
		{"openai-response->openai", "openai-response", "openai", responsesPlain, "9d1a051d329e91374770288e6ee519bbf0ad00581cce10cbfabe2ace105552c1"},
		{"openai-response->codex", "openai-response", "codex", responsesPlain, "047993b2a07bb4fd3bfb1d551f8922398ff494fc728e121e0305c24b23990867"},
		{"openai-response->gemini", "openai-response", "gemini", responsesPlain, "6a35edfc45577b944bc10cf762b98cacad49c06ef859e0419ec92b563b53c896"},
		{"openai-response->gemini-cli", "openai-response", "gemini-cli", responsesPlain, "5f55d47a1883e983d6a51993d182b70a60850915e08bf6d5e40ab8dcbaf21341"},
		{"openai-response->antigravity", "openai-response", "antigravity", responsesPlain, "e81f11cdc6da36c83a9d26dd8396a142a8adca14ba75191a58869f0da9cbcd72"},
		{"gemini->claude", "gemini", "claude", geminiPlain, "03f5f9fc3e703c725134e661652db0e7396fdd0f130362a1edc0cce2972b4675"},
		{"gemini->openai", "gemini", "openai", geminiPlain, "5a1e3adf2e7e4ccb96dc87bccb68bc6b6d75643d93fb7ebb174aad2a6d097358"},
		{"gemini->codex", "gemini", "codex", geminiPlain, "004337adc3fcdd3a941efd8b6bbfb17137e6328bdcc65c2a12a5834fbbee5777"},
		{"gemini->gemini-cli", "gemini", "gemini-cli", geminiPlain, "d42cd06e9f00e106c796563fc6db29e3ec4eddd375af4d01c87a756129641199"},
		{"gemini->antigravity", "gemini", "antigravity", geminiPlain, "3e6a6b203f6e1b412b94e086f4517eab5d181c3c0fe6fccb3adf268e7703e506"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := translator.Request(tc.from, tc.to, "test-model", []byte(tc.payload), false)
			// Claude targets generate a random metadata.user_id per process; normalize it before hashing.
			if tc.to == "claude" && gjson.GetBytes(out, "metadata.user_id").Exists() {
				out, _ = sjson.SetBytes(out, "metadata.user_id", "<fixed>")
			}
			// Codex responses target uses MutateTopLevelObject map iteration; canonicalize key order for deterministic hashing.
			if tc.name == "openai-response->codex" || tc.name == "openai->codex" {
				dec := json.NewDecoder(bytes.NewReader(out))
				dec.UseNumber()
				var v any
				if err := dec.Decode(&v); err != nil {
					t.Fatalf("decode JSON for %s: %v", tc.name, err)
				}
				var err error
				out, err = json.Marshal(v)
				if err != nil {
					t.Fatalf("re-marshal JSON for %s: %v", tc.name, err)
				}
			}
			sum := sha256.Sum256(out)
			got := hex.EncodeToString(sum[:])
			if tc.wantHash == "" {
				t.Logf("BASELINE %s = %s", tc.name, got)
				return
			}
			if got != tc.wantHash {
				t.Fatalf("plain-text output changed for %s:\ngot  hash=%s\nwant hash=%s\nout=%s", tc.name, got, tc.wantHash, out)
			}
		})
	}
}

func TestAttachmentConversions(t *testing.T) {
	geminiRoot := func(out []byte) gjson.Result {
		r := gjson.ParseBytes(out)
		if req := r.Get("request"); req.Exists() {
			return req
		}
		return r
	}

	cases := []struct {
		name     string
		from, to string
		payload  string
		check    func(t *testing.T, out []byte)
	}{
		// OpenAI Chat -> Claude
		{
			name:    "openai->claude/http_image_url_only",
			from:    "openai",
			to:      "claude",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"` + testAttImageURL + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				img := gjson.GetBytes(out, `messages.0.content.0`)
				if img.Get("type").String() != "image" || img.Get("source.type").String() != "url" || img.Get("source.url").String() != testAttImageURL {
					t.Fatalf("unexpected image block: %s", out)
				}
			},
		},
		{
			name:    "openai->claude/history_http_image_url",
			from:    "openai",
			to:      "claude",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"` + testAttImageURL + `"}}]},{"role":"assistant","content":"nice"},{"role":"user","content":"describe it again"}]}`,
			check: func(t *testing.T, out []byte) {
				img := gjson.GetBytes(out, `messages.0.content.0`)
				if img.Get("type").String() != "image" || img.Get("source.type").String() != "url" || img.Get("source.url").String() != testAttImageURL {
					t.Fatalf("history image dropped: %s", out)
				}
			},
		},
		{
			name:    "openai->claude/file_data_no_prefix_with_pdf_ext",
			from:    "openai",
			to:      "claude",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"file","file":{"filename":"doc.pdf","file_data":"` + testAttPDFB64 + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				doc := gjson.GetBytes(out, `messages.0.content.0`)
				if doc.Get("type").String() != "document" || doc.Get("source.media_type").String() != "application/pdf" || doc.Get("source.data").String() != testAttPDFB64 {
					t.Fatalf("file without data prefix not converted: %s", out)
				}
			},
		},
		{
			name:    "openai->claude/file_data_prefix_overrides_ext",
			from:    "openai",
			to:      "claude",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"file","file":{"filename":"wrong.txt","file_data":"data:application/pdf;base64,` + testAttPDFB64 + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				doc := gjson.GetBytes(out, `messages.0.content.0`)
				if doc.Get("source.media_type").String() != "application/pdf" || doc.Get("source.data").String() != testAttPDFB64 {
					t.Fatalf("data prefix mime/data mismatch: %s", out)
				}
			},
		},
		// OpenAI Chat -> Gemini / gemini-cli / Antigravity
		{
			name:    "openai->gemini/http_image_url",
			from:    "openai",
			to:      "gemini",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"` + testAttImageURL + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				fd := geminiRoot(out).Get(`contents.0.parts.0.fileData`)
				if fd.Get("fileUri").String() != testAttImageURL || fd.Get("mimeType").String() != "image/png" {
					t.Fatalf("http image_url not converted to fileData: %s", out)
				}
			},
		},
		{
			name:    "openai->gemini/assistant_history_http_image_url",
			from:    "openai",
			to:      "gemini",
			payload: `{"model":"m","messages":[{"role":"user","content":"draw"},{"role":"assistant","content":[{"type":"image_url","image_url":{"url":"` + testAttImageURL + `"}}]},{"role":"user","content":"again"}]}`,
			check: func(t *testing.T, out []byte) {
				fd := geminiRoot(out).Get(`contents.1.parts.0.fileData`)
				if fd.Get("fileUri").String() != testAttImageURL || fd.Get("mimeType").String() != "image/png" {
					t.Fatalf("assistant history http image_url lost: %s", out)
				}
			},
		},
		{
			name:    "openai->gemini/file_data_prefix_empty_filename",
			from:    "openai",
			to:      "gemini",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"file","file":{"filename":"","file_data":"data:application/pdf;base64,` + testAttPDFB64 + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				id := geminiRoot(out).Get(`contents.0.parts.0.inlineData`)
				mime := id.Get("mimeType").String()
				if mime == "" {
					mime = id.Get("mime_type").String()
				}
				if mime != "application/pdf" || id.Get("data").String() != testAttPDFB64 {
					t.Fatalf("file data url not stripped or dropped: %s", out)
				}
			},
		},
		{
			name:    "openai->gemini/file_data_prefix_overrides_extension",
			from:    "openai",
			to:      "gemini",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"file","file":{"filename":"note.txt","file_data":"data:application/pdf;base64,` + testAttPDFB64 + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				id := geminiRoot(out).Get(`contents.0.parts.0.inlineData`)
				mime := id.Get("mimeType").String()
				if mime == "" {
					mime = id.Get("mime_type").String()
				}
				if mime != "application/pdf" || id.Get("data").String() != testAttPDFB64 {
					t.Fatalf("data url prefix did not take precedence: %s", out)
				}
			},
		},
		{
			name:    "openai->gemini/input_audio_wav",
			from:    "openai",
			to:      "gemini",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"` + testAttAudioB64 + `","format":"wav"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				id := geminiRoot(out).Get(`contents.0.parts.0.inlineData`)
				mime := id.Get("mimeType").String()
				if mime == "" {
					mime = id.Get("mime_type").String()
				}
				if mime != "audio/wav" || id.Get("data").String() != testAttAudioB64 {
					t.Fatalf("input_audio wav lost: %s", out)
				}
			},
		},
		{
			name:    "openai->gemini-cli/input_audio_mp3",
			from:    "openai",
			to:      "gemini-cli",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"` + testAttAudioB64 + `","format":"mp3"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				id := geminiRoot(out).Get(`contents.0.parts.0.inlineData`)
				mime := id.Get("mimeType").String()
				if mime == "" {
					mime = id.Get("mime_type").String()
				}
				if mime != "audio/mp3" || id.Get("data").String() != testAttAudioB64 {
					t.Fatalf("input_audio mp3 lost for gemini-cli: %s", out)
				}
			},
		},
		{
			name:    "openai->gemini-cli/file_data_prefix_empty_filename",
			from:    "openai",
			to:      "gemini-cli",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"file","file":{"filename":"","file_data":"data:application/pdf;base64,` + testAttPDFB64 + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				id := geminiRoot(out).Get(`contents.0.parts.0.inlineData`)
				mime := id.Get("mimeType").String()
				if mime == "" {
					mime = id.Get("mime_type").String()
				}
				if mime != "application/pdf" || id.Get("data").String() != testAttPDFB64 {
					t.Fatalf("file data url lost for gemini-cli: %s", out)
				}
			},
		},
		{
			name:    "openai->antigravity/http_image_url_and_audio_and_file",
			from:    "openai",
			to:      "antigravity",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"` + testAttImageURL + `"}},{"type":"input_audio","input_audio":{"data":"` + testAttAudioB64 + `","format":"wav"}},{"type":"file","file":{"filename":"","file_data":"data:application/pdf;base64,` + testAttPDFB64 + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				parts := geminiRoot(out).Get(`contents.0.parts`).Array()
				if len(parts) != 3 {
					t.Fatalf("want 3 parts, got %d: %s", len(parts), out)
				}
				if parts[0].Get("fileData.fileUri").String() != testAttImageURL {
					t.Fatalf("part 0 http image lost: %s", parts[0].Raw)
				}
				if parts[1].Get("inlineData.mimeType").String() != "audio/wav" || parts[1].Get("inlineData.data").String() != testAttAudioB64 {
					t.Fatalf("part 1 audio lost: %s", parts[1].Raw)
				}
				if parts[2].Get("inlineData.mimeType").String() != "application/pdf" || parts[2].Get("inlineData.data").String() != testAttPDFB64 {
					t.Fatalf("part 2 pdf lost: %s", parts[2].Raw)
				}
			},
		},
		// OpenAI Responses -> Gemini / gemini-cli / Antigravity / OpenAI Chat
		{
			name:    "openai-response->gemini/http_image_and_audio_and_file",
			from:    "openai-response",
			to:      "gemini",
			payload: `{"model":"m","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"` + testAttImageURL + `"},{"type":"input_audio","input_audio":{"data":"` + testAttAudioB64 + `","format":"mp3"}},{"type":"input_file","filename":"","file_data":"data:application/pdf;base64,` + testAttPDFB64 + `"}]}]}`,
			check: func(t *testing.T, out []byte) {
				parts := geminiRoot(out).Get(`contents.0.parts`).Array()
				if len(parts) != 3 {
					t.Fatalf("want 3 parts, got %d: %s", len(parts), out)
				}
				fd := parts[0].Get("file_data")
				if fd.Get("file_uri").String() != testAttImageURL {
					t.Fatalf("part 0 http image lost: %s", parts[0].Raw)
				}
				if parts[1].Get("inline_data.mime_type").String() != "audio/mp3" || parts[1].Get("inline_data.data").String() != testAttAudioB64 {
					t.Fatalf("part 1 audio lost: %s", parts[1].Raw)
				}
				if parts[2].Get("inline_data.mime_type").String() != "application/pdf" || parts[2].Get("inline_data.data").String() != testAttPDFB64 {
					t.Fatalf("part 2 pdf lost: %s", parts[2].Raw)
				}
			},
		},
		{
			name:    "openai-response->openai/input_file_and_input_audio",
			from:    "openai-response",
			to:      "openai",
			payload: `{"model":"m","input":[{"type":"message","role":"user","content":[{"type":"input_file","filename":"a.pdf","file_data":"data:application/pdf;base64,` + testAttPDFB64 + `"},{"type":"input_file","file_id":"file_123"},{"type":"input_audio","input_audio":{"data":"` + testAttAudioB64 + `","format":"wav"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				parts := gjson.GetBytes(out, `messages.0.content`).Array()
				if len(parts) != 3 {
					t.Fatalf("want 3 parts, got %d: %s", len(parts), out)
				}
				if parts[0].Get("type").String() != "file" || !strings.Contains(parts[0].Get("file.file_data").String(), testAttPDFB64) {
					t.Fatalf("part 0 file lost: %s", parts[0].Raw)
				}
				if parts[1].Get("type").String() != "file" || parts[1].Get("file.file_id").String() != "file_123" {
					t.Fatalf("part 1 file_id lost: %s", parts[1].Raw)
				}
				if parts[2].Get("type").String() != "input_audio" || parts[2].Get("input_audio.format").String() != "wav" {
					t.Fatalf("part 2 audio lost: %s", parts[2].Raw)
				}
			},
		},
		// OpenAI Chat -> Codex (file_id passthrough within OpenAI family)
		{
			name:    "openai->codex/file_id_preserved",
			from:    "openai",
			to:      "codex",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"file","file":{"file_id":"file_abc"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				part := gjson.GetBytes(out, `input.0.content.0`)
				if part.Get("type").String() != "input_file" || part.Get("file_id").String() != "file_abc" {
					t.Fatalf("file_id not preserved for codex: %s", out)
				}
			},
		},
		// Claude -> OpenAI Chat
		{
			name:    "claude->openai/document_base64_pdf_only",
			from:    "claude",
			to:      "openai",
			payload: `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":[{"type":"document","title":"spec.pdf","source":{"type":"base64","media_type":"application/pdf","data":"` + testAttPDFB64 + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				part := gjson.GetBytes(out, `messages.0.content.0`)
				if part.Get("type").String() != "file" || part.Get("file.file_data").String() != "data:application/pdf;base64,"+testAttPDFB64 || part.Get("file.filename").String() != "spec.pdf" {
					t.Fatalf("claude document pdf not converted: %s", out)
				}
			},
		},
		{
			name:    "claude->openai/document_text",
			from:    "claude",
			to:      "openai",
			payload: `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"text","media_type":"text/plain","data":"doc body"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				part := gjson.GetBytes(out, `messages.0.content.0`)
				if part.Get("type").String() != "text" || part.Get("text").String() != "doc body" {
					t.Fatalf("claude document text not converted: %s", out)
				}
			},
		},
		// Claude -> Codex
		{
			name:    "claude->codex/document_base64_and_text_and_url_image",
			from:    "claude",
			to:      "codex",
			payload: `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":[{"type":"document","title":"r.pdf","source":{"type":"base64","media_type":"application/pdf","data":"` + testAttPDFB64 + `"}},{"type":"document","source":{"type":"text","media_type":"text/plain","data":"plain doc"}},{"type":"image","source":{"type":"url","url":"` + testAttImageURL + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				parts := gjson.GetBytes(out, `input.0.content`).Array()
				if len(parts) != 3 {
					t.Fatalf("want 3 parts, got %d: %s", len(parts), out)
				}
				if parts[0].Get("type").String() != "input_file" || parts[0].Get("file_data").String() != "data:application/pdf;base64,"+testAttPDFB64 {
					t.Fatalf("part 0 pdf lost: %s", parts[0].Raw)
				}
				if parts[1].Get("type").String() != "input_text" || parts[1].Get("text").String() != "plain doc" {
					t.Fatalf("part 1 text doc lost: %s", parts[1].Raw)
				}
				if parts[2].Get("type").String() != "input_image" || parts[2].Get("image_url").String() != testAttImageURL {
					t.Fatalf("part 2 url image lost: %s", parts[2].Raw)
				}
			},
		},
		// Claude -> Gemini / gemini-cli / Antigravity
		{
			name:    "claude->gemini/document_pdf_and_text_and_url_image",
			from:    "claude",
			to:      "gemini",
			payload: `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"base64","media_type":"application/pdf","data":"` + testAttPDFB64 + `"}},{"type":"document","source":{"type":"text","media_type":"text/plain","data":"plain doc"}},{"type":"image","source":{"type":"url","url":"` + testAttImageURL + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				parts := geminiRoot(out).Get(`contents.0.parts`).Array()
				if len(parts) != 3 {
					t.Fatalf("want 3 parts, got %d: %s", len(parts), out)
				}
				if parts[0].Get("inlineData.mimeType").String() != "application/pdf" || parts[0].Get("inlineData.data").String() != testAttPDFB64 {
					t.Fatalf("part 0 pdf lost: %s", parts[0].Raw)
				}
				if parts[1].Get("text").String() != "plain doc" {
					t.Fatalf("part 1 text doc lost: %s", parts[1].Raw)
				}
				if parts[2].Get("fileData.fileUri").String() != testAttImageURL {
					t.Fatalf("part 2 url image lost: %s", parts[2].Raw)
				}
			},
		},
		{
			name:    "claude->gemini-cli/document_pdf_and_text_and_url_image",
			from:    "claude",
			to:      "gemini-cli",
			payload: `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"base64","media_type":"application/pdf","data":"` + testAttPDFB64 + `"}},{"type":"document","source":{"type":"text","media_type":"text/plain","data":"plain doc"}},{"type":"image","source":{"type":"url","url":"` + testAttImageURL + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				parts := geminiRoot(out).Get(`contents.0.parts`).Array()
				if len(parts) != 3 {
					t.Fatalf("want 3 parts, got %d: %s", len(parts), out)
				}
				mime := parts[0].Get("inlineData.mimeType").String()
				if mime == "" {
					mime = parts[0].Get("inlineData.mime_type").String()
				}
				if mime != "application/pdf" || parts[0].Get("inlineData.data").String() != testAttPDFB64 {
					t.Fatalf("part 0 pdf lost: %s", parts[0].Raw)
				}
				if parts[1].Get("text").String() != "plain doc" {
					t.Fatalf("part 1 text doc lost: %s", parts[1].Raw)
				}
				uri := parts[2].Get("fileData.fileUri").String()
				if uri == "" {
					uri = parts[2].Get("fileData.file_uri").String()
				}
				if uri != testAttImageURL {
					t.Fatalf("part 2 url image lost: %s", parts[2].Raw)
				}
			},
		},
		{
			name:    "claude->antigravity/document_pdf_and_text_and_url_image",
			from:    "claude",
			to:      "antigravity",
			payload: `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"base64","media_type":"application/pdf","data":"` + testAttPDFB64 + `"}},{"type":"document","source":{"type":"text","media_type":"text/plain","data":"plain doc"}},{"type":"image","source":{"type":"url","url":"` + testAttImageURL + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				parts := geminiRoot(out).Get(`contents.0.parts`).Array()
				if len(parts) != 3 {
					t.Fatalf("want 3 parts, got %d: %s", len(parts), out)
				}
				if parts[0].Get("inlineData.mimeType").String() != "application/pdf" || parts[0].Get("inlineData.data").String() != testAttPDFB64 {
					t.Fatalf("part 0 pdf lost: %s", parts[0].Raw)
				}
				if parts[1].Get("text").String() != "plain doc" {
					t.Fatalf("part 1 text doc lost: %s", parts[1].Raw)
				}
				if parts[2].Get("fileData.fileUri").String() != testAttImageURL {
					t.Fatalf("part 2 url image lost: %s", parts[2].Raw)
				}
			},
		},
		// Gemini -> Claude / OpenAI / Codex
		{
			name:    "gemini->claude/inline_pdf_to_document",
			from:    "gemini",
			to:      "claude",
			payload: `{"contents":[{"role":"user","parts":[{"inline_data":{"mime_type":"application/pdf","data":"` + testAttPDFB64 + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				doc := gjson.GetBytes(out, `messages.0.content.0`)
				if doc.Get("type").String() != "document" || doc.Get("source.media_type").String() != "application/pdf" || doc.Get("source.data").String() != testAttPDFB64 {
					t.Fatalf("gemini pdf inline_data not converted to document: %s", out)
				}
			},
		},
		{
			name:    "gemini->openai/inline_pdf_and_audio",
			from:    "gemini",
			to:      "openai",
			payload: `{"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"application/pdf","data":"` + testAttPDFB64 + `"}},{"inlineData":{"mimeType":"audio/wav","data":"` + testAttAudioB64 + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				parts := gjson.GetBytes(out, `messages.0.content`).Array()
				if len(parts) != 2 {
					t.Fatalf("want 2 parts, got %d: %s", len(parts), out)
				}
				if parts[0].Get("type").String() != "file" || parts[0].Get("file.file_data").String() != "data:application/pdf;base64,"+testAttPDFB64 {
					t.Fatalf("part 0 pdf not file: %s", parts[0].Raw)
				}
				if parts[1].Get("type").String() != "input_audio" || parts[1].Get("input_audio.format").String() != "wav" || parts[1].Get("input_audio.data").String() != testAttAudioB64 {
					t.Fatalf("part 1 audio not input_audio: %s", parts[1].Raw)
				}
			},
		},
		{
			name:    "gemini->codex/inline_image_and_pdf",
			from:    "gemini",
			to:      "codex",
			payload: `{"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"image/png","data":"` + testAttPNGB64 + `"}},{"inlineData":{"mimeType":"application/pdf","data":"` + testAttPDFB64 + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				parts := gjson.GetBytes(out, `input.0.content`).Array()
				if len(parts) != 2 {
					t.Fatalf("want 2 parts, got %d: %s", len(parts), out)
				}
				if parts[0].Get("type").String() != "input_image" || parts[0].Get("image_url").String() != "data:image/png;base64,"+testAttPNGB64 {
					t.Fatalf("part 0 image lost: %s", parts[0].Raw)
				}
				if parts[1].Get("type").String() != "input_file" || parts[1].Get("file_data").String() != "data:application/pdf;base64,"+testAttPDFB64 {
					t.Fatalf("part 1 pdf lost: %s", parts[1].Raw)
				}
			},
		},
		// Same-format passthrough
		{
			name:    "claude->claude/container_upload_unchanged",
			from:    "claude",
			to:      "claude",
			payload: `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":[{"type":"container_upload","file_id":"file_c1"}]}]}`,
			check: func(t *testing.T, out []byte) {
				if gjson.GetBytes(out, `messages.0.content.0.type`).String() != "container_upload" || gjson.GetBytes(out, `messages.0.content.0.file_id`).String() != "file_c1" {
					t.Fatalf("container_upload changed on passthrough: %s", out)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := translator.Request(tc.from, tc.to, "m", []byte(tc.payload), false)
			if !gjson.ValidBytes(out) {
				t.Fatalf("invalid JSON: %s", out)
			}
			tc.check(t, out)
		})
	}
}

func TestAttachmentValidationMatrix(t *testing.T) {
	cases := []struct {
		name     string
		from, to string
		payload  string
		wantErr  []string
	}{
		// Allowed passthroughs and plain text
		{
			name:    "plain_text_cross_format_allowed",
			from:    "openai",
			to:      "claude",
			payload: `{"model":"m","messages":[{"role":"user","content":"hello"}]}`,
		},
		{
			name:    "same_format_passthrough_allowed",
			from:    "claude",
			to:      "claude",
			payload: `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":[{"type":"container_upload","file_id":"file_c1"}]}]}`,
		},
		{
			name:    "same_family_gemini_to_antigravity_allowed",
			from:    "gemini",
			to:      "antigravity",
			payload: `{"contents":[{"role":"user","parts":[{"inline_data":{"mime_type":"audio/ogg","data":"` + testAttAudioB64 + `"}}]}]}`,
		},
		// OpenAI Chat source
		{
			name:    "openai->claude/input_audio_in_history",
			from:    "openai",
			to:      "claude",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"` + testAttAudioB64 + `","format":"wav"}}]},{"role":"assistant","content":"ok"},{"role":"user","content":"again"}]}`,
			wantErr: []string{"input_audio", "message 1"},
		},
		{
			name:    "openai->codex/input_audio_latest",
			from:    "openai",
			to:      "codex",
			payload: `{"model":"m","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"ok"},{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"` + testAttAudioB64 + `","format":"mp3"}}]}]}`,
			wantErr: []string{"input_audio", "message 3"},
		},
		{
			name:    "openai->gemini/input_audio_unsupported_format",
			from:    "openai",
			to:      "gemini",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"` + testAttAudioB64 + `","format":"xyz"}}]}]}`,
			wantErr: []string{"input_audio", "xyz", "message 1"},
		},
		{
			name:    "openai->claude/file_id_only",
			from:    "openai",
			to:      "claude",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"file","file":{"file_id":"file_123"}}]}]}`,
			wantErr: []string{"file", "file_id", "message 1"},
		},
		{
			name:    "openai->gemini/file_id_only_latest",
			from:    "openai",
			to:      "gemini",
			payload: `{"model":"m","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"ok"},{"role":"user","content":[{"type":"file","file":{"file_id":"file_123"}}]}]}`,
			wantErr: []string{"file", "file_id", "message 3"},
		},
		{
			name:    "openai->claude/file_missing_mime_and_data",
			from:    "openai",
			to:      "claude",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"file","file":{"filename":"blob","file_data":"` + testAttPDFB64 + `"}}]}]}`,
			wantErr: []string{"file", "message 1"},
		},
		{
			name:    "openai->gemini/image_url_empty",
			from:    "openai",
			to:      "gemini",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":""}}]}]}`,
			wantErr: []string{"image_url", "message 1"},
		},
		// OpenAI Responses source
		{
			name:    "responses->claude/input_audio",
			from:    "openai-response",
			to:      "claude",
			payload: `{"model":"m","input":[{"type":"message","role":"user","content":[{"type":"input_audio","input_audio":{"data":"` + testAttAudioB64 + `","format":"wav"}}]}]}`,
			wantErr: []string{"input_audio", "message 1"},
		},
		{
			name:    "responses->gemini/input_file_file_id",
			from:    "openai-response",
			to:      "gemini",
			payload: `{"model":"m","input":[{"type":"message","role":"user","content":[{"type":"input_file","file_id":"file_999"}]}]}`,
			wantErr: []string{"input_file", "file_id", "message 1"},
		},
		{
			name:    "responses->openai/input_file_file_url",
			from:    "openai-response",
			to:      "openai",
			payload: `{"model":"m","input":[{"type":"message","role":"user","content":[{"type":"input_file","file_url":"https://example.com/a.pdf"}]}]}`,
			wantErr: []string{"input_file", "file_url", "message 1"},
		},
		{
			name:    "responses->claude/input_file_file_url",
			from:    "openai-response",
			to:      "claude",
			payload: `{"model":"m","input":[{"type":"message","role":"user","content":[{"type":"input_file","file_url":"https://example.com/a.pdf"}]}]}`,
			wantErr: []string{"input_file", "file_url", "message 1"},
		},
		{
			name:    "responses->gemini/input_image_file_id",
			from:    "openai-response",
			to:      "gemini",
			payload: `{"model":"m","input":[{"type":"message","role":"user","content":[{"type":"input_image","file_id":"file_img"}]}]}`,
			wantErr: []string{"input_image", "file_id", "message 1"},
		},
		{
			name:    "responses->codex/input_image_file_id_allowed",
			from:    "openai-response",
			to:      "codex",
			payload: `{"model":"m","input":[{"type":"message","role":"user","content":[{"type":"input_image","file_id":"file_img"}]}]}`,
		},
		// Claude source
		{
			name:    "claude->openai/document_url",
			from:    "claude",
			to:      "openai",
			payload: `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"url","url":"https://example.com/a.pdf"}}]}]}`,
			wantErr: []string{"document", "url", "message 1"},
		},
		{
			name:    "claude->codex/document_file_id",
			from:    "claude",
			to:      "codex",
			payload: `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"file","file_id":"file_doc"}}]}]}`,
			wantErr: []string{"document", "file", "message 1"},
		},
		{
			name:    "claude->gemini/document_url_in_history",
			from:    "claude",
			to:      "gemini",
			payload: `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"url","url":"https://example.com/a.pdf"}}]},{"role":"assistant","content":"ok"},{"role":"user","content":"summary"}]}`,
			wantErr: []string{"document", "url", "message 1"},
		},
		{
			name:    "claude->openai/container_upload",
			from:    "claude",
			to:      "openai",
			payload: `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":[{"type":"container_upload","file_id":"file_c1"}]}]}`,
			wantErr: []string{"container_upload", "message 1"},
		},
		{
			name:    "claude->codex/container_upload",
			from:    "claude",
			to:      "codex",
			payload: `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":[{"type":"container_upload","file_id":"file_c1"}]}]}`,
			wantErr: []string{"container_upload", "message 1"},
		},
		{
			name:    "claude->gemini/container_upload",
			from:    "claude",
			to:      "gemini",
			payload: `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":[{"type":"container_upload","file_id":"file_c1"}]}]}`,
			wantErr: []string{"container_upload", "message 1"},
		},
		{
			name:    "claude->openai/image_non_http_url",
			from:    "claude",
			to:      "openai",
			payload: `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"url","url":"ftp://example.com/a.png"}}]}]}`,
			wantErr: []string{"image", "message 1"},
		},
		// Gemini source
		{
			name:    "gemini->claude/inline_audio_wav",
			from:    "gemini",
			to:      "claude",
			payload: `{"contents":[{"role":"user","parts":[{"inline_data":{"mime_type":"audio/wav","data":"` + testAttAudioB64 + `"}}]}]}`,
			wantErr: []string{"inline_data", "audio/wav", "message 1"},
		},
		{
			name:    "gemini->codex/inline_audio_wav",
			from:    "gemini",
			to:      "codex",
			payload: `{"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/wav","data":"` + testAttAudioB64 + `"}}]}]}`,
			wantErr: []string{"inlineData", "audio/wav", "message 1"},
		},
		{
			name:    "gemini->openai/inline_audio_ogg",
			from:    "gemini",
			to:      "openai",
			payload: `{"contents":[{"role":"user","parts":[{"inline_data":{"mime_type":"audio/ogg","data":"` + testAttAudioB64 + `"}}]}]}`,
			wantErr: []string{"inline_data", "audio/ogg", "message 1"},
		},
		{
			name:    "gemini->openai/inline_audio_wav_allowed",
			from:    "gemini",
			to:      "openai",
			payload: `{"contents":[{"role":"user","parts":[{"inline_data":{"mime_type":"audio/wav","data":"` + testAttAudioB64 + `"}}]}]}`,
		},
		{
			name:    "gemini->codex/file_data_pdf",
			from:    "gemini",
			to:      "codex",
			payload: `{"contents":[{"role":"user","parts":[{"fileData":{"mimeType":"application/pdf","fileUri":"https://example.com/a.pdf"}}]}]}`,
			wantErr: []string{"fileData", "application/pdf", "message 1"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := common.ValidateRequestAttachments(tc.from, tc.to, []byte(tc.payload))
			if len(tc.wantErr) == 0 {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %v, got nil", tc.wantErr)
			}
			msg := err.Error()
			for _, sub := range tc.wantErr {
				if !strings.Contains(msg, sub) {
					t.Fatalf("error %q missing %q", msg, sub)
				}
			}
		})
	}
}
