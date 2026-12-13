package executor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	"github.com/tidwall/gjson"
)

func TestCodexExecutorDirectImagesGPTImage26UnifiedGenerations(t *testing.T) {
	var (
		gotPath       string
		gotAccept     string
		gotOpenAIBeta string
		gotBody       []byte
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAccept = r.Header.Get("Accept")
		gotOpenAIBeta = r.Header.Get("OpenAI-Beta")
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"created":1710000010,"output_format":"webp","size":"1536x1024","data":[{"b64_json":"ZGlyZWN0","revised_prompt":"refined prompt"}]}`))
	}))
	defer server.Close()

	exec := NewCodexExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{
		ID:       "codex-direct-26",
		Provider: "codex",
		Status:   cliproxyauth.StatusActive,
		Attributes: map[string]string{
			"base_url": server.URL + "/backend-api/codex",
		},
		Metadata: map[string]any{
			"access_token": "token",
			"account_id":   "acct-26",
		},
	}

	resp, err := exec.Execute(context.Background(), auth, cliproxyexecutor.Request{
		Model: "gpt-image-2.6",
		Payload: []byte(`{
			"model":"gpt-image-2.6",
			"prompt":"edit this badge",
			"size":"auto",
			"quality":"high",
			"complexity":"max",
			"response_format":"url",
			"image":["data:image/png;base64,aGVsbG8="],
			"mask":"data:image/png;base64,bWFzaw==",
			"markup":{"image_url":"data:image/png;base64,bWFya3Vw"}
		}`),
		Format: sdktranslator.FromString("openai"),
	}, cliproxyexecutor.Options{
		Alt:          codexImageGenerationAlt,
		SourceFormat: sdktranslator.FromString("openai"),
	})
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if gotPath != "/backend-api/codex/images/generations" {
		t.Fatalf("path = %q, want /backend-api/codex/images/generations", gotPath)
	}
	if gotAccept != "application/json" {
		t.Fatalf("Accept = %q, want application/json", gotAccept)
	}
	if gotOpenAIBeta != "" {
		t.Fatalf("OpenAI-Beta = %q, want empty on direct Codex Images", gotOpenAIBeta)
	}
	if got := gjson.GetBytes(gotBody, "size").String(); got != "auto" {
		t.Fatalf("upstream size = %q, want auto", got)
	}
	if got := gjson.GetBytes(gotBody, "complexity").String(); got != "max" {
		t.Fatalf("upstream complexity = %q, want max", got)
	}
	if got := gjson.GetBytes(gotBody, "images.0.image_url").String(); got != "data:image/png;base64,aGVsbG8=" {
		t.Fatalf("upstream images.0.image_url = %q", got)
	}
	if got := gjson.GetBytes(gotBody, "mask.image_url").String(); got != "data:image/png;base64,bWFzaw==" {
		t.Fatalf("upstream mask.image_url = %q", got)
	}
	if got := gjson.GetBytes(gotBody, "markup.image_url").String(); got != "data:image/png;base64,bWFya3Vw" {
		t.Fatalf("upstream markup.image_url = %q", got)
	}
	if got := gjson.GetBytes(resp.Payload, "data.0.url").String(); got != "data:image/webp;base64,ZGlyZWN0" {
		t.Fatalf("response data.0.url = %q, want data:image/webp;base64,ZGlyZWN0 (body=%s)", got, string(resp.Payload))
	}
	if gjson.GetBytes(resp.Payload, "data.0.b64_json").Exists() {
		t.Fatalf("response still contains b64_json when response_format=url: %s", string(resp.Payload))
	}
}

func TestCodexExecutorDirectImagesEditsFallsForwardToUnifiedGenerations(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/backend-api/codex/images/edits" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"detail":"Not Found"}`))
			return
		}
		if r.URL.Path != "/backend-api/codex/images/generations" {
			t.Fatalf("unexpected path %q", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		if gjson.GetBytes(body, "images.0.image_url").String() == "" || gjson.GetBytes(body, "markup.image_url").String() == "" {
			t.Fatalf("fall-forward dropped image or markup inputs: %s", string(body))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"created":1710000011,"data":[{"b64_json":"ZmFsbGZvcmQ="}]}`))
	}))
	defer server.Close()

	exec := NewCodexExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{
		ID:       "codex-direct-edits-ff",
		Provider: "codex",
		Status:   cliproxyauth.StatusActive,
		Attributes: map[string]string{
			"base_url": server.URL + "/backend-api/codex",
		},
		Metadata: map[string]any{
			"access_token": "token",
			"account_id":   "acct-ff",
		},
	}

	resp, err := exec.Execute(context.Background(), auth, cliproxyexecutor.Request{
		Model: "gpt-image-2.6",
		Payload: []byte(`{
			"model":"gpt-image-2.6",
			"prompt":"annotate arrow",
			"image_files":[{"file_name":"src.png","content_type":"image/png","data_base64":"aGVsbG8="}],
			"markup_file":{"file_name":"markup.png","content_type":"image/png","data_base64":"bWFya3Vw"}
		}`),
		Format: sdktranslator.FromString("openai"),
	}, cliproxyexecutor.Options{
		Alt:          codexImageEditsAlt,
		SourceFormat: sdktranslator.FromString("openai"),
	})
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if len(paths) != 2 || paths[0] != "/backend-api/codex/images/edits" || paths[1] != "/backend-api/codex/images/generations" {
		t.Fatalf("paths = %v, want [/images/edits, /images/generations]", paths)
	}
	var decoded struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Payload, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(decoded.Data) != 1 || decoded.Data[0].B64JSON != "ZmFsbGZvcmQ=" {
		t.Fatalf("payload = %s, want fall-forward image", string(resp.Payload))
	}
}

func TestCodexExecutorDirectImagesModelNotFoundSkipsRedundantFallForward(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"model_not_found","message":"The model gpt-image-2.6 does not exist"}}`))
	}))
	defer server.Close()

	exec := NewCodexExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{
		ID:       "codex-direct-404-model",
		Provider: "codex",
		Status:   cliproxyauth.StatusActive,
		Attributes: map[string]string{
			"base_url": server.URL + "/backend-api/codex",
		},
		Metadata: map[string]any{
			"access_token": "token",
			"account_id":   "acct-404",
		},
	}

	_, err := exec.Execute(context.Background(), auth, cliproxyexecutor.Request{
		Model: "gpt-image-2.6",
		Payload: []byte(`{
			"model":"gpt-image-2.6",
			"prompt":"annotate arrow",
			"image":["data:image/png;base64,aGVsbG8="]
		}`),
		Format: sdktranslator.FromString("openai"),
	}, cliproxyexecutor.Options{
		Alt:          codexImageEditsAlt,
		SourceFormat: sdktranslator.FromString("openai"),
	})
	if err == nil {
		t.Fatal("Execute() error = nil, want 404 model_not_found error")
	}
	if len(paths) != 1 || paths[0] != "/backend-api/codex/images/edits" {
		t.Fatalf("paths = %v, want single attempt without redundant fall-forward on model_not_found", paths)
	}
	if !strings.Contains(err.Error(), "model_not_found") {
		t.Fatalf("err = %v, want model_not_found preserved", err)
	}
}

func TestParseCodexImageRequestRejectsEmptyImagesAndFileID(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		wantErr string
	}{
		{
			name:    "empty images array",
			payload: `{"model":"gpt-image-2.6","prompt":"x","images":[]}`,
			wantErr: "image input is required",
		},
		{
			name:    "empty object inside images",
			payload: `{"model":"gpt-image-2.6","prompt":"x","images":[{}]}`,
			wantErr: "images[].image_url is required",
		},
		{
			name:    "file_id rejected cleanly",
			payload: `{"model":"gpt-image-2.6","prompt":"x","images":[{"file_id":"file-123"}]}`,
			wantErr: "file_id is not supported",
		},
		{
			name:    "invalid size error names auto and tiers",
			payload: `{"model":"gpt-image-2","prompt":"x","size":"giant"}`,
			wantErr: "size must be WIDTHxHEIGHT using positive integers, 1K/2K/4K, or auto",
		},
		{
			name:    "non-string image_url rejected",
			payload: `{"model":"gpt-image-2.6","prompt":"x","images":[{"image_url":123}]}`,
			wantErr: "invalid images[].image_url field type",
		},
		{
			name:    "empty nested image_url object rejected",
			payload: `{"model":"gpt-image-2.6","prompt":"x","mask":{"image_url":{}}}`,
			wantErr: "mask.image_url.url is required",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseCodexImageRequest([]byte(tc.payload))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("parseCodexImageRequest() err = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestParseCodexImageRequestAcceptsNestedImageURLAndNullOptionalFields(t *testing.T) {
	parsed, err := parseCodexImageRequest([]byte(`{
		"model":"gpt-image-2.6",
		"prompt":"clean logo",
		"n":null,
		"stream":null,
		"images":[{"image_url":{"url":"data:image/png;base64,aGVsbG8="}}]
	}`))
	if err != nil {
		t.Fatalf("parseCodexImageRequest() error = %v", err)
	}
	if parsed.N != 1 || parsed.Stream {
		t.Fatalf("parsed N=%d Stream=%v, want 1/false", parsed.N, parsed.Stream)
	}
	if len(parsed.InputImageURLs) != 1 || parsed.InputImageURLs[0] != "data:image/png;base64,aGVsbG8=" {
		t.Fatalf("InputImageURLs = %#v, want nested image_url.url", parsed.InputImageURLs)
	}
}

func TestCodexImageOutputMIMETypeWhitelistAndResponsesURLFallback(t *testing.T) {
	if got := codexImageOutputMIMEType("text/html;charset=utf-8"); got != "image/png" {
		t.Fatalf("codexImageOutputMIMEType(malicious) = %q, want image/png", got)
	}
	out, err := buildCodexImageOpenAIResponseFromResultsWithFormat(
		[]codexResponsesImageResult{{Result: "AAAA"}},
		1710000012,
		"url",
		"webp",
	)
	if err != nil {
		t.Fatalf("buildCodexImageOpenAIResponseFromResultsWithFormat() error = %v", err)
	}
	if got := gjson.GetBytes(out, "data.0.url").String(); got != "data:image/webp;base64,AAAA" {
		t.Fatalf("data.0.url = %q, want data:image/webp;base64,AAAA", got)
	}
}

func TestSanitizeCodexImageRequestRedactsInlineDataURLs(t *testing.T) {
	bigDataURL := "data:image/png;base64," + strings.Repeat("A", 400)
	sanitized := sanitizeCodexImageRequestForLog([]byte(`{
		"model":"gpt-image-2.6",
		"prompt":"edit",
		"images":[{"image_url":"` + bigDataURL + `"}],
		"mask":"` + bigDataURL + `"
	}`))
	if strings.Contains(sanitized, strings.Repeat("A", 64)) {
		t.Fatalf("sanitized request still contains raw base64 payload: %s", sanitized)
	}
	if !strings.Contains(sanitized, "[omitted data URL:") {
		t.Fatalf("sanitized request missing redaction placeholder: %s", sanitized)
	}
}
