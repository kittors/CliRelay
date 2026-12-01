package usage

import (
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
)

func TestPurgeUntrustworthyCodexFingerprints(t *testing.T) {
	initTestUsageDB(t, config.RequestLogStorageConfig{})

	seed := func(accountKey, profileKey, version, fieldsJSON string) {
		t.Helper()
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := getDB().Exec(`
			INSERT INTO identity_fingerprints (
				tenant_id, provider, account_key, profile_key, auth_subject_id,
				client_product, client_variant, version, fields_json, observed_headers_json,
				created_at, updated_at, last_seen_at
			) VALUES (?, 'codex', ?, ?, ?, 'codex', '', ?, ?, '{}', ?, ?, ?)
		`, systemTenantID, accountKey, profileKey, accountKey, version, fieldsJSON, now, now, now); err != nil {
			t.Fatal(err)
		}
	}

	seed("acct-1", "codex_cli_rs", "0.80.0", `{"originator":"codex_cli_rs","user-agent":"codex_cli_rs/0.80.0 (Windows 15.7.2; x86_64) Terminal","version":"0.80.0"}`)
	seed("acct-2", "codex_cli_rs", "0.80.0", `{"originator":"codex_cli_rs","user-agent":"codex_cli_rs/0.80.0 (Windows 10.0.26200; x86_64) Terminal","version":"0.80.0"}`)
	seed("acct-1", "codex_desktop", "0.171.0", `{"originator":"Codex Desktop","user-agent":"Codex Desktop/0.171.0-alpha.13.2 (Windows 10.0.26200; x86_64) unknown (Codex Desktop; 26.1120.41243)","version":"0.171.0"}`)
	seed("acct-3", "codex_work_desktop", "0.169.0", `{"originator":"codex_work_desktop","user-agent":"Codex Desktop/0.169.0-alpha.11.1 (Windows 10.0.26200; x86_64) unknown (Codex Desktop; 26.1111.21308)","version":"0.169.0"}`)

	purgeUntrustworthyCodexFingerprints(getDB())

	survivors := map[string]bool{}
	rows, err := getDB().Query(`SELECT account_key, profile_key FROM identity_fingerprints WHERE tenant_id = ? AND provider = 'codex'`, systemTenantID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var accountKey, profileKey string
		if err = rows.Scan(&accountKey, &profileKey); err != nil {
			t.Fatal(err)
		}
		survivors[accountKey+"/"+profileKey] = true
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}

	for _, purged := range []string{"acct-1/codex_cli_rs", "acct-2/codex_cli_rs"} {
		if survivors[purged] {
			t.Errorf("%s survived, want it purged", purged)
		}
	}
	for _, kept := range []string{"acct-1/codex_desktop", "acct-3/codex_work_desktop"} {
		if !survivors[kept] {
			t.Errorf("%s was purged, want it kept", kept)
		}
	}
}
