package executor

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
)

func TestParseCodexImageRequestAcceptsAutoAndTierSizes(t *testing.T) {
	cases := []struct {
		name     string
		size     string
		wantSize string
	}{
		{name: "auto lowercase", size: "auto", wantSize: "auto"},
		{name: "auto uppercase", size: "AUTO", wantSize: "auto"},
		{name: "tier 1K", size: "1k", wantSize: "1K"},
		{name: "tier 2K", size: "2K", wantSize: "2K"},
		{name: "tier 4K", size: "4k", wantSize: "4K"},
		{name: "multiplication sign", size: "1024×1536", wantSize: "1024x1536"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parsed, err := parseCodexImageRequest([]byte(`{
				"model":"gpt-image-2",
				"prompt":"draw a fox",
				"size":"` + tc.size + `"
			}`))
			if err != nil {
				t.Fatalf("parseCodexImageRequest(size=%q) error = %v, want accepted", tc.size, err)
			}
			if parsed.Size != tc.wantSize {
				t.Fatalf("parsed.Size = %q, want %q", parsed.Size, tc.wantSize)
			}
		})
	}

	autoParsed := &codexImageRequest{Model: "gpt-image-2", Prompt: "draw a fox", Size: "auto", N: 1}
	if got := buildCodexImageResponsesInputText(autoParsed, "draw a fox"); got != "draw a fox" {
		t.Fatalf("buildCodexImageResponsesInputText(size=auto) = %q, want prompt without Preferred image size hint", got)
	}
	if got := buildCodexImagePrompt(autoParsed, 0); strings.Contains(got, "Preferred image size:") {
		t.Fatalf("buildCodexImagePrompt(size=auto) = %q, must not inject Preferred image size hint", got)
	}
}

func TestParseCodexImageRequestAcceptsUnifiedImageMaskMarkupInputs(t *testing.T) {
	// Matches the shape emitted by model_test_modality.go ("image": ["data:..."])
	// and unified GPT Image 2.6 callers ("image", "mask", "markup", "complexity").
	parsed, err := parseCodexImageRequest([]byte(`{
		"model":"gpt-image-2.6",
		"prompt":"replace background with mountains",
		"size":"auto",
		"complexity":"high",
		"image":["data:image/png;base64,aGVsbG8="],
		"mask":"data:image/png;base64,bWFzaw==",
		"markup":{"image_url":"data:image/png;base64,bWFya3Vw"}
	}`))
	if err != nil {
		t.Fatalf("parseCodexImageRequest() error = %v", err)
	}
	if len(parsed.InputImageURLs) != 1 || parsed.InputImageURLs[0] != "data:image/png;base64,aGVsbG8=" {
		t.Fatalf("InputImageURLs = %#v, want 1 data URL from image array", parsed.InputImageURLs)
	}
	if parsed.MaskImageURL != "data:image/png;base64,bWFzaw==" {
		t.Fatalf("MaskImageURL = %q, want string mask URL", parsed.MaskImageURL)
	}
	if !parsed.hasEditInputs() {
		t.Fatal("hasEditInputs() = false, want true when image/mask/markup are provided")
	}
}

func TestCodexImageLocalValidationErrorDoesNotPoisonAuthState(t *testing.T) {
	manager := cliproxyauth.NewManager(nil, nil, nil)
	exec := NewCodexExecutor(&config.Config{})
	manager.RegisterExecutor(exec)

	auth := &cliproxyauth.Auth{
		ID:       "codex-image-validation-auth",
		Provider: "codex",
		Status:   cliproxyauth.StatusActive,
		Metadata: map[string]any{
			"access_token": "token",
			"account_id":   "acct-1",
		},
	}
	if _, err := manager.Register(context.Background(), auth); err != nil {
		t.Fatalf("Register auth: %v", err)
	}
	registry.GetGlobalRegistry().RegisterClient(auth.ID, "codex", []*registry.ModelInfo{{ID: "gpt-image-2"}})
	t.Cleanup(func() {
		registry.GetGlobalRegistry().UnregisterClient(auth.ID)
	})

	// Send enough invalid requests to exceed accountRepeated400TotalThreshold (6)
	// and verify the account stays active, clean, and unblocked.
	for i := 0; i < 8; i++ {
		_, err := manager.Execute(context.Background(), []string{"codex"}, cliproxyexecutor.Request{
			Model:   "gpt-image-2",
			Payload: []byte(`{"model":"gpt-image-2","prompt":"draw a fox","size":"definitely-invalid"}`),
			Format:  sdktranslator.FromString("openai"),
		}, cliproxyexecutor.Options{
			Alt:          codexImageGenerationAlt,
			SourceFormat: sdktranslator.FromString("openai"),
		})
		if err == nil {
			t.Fatalf("attempt %d: Execute() error = nil, want 400 validation error", i)
		}
		if statusErr, ok := err.(cliproxyexecutor.StatusError); !ok || statusErr.StatusCode() != http.StatusBadRequest {
			t.Fatalf("attempt %d: err = %v, want HTTP 400 StatusError", i, err)
		}
	}

	got, ok := manager.GetByID(auth.ID)
	if !ok || got == nil {
		t.Fatalf("auth %q disappeared from manager", auth.ID)
	}
	if got.Status != cliproxyauth.StatusActive {
		t.Fatalf("auth.Status = %q, want %q (status_message=%q)", got.Status, cliproxyauth.StatusActive, got.StatusMessage)
	}
	if got.StatusMessage != "" {
		t.Fatalf("auth.StatusMessage = %q, want empty", got.StatusMessage)
	}
	if got.Unavailable {
		t.Fatalf("auth.Unavailable = true, want false")
	}
	if state := got.ModelStates["gpt-image-2"]; state != nil && (state.Status == cliproxyauth.StatusError || state.StatusMessage != "" || state.Unavailable) {
		t.Fatalf("model state polluted: %+v", state)
	}
}
