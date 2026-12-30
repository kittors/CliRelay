package identityfingerprint

import (
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/grokclientver"
)

func TestXAIUserAgentAtCurrentReleaseKeepsProductsAndMachine(t *testing.T) {
	t.Cleanup(grokclientver.SetOfficialForTest("1.0.130"))
	for ua, want := range map[string]string{
		"grok-shell/1.0.77 (macos; aarch64)":                        "grok-shell/1.0.130 (macos; aarch64)",
		"grok-pager/1.0.106 grok-shell/1.0.106 (linux; x86_64)":     "grok-pager/1.0.130 grok-shell/1.0.130 (linux; x86_64)",
		"grok-shell/1.0.131 (macos; aarch64)":                       "grok-shell/1.0.131 (macos; aarch64)",
		"custom-agent/2.0 (macos; aarch64)":                         "custom-agent/2.0 (macos; aarch64)",
		"grok-desktop/1.0.90 grok-shell/1.0.90 (windows; x86_64) x": "grok-desktop/1.0.130 grok-shell/1.0.130 (windows; x86_64) x",
	} {
		if got := XAIUserAgentAtCurrentRelease(ua); got != want {
			t.Errorf("%q became %q, want %q", ua, got, want)
		}
	}
}

// An account keeps the Grok client and the computer it was first seen with.
// Callers bring others; only the release moves, with the stable CLI.
func TestXAIAccountKeepsItsClientAcrossCallers(t *testing.T) {
	t.Cleanup(grokclientver.SetOfficialForTest("1.0.130"))
	resolve := func(record *LearnedRecord) string {
		fp, effective := ResolveXAI(config.XAIIdentityFingerprintConfig{Enabled: true}, record)
		if fp.UserAgent != effective.Fields[FieldUserAgent].Value || fp.ClientVersion != effective.Fields[FieldXAIClientVersion].Value {
			t.Fatalf("the panel shows %v, requests carry %q %q", effective.Fields, fp.UserAgent, fp.ClientVersion)
		}
		return fp.UserAgent + "|" + fp.ClientIdentifier + "|" + fp.ClientVersion + "|" + XAIClientMode(effective)
	}
	pager := map[string]string{"User-Agent": "grok-pager/1.0.106 grok-shell/1.0.106 (macos; aarch64)", "X-Grok-Client-Identifier": "grok-pager", "X-Grok-Client-Version": "1.0.106"}
	record := observeXAI(t, nil, pager)
	want := "grok-pager/1.0.130 grok-shell/1.0.130 (macos; aarch64)|grok-pager|1.0.130|"
	if got := resolve(record); got != want {
		t.Fatalf("identity = %q, want %q", got, want)
	}

	record = observeXAI(t, record, map[string]string{"User-Agent": "grok-shell/1.0.125 (linux; x86_64)", "X-Grok-Client-Identifier": "grok-shell", "X-Grok-Client-Version": "1.0.125", "X-Grok-Client-Mode": "headless"})
	if got := resolve(record); got != want {
		t.Fatalf("after another caller: identity = %q, want %q", got, want)
	}

	pager["X-Grok-Client-Mode"] = "interactive"
	record = observeXAI(t, record, pager)
	if got := resolve(record); got != want+"interactive" {
		t.Fatalf("after the same client named its mode: identity = %q, want %q", got, want+"interactive")
	}
}
