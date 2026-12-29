package usage

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identityfingerprint"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

func TestResolveCodexAccountClientIdentityCoherentAcrossStates(t *testing.T) {
	if err := InitDB(filepath.Join(t.TempDir(), "usage.db"), config.RequestLogStorageConfig{}, time.UTC); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { CloseDB(); _ = os.Remove(GetDBPath()) })

	auth := &coreauth.Auth{
		ID:       "codex-test-pro.json",
		Provider: "codex",
		Metadata: map[string]any{
			"account_id":      "acct-identity-1",
			"chatgpt_user_id": "user-identity-1",
			"email":           "identity@example.com",
		},
	}

	// 1. Disabled fingerprint returns coherent builtin CLI pair.
	disabledCfg := &config.Config{}
	disabledCfg.IdentityFingerprint.Codex.Enabled = false
	ua, orig := ResolveCodexAccountClientIdentity(disabledCfg, auth)
	builtinUA := identityfingerprint.CodexUserAgentAtCurrentRelease(config.DefaultCodexFingerprintUserAgent)
	if ua != builtinUA || orig != config.DefaultCodexFingerprintOriginator {
		t.Fatalf("disabled = (%q, %q), want builtin CLI pair", ua, orig)
	}

	// 2. Mismatched tenant preset (CLI UA + Desktop originator) must be rejected by safe fallback.
	mismatchedCfg := &config.Config{}
	mismatchedCfg.IdentityFingerprint.Codex = config.CodexIdentityFingerprintConfig{
		Enabled:    true,
		UserAgent:  config.DefaultCodexFingerprintUserAgent,
		Originator: "Codex Desktop",
	}
	ua, orig = ResolveCodexAccountClientIdentity(mismatchedCfg, auth)
	if _, _, ok := identityfingerprint.CodexProfileKey(ua, orig); !ok {
		t.Fatalf("mismatched preset produced incoherent pair (%q, %q)", ua, orig)
	}

	// 3. Learned active_profile wins over fallback presets so probes & reauth match inference.
	identity := ResolveAuthSubjectIdentity(auth)
	if identity == nil || identity.ID == "" {
		t.Fatalf("ResolveAuthSubjectIdentity returned %+v", identity)
	}
	desktopUA := "Codex Desktop/0.173.0-alpha.4.1 (Windows 10.0.26200; x86_64) unknown (Codex Desktop; 26.1123.101703)"
	hdr := http.Header{}
	hdr.Set("User-Agent", desktopUA)
	hdr.Set("Originator", "Codex Desktop")
	if _, _, err := ObserveIdentityFingerprint(identityfingerprint.LearnInput{
		Provider:      identityfingerprint.ProviderCodex,
		AccountKey:    identity.ID,
		AuthSubjectID: identity.ID,
		Headers:       hdr,
		ObservedAt:    time.Now().UTC(),
	}); err != nil {
		t.Fatalf("ObserveIdentityFingerprint: %v", err)
	}
	if _, err := SaveIdentityFingerprintAccountPolicy(identityfingerprint.AccountPolicy{
		Provider:         identityfingerprint.ProviderCodex,
		AccountKey:       identity.ID,
		Strategy:         identityfingerprint.AccountStrategyActiveProfile,
		ActiveProfileKey: identityfingerprint.ProfileKeyCodexDesktop,
	}, 0); err != nil {
		t.Fatalf("SaveIdentityFingerprintAccountPolicy: %v", err)
	}

	enabledCfg := &config.Config{}
	enabledCfg.IdentityFingerprint.Codex.Enabled = true
	ua, orig = ResolveCodexAccountClientIdentity(enabledCfg, auth)
	if ua != desktopUA || orig != "Codex Desktop" {
		t.Fatalf("learned = (%q, %q), want (%q, Codex Desktop)", ua, orig, desktopUA)
	}
}
