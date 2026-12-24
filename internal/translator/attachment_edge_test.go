package translator_test

import (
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
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := common.ValidateRequestAttachments(tc.from, tc.to, []byte(tc.payload))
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
