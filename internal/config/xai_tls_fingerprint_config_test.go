package config

import (
	"encoding/json"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/tlsfingerprint"
	"gopkg.in/yaml.v3"
)

func TestXAITLSFingerprintDefaultsToEnabledRustls(t *testing.T) {
	defaults := DefaultXAIIdentityFingerprint()
	if !defaults.TLSFingerprint.Enabled || defaults.TLSFingerprint.Profile != tlsfingerprint.ProfileRustls {
		t.Fatalf("DefaultXAIIdentityFingerprint().TLSFingerprint = %+v, want enabled rustls", defaults.TLSFingerprint)
	}

	normalized := NormalizeIdentityFingerprintConfig(IdentityFingerprintConfig{})
	if !normalized.XAI.TLSFingerprint.Enabled || normalized.XAI.TLSFingerprint.Profile != tlsfingerprint.ProfileRustls {
		t.Fatalf("NormalizeIdentityFingerprintConfig empty XAI TLS = %+v, want enabled rustls", normalized.XAI.TLSFingerprint)
	}
	if normalized.Codex.TLSFingerprint.Enabled {
		t.Fatalf("Codex TLS fingerprint must remain disabled by default, got %+v", normalized.Codex.TLSFingerprint)
	}
}

func TestXAITLSFingerprintHonorsExplicitDisableAndProfileRoundTrip(t *testing.T) {
	rawYAML := []byte(`
enabled: true
tls-fingerprint:
  enabled: false
`)
	var fromYAML XAIIdentityFingerprintConfig
	if err := yaml.Unmarshal(rawYAML, &fromYAML); err != nil {
		t.Fatalf("yaml unmarshal: %v", err)
	}
	norm := NormalizeXAIIdentityFingerprint(fromYAML)
	if norm.TLSFingerprint.Enabled {
		t.Fatalf("explicitly disabled xAI TLS fingerprint was re-enabled: %+v", norm.TLSFingerprint)
	}

	rawJSON := []byte(`{"enabled":true,"tls-fingerprint":{"enabled":true,"profile":"chrome"}}`)
	var fromJSON XAIIdentityFingerprintConfig
	if err := json.Unmarshal(rawJSON, &fromJSON); err != nil {
		t.Fatalf("json unmarshal: %v", err)
	}
	normJSON := NormalizeXAIIdentityFingerprint(fromJSON)
	if !normJSON.TLSFingerprint.Enabled || normJSON.TLSFingerprint.Profile != tlsfingerprint.ProfileChrome {
		t.Fatalf("JSON round-trip = %+v, want enabled chrome", normJSON.TLSFingerprint)
	}

	disabledJSON := []byte(`{"enabled":true,"tls-fingerprint":{"enabled":false}}`)
	var fromDisabledJSON XAIIdentityFingerprintConfig
	if err := json.Unmarshal(disabledJSON, &fromDisabledJSON); err != nil {
		t.Fatalf("json unmarshal disabled: %v", err)
	}
	if NormalizeXAIIdentityFingerprint(fromDisabledJSON).TLSFingerprint.Enabled {
		t.Fatal("JSON explicit enabled:false must not be overridden")
	}
}

func TestXAILegacyDefaultDetectionAndRustlsValidation(t *testing.T) {
	if got := CleanTLSFingerprint(TLSFingerprintConfig{Enabled: true, Profile: "  RuStLs "}); got.Profile != tlsfingerprint.ProfileRustls {
		t.Fatalf("CleanTLSFingerprint(rustls) = %+v", got)
	}
	if !xaiLegacyDefaultDisabled(XAIIdentityFingerprintConfig{}) {
		t.Fatal("empty legacy XAI config must be detected as legacy default disabled")
	}
	withTLS := XAIIdentityFingerprintConfig{TLSFingerprint: TLSFingerprintConfig{Enabled: true, Profile: tlsfingerprint.ProfileRustls}}
	if xaiLegacyDefaultDisabled(withTLS) {
		t.Fatal("explicitly configured XAI TLS fingerprint must not be discarded as legacy")
	}
}
