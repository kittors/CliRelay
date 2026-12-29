package postgres

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// The notices of the previous build become announcements, and a row nobody can
// read does not keep the server from starting. The migration is replayed under a
// throwaway version, because the shipped one has run before the fixture exists.
func TestNoticesBecomeAnnouncements(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("CLIRELAY_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("CLIRELAY_POSTGRES_TEST_DSN is not set")
	}
	ctx := context.Background()
	db := newDisposableMigratedDB(t, ctx, dsn, "announcements")
	settings := map[string]string{
		"00000000-0000-0000-0000-0000000000b1": `{"enabled":true,"notice":"  Maintenance ? tonight, 23:00  ","notice_at":"2026-12-28T10:00:00Z"}`,
		"00000000-0000-0000-0000-0000000000b2": `{"enabled":true,"notice":""}`,
		"00000000-0000-0000-0000-0000000000b3": `{"notice":`,
		"00000000-0000-0000-0000-0000000000b4": `{"notice":"undated"}`,
		"00000000-0000-0000-0000-0000000000b5": `{"notice":"badly dated","notice_at":"soon"}`,
	}
	for tenant, payload := range settings {
		if _, err := db.ExecContext(ctx, `INSERT INTO tenants (id, slug, name, type, expires_at) VALUES ($1, $2, $2, 'standard', now() + interval '1 day')`, tenant, "tenant-"+tenant[34:]); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO runtime_settings (tenant_id, setting_key, payload, updated_at) VALUES ($1, 'service-status', $2, '')`, tenant, payload); err != nil {
			t.Fatal(err)
		}
	}
	if err := ApplyMigrations(ctx, db, []Migration{{Version: "test_announcements", SQL: announcementsSQL}}); err != nil {
		t.Fatalf("replay migration: %v", err)
	}
	rows, err := db.QueryContext(ctx, `SELECT tenant_id::text, body, audience, level, account_ids, starts_at, revised_at FROM announcements WHERE ends_at IS NULL`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	got := map[string]string{}
	for rows.Next() {
		var tenant, body, audience, level, accounts string
		var starts, revised time.Time
		if err := rows.Scan(&tenant, &body, &audience, &level, &accounts, &starts, &revised); err != nil {
			t.Fatal(err)
		}
		if audience != "everyone" || level != "normal" || accounts != "[]" || !starts.Equal(revised) {
			t.Fatalf("%s: %s %s %s %s %s", body, audience, level, accounts, starts, revised)
		}
		if tenant[34:] == "b1" && !starts.Equal(time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)) {
			t.Fatalf("a user who has put the notice away would see it again: %s", starts)
		}
		got[tenant[34:]] = body
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["b1"] != "Maintenance ? tonight, 23:00" || got["b4"] != "undated" {
		t.Fatalf("announcements = %v", got)
	}
}
