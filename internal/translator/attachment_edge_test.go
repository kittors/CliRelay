package translator_test

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/translator/common"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/translator/translator"
	"github.com/tidwall/gjson"
)

func TestAttachmentAuditEdgeConversions(t *testing.T) {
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
		{
			name:    "openai->claude/string_image_url",
			from:    "openai",
			to:      "claude",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"image_url","image_url":"` + testAttImageURL + `"}]}]}`,
			check: func(t *testing.T, out []byte) {
				img := gjson.GetBytes(out, `messages.0.content.0`)
				if img.Get("type").String() != "image" || img.Get("source.type").String() != "url" || img.Get("source.url").String() != testAttImageURL {
					t.Fatalf("string image_url dropped: %s", out)
				}
			},
		},
		{
			name:    "openai->gemini/string_image_url_user_and_assistant",
			from:    "openai",
			to:      "gemini",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"image_url","image_url":"` + testAttImageURL + `"}]},{"role":"assistant","content":[{"type":"image_url","image_url":"` + testAttImageURL + `"}]}]}`,
			check: func(t *testing.T, out []byte) {
				root := geminiRoot(out)
				if got := root.Get(`contents.0.parts.0.fileData.fileUri`).String(); got != testAttImageURL {
					t.Fatalf("user string image_url lost in gemini: %s", out)
				}
				if got := root.Get(`contents.1.parts.0.fileData.fileUri`).String(); got != testAttImageURL {
					t.Fatalf("assistant string image_url lost in gemini: %s", out)
				}
			},
		},
		{
			name:    "openai->gemini-cli/string_image_url_user_and_assistant",
			from:    "openai",
			to:      "gemini-cli",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"image_url","image_url":"` + testAttImageURL + `"}]},{"role":"assistant","content":[{"type":"image_url","image_url":"` + testAttImageURL + `"}]}]}`,
			check: func(t *testing.T, out []byte) {
				root := geminiRoot(out)
				if got := root.Get(`contents.0.parts.0.fileData.fileUri`).String(); got != testAttImageURL {
					t.Fatalf("user string image_url lost in gemini-cli: %s", out)
				}
				if got := root.Get(`contents.1.parts.0.fileData.fileUri`).String(); got != testAttImageURL {
					t.Fatalf("assistant string image_url lost in gemini-cli: %s", out)
				}
			},
		},
		{
			name:    "openai->antigravity/string_image_url_user_and_assistant",
			from:    "openai",
			to:      "antigravity",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"image_url","image_url":"` + testAttImageURL + `"}]},{"role":"assistant","content":[{"type":"image_url","image_url":"` + testAttImageURL + `"}]}]}`,
			check: func(t *testing.T, out []byte) {
				root := geminiRoot(out)
				if got := root.Get(`contents.0.parts.0.fileData.fileUri`).String(); got != testAttImageURL {
					t.Fatalf("user string image_url lost in antigravity: %s", out)
				}
				if got := root.Get(`contents.1.parts.0.fileData.fileUri`).String(); got != testAttImageURL {
					t.Fatalf("assistant string image_url lost in antigravity: %s", out)
				}
			},
		},
		{
			name:    "openai-response->openai/input_image_url_field",
			from:    "openai-response",
			to:      "openai",
			payload: `{"model":"m","input":[{"type":"message","role":"user","content":[{"type":"input_image","url":"` + testAttImageURL + `"}]}]}`,
			check: func(t *testing.T, out []byte) {
				if got := gjson.GetBytes(out, `messages.0.content.0.image_url.url`).String(); got != testAttImageURL {
					t.Fatalf("input_image url fallback lost: %s", out)
				}
			},
		},
		{
			name:    "openai-response->claude/input_image_object_and_data_url_params",
			from:    "openai-response",
			to:      "claude",
			payload: `{"model":"m","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":{"url":"` + testAttImageURL + `"}},{"type":"input_image","image_url":"DATA:image/png;charset=utf-8;base64,` + testAttPNGB64 + `"}]}]}`,
			check: func(t *testing.T, out []byte) {
				p0 := gjson.GetBytes(out, `messages.0.content.0`)
				if p0.Get("source.type").String() != "url" || p0.Get("source.url").String() != testAttImageURL {
					t.Fatalf("object image_url corrupted in claude: %s", out)
				}
				p1 := gjson.GetBytes(out, `messages.0.content.1`)
				if p1.Get("source.type").String() != "base64" || p1.Get("source.media_type").String() != "image/png" || p1.Get("source.data").String() != testAttPNGB64 {
					t.Fatalf("parameterized data URL mis-handled in claude: %s", out)
				}
			},
		},
		{
			name:    "gemini->openai/file_data_http_image",
			from:    "gemini",
			to:      "openai",
			payload: `{"contents":[{"role":"user","parts":[{"fileData":{"mimeType":"image/png","fileUri":"` + testAttImageURL + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				msg := gjson.GetBytes(out, `messages.0`)
				img := msg.Get(`content.0`)
				if img.Get("type").String() != "image_url" || img.Get("image_url.url").String() != testAttImageURL {
					t.Fatalf("gemini fileData http image dropped in openai: %s", out)
				}
			},
		},
		{
			name:    "gemini->claude/file_data_http_image",
			from:    "gemini",
			to:      "claude",
			payload: `{"contents":[{"role":"user","parts":[{"fileData":{"mimeType":"image/png","fileUri":"` + testAttImageURL + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				img := gjson.GetBytes(out, `messages.0.content.0`)
				if img.Get("type").String() != "image" || img.Get("source.type").String() != "url" || img.Get("source.url").String() != testAttImageURL {
					t.Fatalf("gemini fileData http image not converted to url image in claude: %s", out)
				}
			},
		},
		{
			name:    "gemini->codex/file_data_http_image",
			from:    "gemini",
			to:      "codex",
			payload: `{"contents":[{"role":"user","parts":[{"fileData":{"mimeType":"image/png","fileUri":"` + testAttImageURL + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				img := gjson.GetBytes(out, `input.0.content.0`)
				if img.Get("type").String() != "input_image" || img.Get("image_url").String() != testAttImageURL {
					t.Fatalf("gemini fileData http image lost in codex: %s", out)
				}
			},
		},
		{
			name:    "gemini->claude/file_data_non_image_stays_text",
			from:    "gemini",
			to:      "claude",
			payload: `{"contents":[{"role":"user","parts":[{"fileData":{"mimeType":"application/pdf","fileUri":"gs://bucket/a.pdf"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				txt := gjson.GetBytes(out, `messages.0.content.0`)
				if txt.Get("type").String() != "text" || txt.Get("text").String() != "File: gs://bucket/a.pdf (Type: application/pdf)" {
					t.Fatalf("non-image fileData changed in claude: %s", out)
				}
			},
		},
		{
			name:    "gemini->codex/file_data_snake_outer_camel_inner",
			from:    "gemini",
			to:      "codex",
			payload: `{"contents":[{"role":"user","parts":[{"file_data":{"mimeType":"image/png","fileUri":"` + testAttImageURL + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				img := gjson.GetBytes(out, `input.0.content.0`)
				if img.Get("type").String() != "input_image" || img.Get("image_url").String() != testAttImageURL {
					t.Fatalf("mixed file_data dropped in codex: %s", out)
				}
			},
		},
		{
			name:    "gemini->openai/file_data_camel_outer_snake_inner",
			from:    "gemini",
			to:      "openai",
			payload: `{"contents":[{"role":"user","parts":[{"fileData":{"mime_type":"image/png","file_uri":"` + testAttImageURL + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				img := gjson.GetBytes(out, `messages.0.content.0`)
				if img.Get("type").String() != "image_url" || img.Get("image_url.url").String() != testAttImageURL {
					t.Fatalf("mixed fileData dropped in openai: %s", out)
				}
			},
		},
		{
			name:    "gemini->codex/file_data_camel_outer_snake_inner",
			from:    "gemini",
			to:      "codex",
			payload: `{"contents":[{"role":"user","parts":[{"fileData":{"mime_type":"image/png","file_uri":"` + testAttImageURL + `"}}]}]}`,
			check: func(t *testing.T, out []byte) {
				img := gjson.GetBytes(out, `input.0.content.0`)
				if img.Get("type").String() != "input_image" || img.Get("image_url").String() != testAttImageURL {
					t.Fatalf("mixed fileData dropped in codex: %s", out)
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

func TestAttachmentPlainTextMultiTextGeminiToCodex(t *testing.T) {
	payload := `{"contents":[{"role":"user","parts":[{"text":"a"},{"text":"b"}]}]}`
	out := translator.Request("gemini", "codex", "test-model", []byte(payload), false)
	items := gjson.GetBytes(out, "input").Array()
	if len(items) != 2 {
		t.Fatalf("gemini->codex multi-text content changed: got %d input messages, want 2: %s", len(items), out)
	}
	if items[0].Get("content.0.text").String() != "a" || items[1].Get("content.0.text").String() != "b" {
		t.Fatalf("unexpected message texts: %s", out)
	}
	// Baseline SHA256 captured directly from 7cd66fc702 ConvertGeminiRequestToCodex.
	const wantHash7cd66fc702 = "7e6fb6eabebbfbf0fb79e9d21c47fc7a7ca362d76ff7d6b4d0e36fa2e2156f72"
	sum := sha256.Sum256(out)
	gotHash := hex.EncodeToString(sum[:])
	if gotHash != wantHash7cd66fc702 {
		t.Fatalf("gemini->codex multi-text bytes changed:\ngot  %s\nwant %s\nout=%s", gotHash, wantHash7cd66fc702, out)
	}
}

func TestAttachmentAuditEdgeValidation(t *testing.T) {
	cases := []struct {
		name     string
		from, to string
		payload  string
		wantErr  []string
	}{
		{
			name:    "claude->openai/empty_text_document",
			from:    "claude",
			to:      "openai",
			payload: `{"model":"m","max_tokens":64,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"text","media_type":"text/plain","data":"   "}}]}]}`,
			wantErr: []string{"document", "empty text", "message 1"},
		},
		{
			name:    "openai->claude/system_role_image_url",
			from:    "openai",
			to:      "claude",
			payload: `{"model":"m","messages":[{"role":"system","content":[{"type":"image_url","image_url":{"url":"` + testAttImageURL + `"}}]},{"role":"user","content":"hi"}]}`,
			wantErr: []string{"image_url", "system", "message 1"},
		},
		{
			name:    "openai->gemini/assistant_role_file",
			from:    "openai",
			to:      "gemini",
			payload: `{"model":"m","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"file","file":{"filename":"a.pdf","file_data":"data:application/pdf;base64,` + testAttPDFB64 + `"}}]}]}`,
			wantErr: []string{"file", "assistant", "message 2"},
		},
		{
			name:    "openai->gemini/assistant_role_input_audio",
			from:    "openai",
			to:      "gemini",
			payload: `{"model":"m","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"input_audio","input_audio":{"data":"` + testAttAudioB64 + `","format":"wav"}}]}]}`,
			wantErr: []string{"input_audio", "assistant", "message 2"},
		},
		{
			name:    "openai->codex/assistant_role_image_url",
			from:    "openai",
			to:      "codex",
			payload: `{"model":"m","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"image_url","image_url":{"url":"` + testAttImageURL + `"}}]}]}`,
			wantErr: []string{"image_url", "assistant", "message 2"},
		},
		{
			name:    "openai->codex/string_image_url_rejected",
			from:    "openai",
			to:      "codex",
			payload: `{"model":"m","messages":[{"role":"user","content":[{"type":"image_url","image_url":"` + testAttImageURL + `"}]}]}`,
			wantErr: []string{"image_url", "object", "message 1"},
		},
		{
			name:    "openai->codex/assistant_role_file",
			from:    "openai",
			to:      "codex",
			payload: `{"model":"m","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"file","file":{"filename":"a.pdf","file_data":"data:application/pdf;base64,` + testAttPDFB64 + `"}}]}]}`,
			wantErr: []string{"file", "assistant", "message 2"},
		},
		{
			name:    "gemini-cli->claude/audio_ogg_wrapped_request",
			from:    "gemini-cli",
			to:      "claude",
			payload: `{"model":"m","request":{"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/ogg","data":"` + testAttAudioB64 + `"}}]}]}}`,
			wantErr: []string{"inlineData", "audio/ogg", "message 1"},
		},
		{
			name:    "gemini-cli->codex/audio_ogg_wrapped_request",
			from:    "gemini-cli",
			to:      "codex",
			payload: `{"model":"m","request":{"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/ogg","data":"` + testAttAudioB64 + `"}}]}]}}`,
			wantErr: []string{"inlineData", "audio/ogg", "message 1"},
		},
		{
			name:    "gemini-cli->openai/audio_ogg_wrapped_request",
			from:    "gemini-cli",
			to:      "openai",
			payload: `{"model":"m","request":{"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/ogg","data":"` + testAttAudioB64 + `"}}]}]}}`,
			wantErr: []string{"inlineData", "audio/ogg", "message 1"},
		},
		{
			name:    "gemini-cli->openai/audio_wav_wrapped_request_allowed",
			from:    "gemini-cli",
			to:      "openai",
			payload: `{"model":"m","request":{"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/wav","data":"` + testAttAudioB64 + `"}}]}]}}`,
		},
		{
			name:    "antigravity->claude/audio_ogg_wrapped_request",
			from:    "antigravity",
			to:      "claude",
			payload: `{"model":"m","request":{"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/ogg","data":"` + testAttAudioB64 + `"}}]}]}}`,
			wantErr: []string{"inlineData", "audio/ogg", "message 1"},
		},
		{
			name:    "gemini->openai/file_data_gs_image",
			from:    "gemini",
			to:      "openai",
			payload: `{"contents":[{"role":"user","parts":[{"fileData":{"mimeType":"image/png","fileUri":"gs://bucket/a.png"}}]}]}`,
			wantErr: []string{"fileData", "image/png", "message 1"},
		},
		{
			name:    "gemini->openai/file_data_pdf",
			from:    "gemini",
			to:      "openai",
			payload: `{"contents":[{"role":"user","parts":[{"fileData":{"mimeType":"application/pdf","fileUri":"https://example.com/a.pdf"}}]}]}`,
			wantErr: []string{"fileData", "application/pdf", "message 1"},
		},
		{
			name:    "gemini->codex/file_data_gs_image",
			from:    "gemini",
			to:      "codex",
			payload: `{"contents":[{"role":"user","parts":[{"fileData":{"mimeType":"image/png","fileUri":"gs://bucket/a.png"}}]}]}`,
			wantErr: []string{"fileData", "image/png", "message 1"},
		},
		{
			name:    "gemini->codex/file_data_pdf",
			from:    "gemini",
			to:      "codex",
			payload: `{"contents":[{"role":"user","parts":[{"fileData":{"mimeType":"application/pdf","fileUri":"https://example.com/a.pdf"}}]}]}`,
			wantErr: []string{"fileData", "application/pdf", "message 1"},
		},
		{
			name:    "openai-response->claude/system_text_and_image",
			from:    "openai-response",
			to:      "claude",
			payload: `{"model":"m","input":[{"type":"message","role":"system","content":[{"type":"input_text","text":"rules"},{"type":"input_image","image_url":"` + testAttImageURL + `"}]}]}`,
			wantErr: []string{"input_image", "system", "message 1"},
		},
		{
			name:    "openai-response->gemini/system_text_and_image",
			from:    "openai-response",
			to:      "gemini",
			payload: `{"model":"m","input":[{"type":"message","role":"System","content":[{"type":"input_text","text":"rules"},{"type":"input_image","image_url":"` + testAttImageURL + `"}]}]}`,
			wantErr: []string{"input_image", "system", "message 1"},
		},
		{
			name:    "openai-response->claude/system_text_only_allowed",
			from:    "openai-response",
			to:      "claude",
			payload: `{"model":"m","input":[{"type":"message","role":"system","content":[{"type":"input_text","text":"rules"}]}]}`,
		},
		{
			name:    "openai-response->gemini/system_text_only_allowed",
			from:    "openai-response",
			to:      "gemini",
			payload: `{"model":"m","input":[{"type":"message","role":"system","content":[{"type":"input_text","text":"rules"}]}]}`,
		},
		{
			name:    "gemini->codex/file_data_snake_outer_camel_inner_image_allowed",
			from:    "gemini",
			to:      "codex",
			payload: `{"contents":[{"role":"user","parts":[{"file_data":{"mimeType":"image/png","fileUri":"` + testAttImageURL + `"}}]}]}`,
		},
		{
			name:    "gemini->openai/file_data_camel_outer_snake_inner_image_allowed",
			from:    "gemini",
			to:      "openai",
			payload: `{"contents":[{"role":"user","parts":[{"fileData":{"mime_type":"image/png","file_uri":"` + testAttImageURL + `"}}]}]}`,
		},
		{
			name:    "gemini->codex/file_data_camel_outer_snake_inner_image_allowed",
			from:    "gemini",
			to:      "codex",
			payload: `{"contents":[{"role":"user","parts":[{"fileData":{"mime_type":"image/png","file_uri":"` + testAttImageURL + `"}}]}]}`,
		},
		{
			name:    "gemini->openai/file_data_camel_outer_snake_inner_pdf",
			from:    "gemini",
			to:      "openai",
			payload: `{"contents":[{"role":"user","parts":[{"fileData":{"mime_type":"application/pdf","fileUri":"https://example.com/a.pdf"}}]}]}`,
			wantErr: []string{"fileData", "application/pdf", "message 1"},
		},
		{
			name:    "gemini->codex/file_data_camel_outer_snake_inner_pdf",
			from:    "gemini",
			to:      "codex",
			payload: `{"contents":[{"role":"user","parts":[{"fileData":{"mime_type":"application/pdf","fileUri":"https://example.com/a.pdf"}}]}]}`,
			wantErr: []string{"fileData", "application/pdf", "message 1"},
		},
		{
			name:    "gemini->claude/inline_data_snake_outer_camel_inner_audio_ogg",
			from:    "gemini",
			to:      "claude",
			payload: `{"contents":[{"role":"user","parts":[{"inline_data":{"mimeType":"audio/ogg","data":"` + testAttAudioB64 + `"}}]}]}`,
			wantErr: []string{"inline_data", "audio/ogg", "message 1"},
		},
		{
			name:    "gemini->codex/inline_data_snake_outer_camel_inner_audio_ogg",
			from:    "gemini",
			to:      "codex",
			payload: `{"contents":[{"role":"user","parts":[{"inline_data":{"mimeType":"audio/ogg","data":"` + testAttAudioB64 + `"}}]}]}`,
			wantErr: []string{"inline_data", "audio/ogg", "message 1"},
		},
		{
			name:    "gemini->openai/inline_data_snake_outer_camel_inner_audio_ogg",
			from:    "gemini",
			to:      "openai",
			payload: `{"contents":[{"role":"user","parts":[{"inline_data":{"mimeType":"audio/ogg","data":"` + testAttAudioB64 + `"}}]}]}`,
			wantErr: []string{"inline_data", "audio/ogg", "message 1"},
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
