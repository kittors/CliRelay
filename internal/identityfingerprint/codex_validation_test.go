package identityfingerprint

import (
	"net/http"
	"testing"
	"time"
)

func TestValidateCodexClientIdentityRejectsSpoofedOSAndAncientVersions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		ua         string
		version    string
		wantOK     bool
		wantReason string
	}{
		{
			name:       "spoofed windows 15.7.2 with 0.80.0",
			ua:         "codex_cli_rs/0.80.0 (Windows 15.7.2; x86_64) Terminal",
			version:    "0.80.0",
			wantOK:     false,
			wantReason: "untrustworthy_os_version",
		},
		{
			name:       "spoofed windows 15.7.2 even with recent version",
			ua:         "codex_cli_rs/0.171.0 (Windows 15.7.2; x86_64) Terminal",
			version:    "0.171.0",
			wantOK:     false,
			wantReason: "untrustworthy_os_version",
		},
		{
			name:       "ancient version below floor",
			ua:         "codex_cli_rs/0.80.0 (Windows 10.0.26200; x86_64) Terminal",
			version:    "0.80.0",
			wantOK:     false,
			wantReason: "version_below_floor",
		},
		{
			name:    "valid windows 10 codex desktop",
			ua:      "Codex Desktop/0.171.0-alpha.13.2 (Windows 10.0.26200; x86_64) unknown (Codex Desktop; 26.1120.41243)",
			version: "0.171.0",
			wantOK:  true,
		},
		{
			name:    "valid windows 11 codex cli",
			ua:      "codex_cli_rs/0.149.1 (Windows 11.0.26100; x86_64) WindowsTerminal",
			version: "0.149.1",
			wantOK:  true,
		},
		{
			name:    "valid macos codex desktop",
			ua:      "Codex Desktop/0.171.0-alpha.13.2 (Mac OS 27.3.0; arm64) unknown (Codex Desktop; 26.1120.41243)",
			version: "0.171.0",
			wantOK:  true,
		},
		{
			name:    "valid ubuntu codex cli",
			ua:      "codex_cli_rs/0.169.0 (Ubuntu 24.4.0; x86_64) unknown",
			version: "0.169.0",
			wantOK:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ok, reason := ValidateCodexClientIdentity(tt.ua, tt.version)
			if ok != tt.wantOK || reason != tt.wantReason {
				t.Fatalf("ValidateCodexClientIdentity(%q, %q) = (%v, %q), want (%v, %q)", tt.ua, tt.version, ok, reason, tt.wantOK, tt.wantReason)
			}
		})
	}
}

func TestExtractCodexObservationDropsSpoofedWrapper(t *testing.T) {
	t.Parallel()

	headers := http.Header{}
	headers.Set("User-Agent", "codex_cli_rs/0.80.0 (Windows 15.7.2; x86_64) Terminal")
	headers.Set("Originator", "codex_cli_rs")

	if obs, ok := ExtractObservation(LearnInput{
		Provider:   ProviderCodex,
		AccountKey: "acct-1",
		Headers:    headers,
	}); ok {
		t.Fatalf("spoofed codex_cli_rs/0.80.0 Windows 15.7.2 must not be learned, got %+v", obs)
	}
}

func TestSelectCodexProfileSkipsHistoricalSpoofedCLIRecord(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	profiles := []LearnedRecord{
		{
			Provider:      ProviderCodex,
			AccountKey:    "acct-1",
			ProfileKey:    "codex_cli_rs",
			ProfileFamily: ProfileFamilyCLI,
			Version:       "0.80.0",
			LastSeenAt:    now,
			Fields: map[string]string{
				FieldUserAgent:       "codex_cli_rs/0.80.0 (Windows 15.7.2; x86_64) Terminal",
				FieldCodexOriginator: "codex_cli_rs",
				FieldCodexVersion:    "0.80.0",
			},
		},
		{
			Provider:      ProviderCodex,
			AccountKey:    "acct-1",
			ProfileKey:    ProfileKeyCodexDesktop,
			ProfileFamily: ProfileFamilyDesktop,
			Version:       "0.171.0",
			LastSeenAt:    now.Add(-time.Minute),
			Fields: map[string]string{
				FieldUserAgent:          "Codex Desktop/0.171.0-alpha.13.2 (Windows 10.0.26200; x86_64) unknown (Codex Desktop; 26.1120.41243)",
				FieldCodexOriginator:    "Codex Desktop",
				FieldCodexVersion:       "0.171.0",
				FieldCodexWebsocketBeta: "responses_websockets=2026-02-06",
			},
		},
	}

	if eligible, reason := CodexProfileOutboundEligibility(&profiles[0]); eligible || reason != "untrustworthy_os_version" {
		t.Fatalf("spoofed CLI eligibility = (%v, %q), want (false, untrustworthy_os_version)", eligible, reason)
	}

	selection := SelectCodexProfile(profiles, AccountPolicy{
		Provider:   ProviderCodex,
		AccountKey: "acct-1",
		Strategy:   AccountStrategyCLIPreferred,
	})
	if selection.Profile == nil || selection.Profile.ProfileKey != ProfileKeyCodexDesktop {
		t.Fatalf("cli_preferred selected %+v, want fallback to healthy codex_desktop", selection)
	}
}
