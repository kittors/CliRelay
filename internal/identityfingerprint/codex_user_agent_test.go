package identityfingerprint

import (
	"net/http"
	"testing"
	"time"
)

func TestCodexUserAgentAtVersion(t *testing.T) {
	for _, tc := range []struct{ name, ua, want string }{
		{"cli", "codex_cli_rs/0.144.1 (Mac OS 26.5.2; arm64) iTerm.app/3.6.9", "codex_cli_rs/0.181.0 (Mac OS 26.5.2; arm64) iTerm.app/3.6.9"},
		{"repeated version", "codex_exec/0.179.0 (Mac OS 27.2.1; arm64) unknown (codex_exec; 0.179.0)", "codex_exec/0.181.0 (Mac OS 27.2.1; arm64) unknown (codex_exec; 0.181.0)"},
		{"repeated prerelease", "codex_exec/0.178.0-alpha.5 (Windows 10.0.26300; x86_64) dumb (codex_exec; 0.178.0-alpha.5)", "codex_exec/0.181.0 (Windows 10.0.26300; x86_64) dumb (codex_exec; 0.181.0)"},
		{"app version stays", "Codex Desktop/0.180.0-alpha.5.1 (Mac OS 15.6.1; arm64) unknown (Codex Desktop; 26.1218.102019)", "Codex Desktop/0.181.0 (Mac OS 15.6.1; arm64) unknown (Codex Desktop; 26.1218.102019)"},
		{"ide", "codex_vscode/0.179.0-alpha.5.1 (Mac OS 27.2.0; arm64) unknown (Cursor; 26.1215.41732)", "codex_vscode/0.181.0 (Mac OS 27.2.0; arm64) unknown (Cursor; 26.1215.41732)"},
		{"no machine", "codex_cli_rs/0.144.1", "codex_cli_rs/0.181.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := CodexUserAgentAtVersion(tc.ua, "0.181.0"); !ok || got != tc.want {
				t.Fatalf("got %q (%v), want %q", got, ok, tc.want)
			}
		})
	}
	for _, ua := range []string{"", "curl/8.7.1", "OpenAI/Python 1.2.3"} {
		if got, ok := CodexUserAgentAtVersion(ua, "0.181.0"); ok || got != ua {
			t.Fatalf("%q became %q (%v), want it reported as no Codex client", ua, got, ok)
		}
	}
}

// Callers of one account sit at different computers. What the account presents
// must stay one computer whose client only ever gets newer.
func TestCodexAccountKeepsOneMachineAcrossCallers(t *testing.T) {
	const beta = "X-Codex-Beta-Features"
	var record *LearnedRecord
	at := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	use := func(ua string, extra ...string) *LearnedRecord {
		t.Helper()
		headers := http.Header{"User-Agent": {ua}, "Originator": {"Codex Desktop"}}
		for i := 0; i+1 < len(extra); i += 2 {
			headers.Set(extra[i], extra[i+1])
		}
		at = at.Add(time.Minute)
		obs, ok := ExtractObservation(LearnInput{Provider: ProviderCodex, AccountKey: "acct", Headers: headers, ObservedAt: at})
		if !ok {
			t.Fatalf("%q was not learned", ua)
		}
		result := MergeObservation(record, obs)
		if result.Record == nil || !result.Record.LastSeenAt.Equal(at) {
			t.Fatalf("%q was not counted as a use: %+v", ua, result)
		}
		record = result.Record
		return record
	}
	expect := func(step, ua, version string) {
		t.Helper()
		if got := record.Fields[FieldUserAgent]; got != ua {
			t.Fatalf("%s: User-Agent = %q, want %q", step, got, ua)
		}
		if record.Version != version || record.Fields[FieldCodexVersion] != version {
			t.Fatalf("%s: version = %q / %q, want %q", step, record.Version, record.Fields[FieldCodexVersion], version)
		}
	}

	const mac = "Codex Desktop/0.180.0-alpha.5.1 (Mac OS 27.0.1; arm64) unknown (Codex Desktop; 26.1218.51550)"
	use(mac)
	expect("first caller", mac, "0.180.0")

	use("Codex Desktop/0.180.0-alpha.5.1 (Windows 10.0.26300; x86_64) unknown (Codex Desktop; 26.1218.51550)")
	expect("same release on Windows", mac, "0.180.0")
	use("Codex Desktop/0.179.0-alpha.9 (Mac OS 15.6.1; arm64) unknown (Codex Desktop; 26.1210.1)")
	expect("older release", mac, "0.180.0")

	use("Codex Desktop/0.180.0-alpha.5.1 (Windows 10.0.26300; x86_64) unknown (Codex Desktop; 26.1218.51550)", beta, "remote_compaction_v2")
	expect("missing field", mac, "0.180.0")
	if got := record.Fields[FieldCodexBetaFeatures]; got != "remote_compaction_v2" {
		t.Fatalf("beta features = %q, want the value the record lacked", got)
	}
	use(mac, beta, "something_else")
	if got := record.Fields[FieldCodexBetaFeatures]; got != "remote_compaction_v2" {
		t.Fatalf("beta features = %q, want them kept within one release", got)
	}

	use("Codex Desktop/0.180.0-alpha.5.1 (Windows 10.0.26300; x86_64) unknown (Codex Desktop; 26.1218.102019)")
	expect("newer app build", "Codex Desktop/0.180.0-alpha.5.1 (Mac OS 27.0.1; arm64) unknown (Codex Desktop; 26.1218.102019)", "0.180.0")
	use("Codex Desktop/0.180.0-alpha.10 (Windows 10.0.26300; x86_64) unknown (Codex Desktop; 26.1219.1)")
	expect("newer prerelease", "Codex Desktop/0.180.0-alpha.10 (Mac OS 27.0.1; arm64) unknown (Codex Desktop; 26.1219.1)", "0.180.0")
	use("Codex Desktop/0.180.0 (Mac OS 15.6.1; arm64) unknown (Codex Desktop; 26.1220.1)")
	expect("final release", "Codex Desktop/0.180.0 (Mac OS 27.0.1; arm64) unknown (Codex Desktop; 26.1220.1)", "0.180.0")
	use("Codex Desktop/0.180.0-alpha.11 (Mac OS 15.6.1; arm64) unknown (Codex Desktop; 26.1221.1)")
	expect("prerelease after its release", "Codex Desktop/0.180.0 (Mac OS 27.0.1; arm64) unknown (Codex Desktop; 26.1220.1)", "0.180.0")
	use("Codex Desktop/0.181.0-alpha.2 (Windows 10.0.26300; x86_64) unknown (Codex Desktop; 26.1225.7)")
	expect("next version", "Codex Desktop/0.181.0-alpha.2 (Mac OS 27.0.1; arm64) unknown (Codex Desktop; 26.1225.7)", "0.181.0")
}

func TestCodexIDEKeepsItsEditor(t *testing.T) {
	known, _ := parseCodexUserAgent("codex_vscode/0.179.0-alpha.5.1 (Mac OS 27.2.0; arm64) unknown (Cursor; 26.1215.41732)")
	obs, newer := codexObservationOnLearnedMachine(
		&LearnedRecord{Fields: map[string]string{FieldUserAgent: known.String()}},
		Observation{Fields: map[string]string{FieldUserAgent: "codex_vscode/0.180.0 (Ubuntu 24.4.0; x86_64) xterm-256color (VS Code; 26.1220.1)"}},
	)
	if want := "codex_vscode/0.180.0 (Mac OS 27.2.0; arm64) unknown (Cursor; 26.1220.1)"; !newer || obs.Fields[FieldUserAgent] != want {
		t.Fatalf("got %q (%v), want %q", obs.Fields[FieldUserAgent], newer, want)
	}
}

// A stored identity no client could have is not worth keeping.
func TestCodexAccountReplacesAnImplausibleMachine(t *testing.T) {
	const real = "codex_cli_rs/0.180.0 (Mac OS 27.2.1; arm64) unknown"
	record := &LearnedRecord{Provider: ProviderCodex, AccountKey: "acct", ProfileKey: "codex_cli_rs", Version: "0.180.0",
		Fields: map[string]string{FieldUserAgent: "codex_cli_rs/0.180.0 (Windows 15.7.2; x86_64) Terminal", FieldCodexOriginator: "codex_cli_rs"}}
	obs, ok := ExtractObservation(LearnInput{Provider: ProviderCodex, AccountKey: "acct", Headers: http.Header{"User-Agent": {real}, "Originator": {"codex_cli_rs"}}})
	if !ok {
		t.Fatal("client was not learned")
	}
	if got := MergeObservation(record, obs).Record.Fields[FieldUserAgent]; got != real {
		t.Fatalf("User-Agent = %q, want %q", got, real)
	}
}

func TestSelectCodexProfileDoesNotFollowTheLastCaller(t *testing.T) {
	learned := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	profile := func(key string, created, seen time.Duration) LearnedRecord {
		return LearnedRecord{Provider: ProviderCodex, AccountKey: "acct", ProfileKey: key, CreatedAt: learned.Add(created), LastSeenAt: learned.Add(seen),
			Fields: map[string]string{FieldUserAgent: key + "/0.180.0 (Mac OS 27.2.1; arm64) unknown", FieldCodexOriginator: key}}
	}
	for _, lastSeen := range [][2]time.Duration{{time.Hour, 2 * time.Hour}, {2 * time.Hour, time.Hour}} {
		selection := SelectCodexProfile([]LearnedRecord{
			profile("codex_exec", 0, lastSeen[0]), profile("codex_cli_rs", time.Minute, lastSeen[1]),
		}, AccountPolicy{AccountKey: "acct"})
		if selection.Profile == nil || selection.Profile.ProfileKey != "codex_exec" {
			t.Fatalf("selection = %+v, want the first profile learned", selection)
		}
	}
}
