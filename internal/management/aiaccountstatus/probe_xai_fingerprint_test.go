package aiaccountstatus

import (
	"encoding/base64"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

func testXAIJWT(payloadJSON string) string {
	h := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"ES256"}`))
	p := base64.RawURLEncoding.EncodeToString([]byte(payloadJSON))
	return h + "." + p + ".sig"
}

func TestXAIProbeHeadersFollowConfiguredIdentity(t *testing.T) {
	cfg := &config.Config{
		IdentityFingerprint: config.IdentityFingerprintConfig{
			XAI: config.XAIIdentityFingerprintConfig{
				Enabled:          true,
				UserAgent:        "grok-pager/1.2.0 grok-shell/1.2.0 (macos; aarch64)",
				ClientIdentifier: "grok-pager",
				ClientVersion:    "1.2.0",
			},
		},
	}
	auth := &coreauth.Auth{
		ID:       "xai-probe-id",
		Provider: "xai",
		Metadata: map[string]any{"sub": "user-42"},
	}

	headers := xaiProbeHeaders(cfg, auth)
	if headers["user-agent"] != "grok-pager/1.2.0 grok-shell/1.2.0 (macos; aarch64)" {
		t.Fatalf("user-agent = %q", headers["user-agent"])
	}
	if headers["x-grok-client-identifier"] != "grok-pager" {
		t.Fatalf("x-grok-client-identifier = %q, want grok-pager", headers["x-grok-client-identifier"])
	}
	if headers["x-grok-client-mode"] != "interactive" {
		t.Fatalf("x-grok-client-mode = %q, want interactive", headers["x-grok-client-mode"])
	}
	if headers["x-userid"] != "user-42" || headers["x-grok-user-id"] != "user-42" {
		t.Fatalf("user id headers = (%q, %q)", headers["x-userid"], headers["x-grok-user-id"])
	}
}

func TestApplyXAIBotFlagPopulatesAccountStatusView(t *testing.T) {
	flaggedAuth := &coreauth.Auth{
		Provider: "xai",
		Metadata: map[string]any{
			"access_token": testXAIJWT(`{"sub":"u1","bot_flag_source":2}`),
		},
	}
	view := AccountStatusView{Provider: "xai"}
	applyXAIBotFlag(&view, flaggedAuth)
	if !view.BotFlagged || view.BotFlagSource != 2 {
		t.Fatalf("view bot flag = (%v, %d), want (true, 2)", view.BotFlagged, view.BotFlagSource)
	}

	bfsAuth := &coreauth.Auth{
		Provider: "xai",
		Metadata: map[string]any{
			"access_token": testXAIJWT(`{"sub":"u2","bfs":1}`),
		},
	}
	viewBFS := AccountStatusView{Provider: "xai"}
	applyXAIBotFlag(&viewBFS, bfsAuth)
	if !viewBFS.BotFlagged || viewBFS.BotFlagSource != 1 {
		t.Fatalf("view bfs flag = (%v, %d), want (true, 1)", viewBFS.BotFlagged, viewBFS.BotFlagSource)
	}

	// Non-xAI provider must never be stamped even if a token carries similar claims.
	codexView := AccountStatusView{Provider: "codex"}
	applyXAIBotFlag(&codexView, flaggedAuth)
	if codexView.BotFlagged || codexView.BotFlagSource != 0 {
		t.Fatalf("codex view must not carry xAI bot flag: %+v", codexView)
	}

	if !statusListCapabilities()["xai-bot-flag"] {
		t.Fatal("statusListCapabilities must advertise xai-bot-flag")
	}
}
