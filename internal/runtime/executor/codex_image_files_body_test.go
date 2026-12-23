package executor

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func testPNGDataURL(payload string) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(payload))
}

func TestFindCodexInlineImages(t *testing.T) {
	pngA := testPNGDataURL("image-a")
	pngB := testPNGDataURL("image-b")
	jpegURL := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString([]byte("jpeg-bytes"))
	jpgURL := "data:image/jpg;base64," + base64.StdEncoding.EncodeToString([]byte("jpg-bytes"))
	webpURL := "data:image/webp;base64," + base64.StdEncoding.EncodeToString([]byte("webp-bytes"))
	gifURL := "data:image/gif;base64," + base64.StdEncoding.EncodeToString([]byte("gif-bytes"))
	escapedURL := `data:image\/png;base64,` + base64.StdEncoding.EncodeToString([]byte("escaped"))
	unicodeURL := `data:image/png;base64,aW1hZ\u0032U=`

	tests := []struct {
		name     string
		body     string
		wantURLs []string
	}{
		{
			name:     "no data url marker",
			body:     `{"input":[{"type":"message","content":[{"type":"input_text","text":"hi"}]}]}`,
			wantURLs: nil,
		},
		{
			name:     "message content standard order",
			body:     fmt.Sprintf(`{"model":"gpt-5","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"%s","detail":"high"}]}]}`, pngA),
			wantURLs: []string{pngA},
		},
		{
			name:     "message without type field",
			body:     fmt.Sprintf(`{"input":[{"role":"user","content":[{"type":"input_image","image_url":"%s"}]}]}`, pngA),
			wantURLs: []string{pngA},
		},
		{
			name:     "reordered keys detail first type last",
			body:     fmt.Sprintf(`{"input":[{"content":[{"detail":"low","image_url" : "%s" ,"type":"input_image"}],"type":"message"}]}`, pngA),
			wantURLs: []string{pngA},
		},
		{
			name:     "multiple images in one message",
			body:     fmt.Sprintf(`{"input":[{"type":"message","content":[{"type":"input_text","text":"look"},{"type":"input_image","image_url":"%s"},{"type":"input_image","image_url":"%s"}]}]}`, pngA, pngB),
			wantURLs: []string{pngA, pngB},
		},
		{
			name:     "all supported mime types",
			body:     fmt.Sprintf(`{"input":[{"type":"message","content":[{"type":"input_image","image_url":"%s"},{"type":"input_image","image_url":"%s"},{"type":"input_image","image_url":"%s"},{"type":"input_image","image_url":"%s"},{"type":"input_image","image_url":"%s"}]}]}`, pngA, jpegURL, jpgURL, webpURL, gifURL),
			wantURLs: []string{pngA, jpegURL, jpgURL, webpURL, gifURL},
		},
		{
			name:     "function_call_output array",
			body:     fmt.Sprintf(`{"input":[{"type":"function_call_output","call_id":"c1","output":[{"type":"input_text","text":"shot"},{"type":"input_image","image_url":"%s"}]}]}`, pngA),
			wantURLs: []string{pngA},
		},
		{
			name:     "custom_tool_call_output array",
			body:     fmt.Sprintf(`{"input":[{"type":"custom_tool_call_output","call_id":"c2","output":[{"image_url":"%s","type":"input_image"}]}]}`, pngB),
			wantURLs: []string{pngB},
		},
		{
			name:     "function_call_output string ignored",
			body:     fmt.Sprintf(`{"input":[{"type":"function_call_output","output":"{\"type\":\"input_image\",\"image_url\":\"%s\"}"}]}`, pngA),
			wantURLs: nil,
		},
		{
			name:     "escaped json snippet inside input_text ignored",
			body:     fmt.Sprintf(`{"input":[{"type":"message","content":[{"type":"input_text","text":"example {\"type\":\"input_image\",\"image_url\":\"%s\"} end"},{"type":"input_image","image_url":"%s"}]}]}`, pngA, pngB),
			wantURLs: []string{pngB},
		},
		{
			name:     "tools input_image_mask ignored",
			body:     fmt.Sprintf(`{"tools":[{"type":"image_generation","input_image_mask":{"image_url":"%s"}}],"input":[{"type":"message","content":[{"type":"input_text","text":"ok"}]}]}`, pngA),
			wantURLs: nil,
		},
		{
			name:     "image_generation_call result ignored",
			body:     fmt.Sprintf(`{"input":[{"type":"image_generation_call","result":"%s"},{"type":"message","content":[{"type":"input_image","image_url":"%s"}]}]}`, pngA, pngB),
			wantURLs: []string{pngB},
		},
		{
			name:     "part already having file_id skipped",
			body:     fmt.Sprintf(`{"input":[{"type":"message","content":[{"type":"input_image","file_id":"file_existing","image_url":"%s"},{"type":"input_image","image_url":"%s","file_id":""},{"type":"input_image","image_url":"%s","file_\u0069d":"file_esc"},{"type":"input_image","image_url":"%s"}]}]}`, pngA, pngA, pngA, pngB),
			wantURLs: []string{pngB},
		},
		{
			name:     "image_url as object skipped",
			body:     fmt.Sprintf(`{"input":[{"type":"message","content":[{"type":"input_image","image_url":{"url":"%s"}}]}]}`, pngA),
			wantURLs: nil,
		},
		{
			name:     "raw image_url containing backslash skipped",
			body:     fmt.Sprintf(`{"input":[{"type":"message","content":[{"type":"input_image","image_url":"%s"},{"type":"input_image","image_url":"%s"},{"type":"input_image","image_url":"%s"}]}]}`, escapedURL, unicodeURL, pngB),
			wantURLs: []string{pngB},
		},
		{
			name:     "escaped image_url key skipped",
			body:     fmt.Sprintf(`{"input":[{"type":"message","content":[{"type":"input_image","image_\u0075rl":"%s"}]}]}`, pngA),
			wantURLs: nil,
		},
		{
			name:     "unsupported mime type skipped",
			body:     `{"input":[{"type":"message","content":[{"type":"input_image","image_url":"data:image/svg+xml;base64,PHN2Zz4="}]}]}`,
			wantURLs: nil,
		},
		{
			name:     "non-input_image part type skipped",
			body:     fmt.Sprintf(`{"input":[{"type":"message","content":[{"type":"output_image","image_url":"%s"}]}]}`, pngA),
			wantURLs: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(tc.body)
			got := findCodexInlineImages(raw)
			if len(got) != len(tc.wantURLs) {
				t.Fatalf("found %d images, want %d: %+v", len(got), len(tc.wantURLs), got)
			}
			for i, wantURL := range tc.wantURLs {
				img := got[i]
				gotURL := string(raw[img.urlStart:img.urlEnd])
				if gotURL != wantURL {
					t.Fatalf("image[%d] url = %q, want %q", i, gotURL, wantURL)
				}
				if img.urlLen() != len(wantURL) {
					t.Fatalf("image[%d] urlLen = %d, want %d", i, img.urlLen(), len(wantURL))
				}
				wantSum := sha256.Sum256([]byte(wantURL))
				if img.digest != wantSum {
					t.Fatalf("image[%d] digest mismatch", i)
				}
				member := string(raw[img.start:img.end])
				if !strings.HasPrefix(member, `"image_url"`) || !strings.HasSuffix(member, wantURL+`"`) {
					t.Fatalf("image[%d] member = %q does not span image_url key and value", i, member)
				}
			}
		})
	}
}

func TestFindCodexInlineImagesInItems(t *testing.T) {
	pngOld := testPNGDataURL("old-turn")
	pngNew := testPNGDataURL("new-turn")
	body := []byte(fmt.Sprintf(`{"model":"gpt-5","input":[{"type":"message","content":[{"type":"input_image","image_url":"%s"}]},{"type":"function_call_output","output":[{"type":"input_image","image_url":"%s"}]}]}`, pngOld, pngNew))
	parsed, reason := parseCodexIncrementalRequest(body)
	if reason != "" {
		t.Fatalf("parseCodexIncrementalRequest failed: %s", reason)
	}
	if len(parsed.items) != 2 {
		t.Fatalf("got %d items, want 2", len(parsed.items))
	}
	got := findCodexInlineImagesInItems(body, parsed.items[1:])
	if len(got) != 1 {
		t.Fatalf("found %d images in new item, want 1", len(got))
	}
	if string(body[got[0].urlStart:got[0].urlEnd]) != pngNew {
		t.Fatalf("got url %q, want %q", string(body[got[0].urlStart:got[0].urlEnd]), pngNew)
	}
}

func TestReplaceCodexInlineImagesRoundTrip(t *testing.T) {
	pngA := testPNGDataURL("first-image")
	pngB := testPNGDataURL("second-image")
	pngC := testPNGDataURL("third-image")
	body := []byte(fmt.Sprintf(
		"{\n  \"input\": [\n    {\"detail\": \"high\", \"type\": \"message\", \"content\": [\n      {\"detail\": \"low\", \"image_url\" : \"%s\" , \"type\": \"input_image\"},\n      {\"type\": \"input_image\", \"image_url\": \"%s\"}\n    ]},\n    {\"type\": \"custom_tool_call_output\", \"output\": [{\"type\": \"input_image\", \"image_url\": \"%s\"}]}\n  ]\n}",
		pngA, pngB, pngC,
	))

	images := findCodexInlineImages(body)
	if len(images) != 3 {
		t.Fatalf("found %d images, want 3", len(images))
	}

	// No replacements returns the exact original slice without copying.
	unchanged := replaceCodexInlineImages(body, images, nil)
	if len(unchanged) != len(body) || &unchanged[0] != &body[0] {
		t.Fatal("nil replacement map must return original slice")
	}
	unchanged = replaceCodexInlineImages(body, images, map[int]string{0: "", 9: "file_ignored"})
	if len(unchanged) != len(body) || &unchanged[0] != &body[0] {
		t.Fatal("empty/out-of-range replacements must return original slice")
	}

	// Replace image 0 and image 2; keep image 1 inline.
	replaced := replaceCodexInlineImages(body, images, map[int]string{0: "file_one", 2: "file_three"})
	if !json.Valid(replaced) {
		t.Fatalf("replaced body is not valid JSON:\n%s", replaced)
	}
	if !strings.Contains(string(replaced), `"file_id":"file_one"`) ||
		!strings.Contains(string(replaced), `"file_id":"file_three"`) ||
		!strings.Contains(string(replaced), `"image_url": "`+pngB+`"`) {
		t.Fatalf("unexpected replaced JSON:\n%s", replaced)
	}

	// Swapping each file_id member back to the original member bytes must yield
	// the exact original request body byte for byte.
	restored := bytes.Replace(replaced, []byte(`"file_id":"file_one"`), body[images[0].start:images[0].end], 1)
	restored = bytes.Replace(restored, []byte(`"file_id":"file_three"`), body[images[2].start:images[2].end], 1)
	if !bytes.Equal(restored, body) {
		t.Fatalf("round-trip mismatch:\ngot:\n%s\nwant:\n%s", restored, body)
	}
}

func TestDecodeCodexImageDataURL(t *testing.T) {
	payload := []byte("hello-image-bytes")
	encoded := base64.StdEncoding.EncodeToString(payload)
	cases := []struct {
		url      string
		wantMIME string
		wantExt  string
		wantErr  bool
	}{
		{"data:image/png;base64," + encoded, "image/png", "png", false},
		{"data:image/jpeg;base64," + encoded, "image/jpeg", "jpg", false},
		{"data:image/jpg;base64," + encoded, "image/jpeg", "jpg", false},
		{"data:image/webp;base64," + encoded, "image/webp", "webp", false},
		{"data:image/gif;base64," + encoded, "image/gif", "gif", false},
		{"data:image/png;base64,!!!not-base64!!!", "", "", true},
		{"data:image/png;base64,", "", "", true},
		{"data:image/svg+xml;base64," + encoded, "", "", true},
		{"", "", "", true},
	}
	for _, tc := range cases {
		raw := []byte(tc.url)
		got, mime, ext, err := decodeCodexImageDataURL(raw)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("decode(%q) succeeded, want error", tc.url)
			}
			continue
		}
		if err != nil {
			t.Fatalf("decode(%q) failed: %v", tc.url, err)
		}
		if !bytes.Equal(got, payload) || mime != tc.wantMIME || ext != tc.wantExt {
			t.Fatalf("decode(%q) = (%q, %q, %q), want (%q, %q, %q)", tc.url, got, mime, ext, payload, tc.wantMIME, tc.wantExt)
		}
	}
}
