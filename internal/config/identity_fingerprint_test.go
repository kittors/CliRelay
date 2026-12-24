package config

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// assertOfficialCodexCLIIdentity pins the outbound identity to the official
// Codex CLI. The legacy `codex-tui` originator gets requests load-shed upstream
// (CLIProxyAPI #4679), and spoofing only the User-Agent does not avoid it, so
// both fields are checked together. The version is deliberately not pinned so
// routine CLI bumps do not break the test.
func assertOfficialCodexCLIIdentity(t *testing.T, got CodexIdentityFingerprintConfig) {
	t.Helper()

	if got.Originator != "codex_cli_rs" {
		t.Fatalf("Originator = %q, want codex_cli_rs", got.Originator)
	}
	if !strings.HasPrefix(got.UserAgent, "codex_cli_rs/") {
		t.Fatalf("UserAgent = %q, want a codex_cli_rs/<version> user agent", got.UserAgent)
	}
	if strings.Contains(got.UserAgent, "codex-tui") {
		t.Fatalf("UserAgent = %q, must not carry the legacy codex-tui marker", got.UserAgent)
	}
}

func TestDefaultCodexIdentityFingerprintUsesCurrentVersionAndDynamicSessions(t *testing.T) {
	t.Parallel()

	got := DefaultCodexIdentityFingerprint()

	if !got.Enabled {
		t.Fatalf("Enabled = false, want true by default")
	}
	if got.Version != "" {
		t.Fatalf("Version = %q, want empty (the CLI does not require Version)", got.Version)
	}
	assertOfficialCodexCLIIdentity(t, got)
	if got.SessionMode != "per-request" {
		t.Fatalf("SessionMode = %q, want per-request", got.SessionMode)
	}
}

func TestNormalizeCodexIdentityFingerprintAppliesCurrentDefaults(t *testing.T) {
	t.Parallel()

	got := NormalizeCodexIdentityFingerprint(CodexIdentityFingerprintConfig{})

	if !got.Enabled {
		t.Fatalf("Enabled = false, want true by default")
	}
	if got.Version != "" {
		t.Fatalf("Version = %q, want empty (the CLI does not require Version)", got.Version)
	}
	assertOfficialCodexCLIIdentity(t, got)
	if got.SessionMode != "per-request" {
		t.Fatalf("SessionMode = %q, want per-request", got.SessionMode)
	}
}

func TestCleanCodexIdentityFingerprintPreservesEmptyAutomaticFields(t *testing.T) {
	t.Parallel()

	got := CleanCodexIdentityFingerprint(CodexIdentityFingerprintConfig{
		Enabled:     true,
		UserAgent:   " ",
		SessionMode: "INVALID",
		CustomHeaders: map[string]string{
			" X-Test ": " value ",
			"X-Blank":  " ",
		},
	})

	if !got.Enabled {
		t.Fatal("Enabled = false, want true")
	}
	if got.UserAgent != "" {
		t.Fatalf("UserAgent = %q, want empty automatic field", got.UserAgent)
	}
	if got.SessionMode != "per-request" {
		t.Fatalf("SessionMode = %q, want safe fallback for invalid non-empty value", got.SessionMode)
	}
	if got.CustomHeaders["X-Test"] != "value" || len(got.CustomHeaders) != 1 {
		t.Fatalf("CustomHeaders = %#v, want trimmed non-empty header only", got.CustomHeaders)
	}
}

func TestDefaultClaudeIdentityFingerprintMirrorsClaudeCode(t *testing.T) {
	t.Parallel()

	got := DefaultClaudeIdentityFingerprint()

	if !got.Enabled {
		t.Fatalf("Enabled = false, want true by default")
	}
	if got.CLIVersion != DefaultClaudeFingerprintCLIVersion {
		t.Fatalf("CLIVersion = %q, want %q", got.CLIVersion, DefaultClaudeFingerprintCLIVersion)
	}
	if compareDottedVersion(got.CLIVersion, "2.1.290") < 0 {
		t.Fatalf("CLIVersion = %q, want >= 2.1.290 for claude-fable-5-2 support", got.CLIVersion)
	}
	if got.Entrypoint != "cli" {
		t.Fatalf("Entrypoint = %q, want cli", got.Entrypoint)
	}
	wantUA := "claude-cli/" + got.CLIVersion + " (external, cli)"
	if got.UserAgent != wantUA {
		t.Fatalf("UserAgent = %q, want %q", got.UserAgent, wantUA)
	}
	if got.StainlessPackageVersion != DefaultClaudeFingerprintStainlessPackageVersion {
		t.Fatalf("StainlessPackageVersion = %q, want %q", got.StainlessPackageVersion, DefaultClaudeFingerprintStainlessPackageVersion)
	}
	if !isDottedNumericVersion(got.StainlessPackageVersion) {
		t.Fatalf("StainlessPackageVersion = %q, want dotted numeric version", got.StainlessPackageVersion)
	}
	if got.StainlessRuntimeVersion != DefaultClaudeFingerprintStainlessRuntimeVersion {
		t.Fatalf("StainlessRuntimeVersion = %q, want %q", got.StainlessRuntimeVersion, DefaultClaudeFingerprintStainlessRuntimeVersion)
	}
	if !strings.HasPrefix(got.StainlessRuntimeVersion, "v") || !isDottedNumericVersion(strings.TrimPrefix(got.StainlessRuntimeVersion, "v")) {
		t.Fatalf("StainlessRuntimeVersion = %q, want v-prefixed dotted numeric version", got.StainlessRuntimeVersion)
	}
	if got.StainlessTimeout != "600" {
		t.Fatalf("StainlessTimeout = %q, want 600", got.StainlessTimeout)
	}
	if got.AnthropicBeta != "claude-code-20250219,oauth-2025-04-20,interleaved-thinking-2025-05-14,prompt-caching-scope-2026-01-05,effort-2025-11-24,context-management-2025-06-27,extended-cache-ttl-2025-04-11" {
		t.Fatalf("AnthropicBeta = %q, want Claude Code OAuth beta set", got.AnthropicBeta)
	}
	if got.SessionMode != "per-request" {
		t.Fatalf("SessionMode = %q, want per-request", got.SessionMode)
	}
}

func isDottedNumericVersion(v string) bool {
	if v == "" {
		return false
	}
	for _, part := range strings.Split(v, ".") {
		if part == "" {
			return false
		}
		if _, err := strconv.Atoi(part); err != nil {
			return false
		}
	}
	return true
}

func compareDottedVersion(a, b string) int {
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		var av, bv int
		if i < len(as) {
			av, _ = strconv.Atoi(strings.TrimSpace(as[i]))
		}
		if i < len(bs) {
			bv, _ = strconv.Atoi(strings.TrimSpace(bs[i]))
		}
		if av < bv {
			return -1
		}
		if av > bv {
			return 1
		}
	}
	return 0
}

func TestNormalizeClaudeIdentityFingerprintBuildsUserAgentFromVersionAndEntrypoint(t *testing.T) {
	t.Parallel()

	got := NormalizeClaudeIdentityFingerprint(ClaudeIdentityFingerprintConfig{
		Enabled:     true,
		CLIVersion:  " 2.2.0 ",
		Entrypoint:  " sdk-cli ",
		SessionMode: "INVALID",
		CustomHeaders: map[string]string{
			" X-Test ": " value ",
			"":         "discard",
			"X-Blank":  " ",
		},
	})

	if !got.Enabled {
		t.Fatal("Enabled = false, want true")
	}
	if got.CLIVersion != "2.2.0" {
		t.Fatalf("CLIVersion = %q, want 2.2.0", got.CLIVersion)
	}
	if got.Entrypoint != "sdk-cli" {
		t.Fatalf("Entrypoint = %q, want sdk-cli", got.Entrypoint)
	}
	if got.UserAgent != "claude-cli/2.2.0 (external, sdk-cli)" {
		t.Fatalf("UserAgent = %q, want derived Claude Code user agent", got.UserAgent)
	}
	if got.SessionMode != "per-request" {
		t.Fatalf("SessionMode = %q, want per-request fallback", got.SessionMode)
	}
	if got.CustomHeaders["X-Test"] != "value" || len(got.CustomHeaders) != 1 {
		t.Fatalf("CustomHeaders = %#v, want trimmed non-empty header only", got.CustomHeaders)
	}
}

func TestCleanClaudeIdentityFingerprintPreservesEmptyAutomaticFields(t *testing.T) {
	t.Parallel()

	got := CleanClaudeIdentityFingerprint(ClaudeIdentityFingerprintConfig{
		Enabled:    true,
		CLIVersion: " ",
		Entrypoint: " cli ",
	})

	if !got.Enabled {
		t.Fatal("Enabled = false, want true")
	}
	if got.CLIVersion != "" {
		t.Fatalf("CLIVersion = %q, want empty automatic field", got.CLIVersion)
	}
	if got.Entrypoint != "cli" {
		t.Fatalf("Entrypoint = %q, want trimmed custom field", got.Entrypoint)
	}
	if got.UserAgent != "" {
		t.Fatalf("UserAgent = %q, want empty automatic field", got.UserAgent)
	}
}

func TestDefaultGeminiIdentityFingerprint(t *testing.T) {
	t.Parallel()

	got := DefaultGeminiIdentityFingerprint()

	if !got.Enabled {
		t.Fatal("Enabled = false, want true by default")
	}
	if got.UserAgent != "google-api-nodejs-client/9.15.1" {
		t.Fatalf("UserAgent = %q, want Gemini CLI default", got.UserAgent)
	}
	if got.APIClient != "gl-node/22.17.0" {
		t.Fatalf("APIClient = %q, want gl-node default", got.APIClient)
	}
	if got.ClientMetadata != "ideType=IDE_UNSPECIFIED,platform=PLATFORM_UNSPECIFIED,pluginType=GEMINI" {
		t.Fatalf("ClientMetadata = %q, want Gemini CLI metadata", got.ClientMetadata)
	}
}

func TestDefaultXAIIdentityFingerprint(t *testing.T) {
	t.Parallel()

	got := DefaultXAIIdentityFingerprint()

	if !got.Enabled {
		t.Fatal("Enabled = false, want true by default")
	}
	if got.UserAgent != "grok-shell/1.0.77 (macos; aarch64)" {
		t.Fatalf("UserAgent = %q, want Grok shell default", got.UserAgent)
	}
	if got.ClientIdentifier != "grok-shell" {
		t.Fatalf("ClientIdentifier = %q, want grok-shell", got.ClientIdentifier)
	}
	if got.ClientVersion != "1.0.77" {
		t.Fatalf("ClientVersion = %q, want 1.0.77", got.ClientVersion)
	}
}

func TestSanitizeIdentityFingerprintDefaultsProvidersEnabled(t *testing.T) {
	t.Parallel()

	cfg := &Config{}
	cfg.SanitizeIdentityFingerprint()

	if !cfg.IdentityFingerprint.Codex.Enabled ||
		!cfg.IdentityFingerprint.Claude.Enabled ||
		!cfg.IdentityFingerprint.Gemini.Enabled ||
		!cfg.IdentityFingerprint.XAI.Enabled {
		t.Fatalf("IdentityFingerprint = %#v, want all providers enabled by default", cfg.IdentityFingerprint)
	}
}

func TestNormalizeIdentityFingerprintConfigPreservesExplicitDisabledProvider(t *testing.T) {
	t.Parallel()

	var cfg IdentityFingerprintConfig
	if err := json.Unmarshal([]byte(`{"xai":{"enabled":false},"gemini":{}}`), &cfg); err != nil {
		t.Fatalf("Unmarshal identity fingerprint: %v", err)
	}

	got := NormalizeIdentityFingerprintConfig(cfg)

	if got.XAI.Enabled {
		t.Fatalf("XAI.Enabled = true, want explicit false preserved")
	}
	if !got.Gemini.Enabled {
		t.Fatalf("Gemini.Enabled = false, want missing enabled to default true")
	}
	if !got.Codex.Enabled || !got.Claude.Enabled {
		t.Fatalf("IdentityFingerprint = %#v, want omitted providers enabled by default", got)
	}
}
