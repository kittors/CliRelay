package postgres

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// Codes and sign-ups of the previous build carried one amount. The code goes on
// giving it, and what was given stays on the books. As above, the migration is
// replayed on a database put back to what that build had.
func TestInviteAmountsBecomeRules(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("CLIRELAY_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("CLIRELAY_POSTGRES_TEST_DSN is not set")
	}
	ctx := context.Background()
	db := newDisposableMigratedDB(t, ctx, dsn, "invite_rules")
	const tenant = `'00000000-0000-0000-0000-000000000001'`
	for _, statement := range []string{
		`DROP TABLE signup_rewards`,
		`DROP INDEX uq_signup_invite_codes_owner`,
		`ALTER TABLE signup_invite_codes DROP COLUMN owner_id, DROP COLUMN terms, ADD COLUMN reward_usd DOUBLE PRECISION NOT NULL DEFAULT 0`,
		`ALTER TABLE signup_records ADD COLUMN reward_usd DOUBLE PRECISION NOT NULL DEFAULT 0`,
		`INSERT INTO signup_invite_codes (id, tenant_id, code, code_key, reward_usd) VALUES ('rich', ` + tenant + `, 'RICH', 'RICH', 2.5), ('poor', ` + tenant + `, 'POOR', 'POOR', 0)`,
		`INSERT INTO signup_records (id, tenant_id, end_user_id, email, email_key, invite_code_id, invite_code, reward_usd, created_at)
		 VALUES ('ann', ` + tenant + `, 'u1', 'ann@example.test', 'ann@example.test', 'rich', 'RICH', 2.5, now()), ('bob', ` + tenant + `, 'u2', 'bob@example.test', 'bob@example.test', '', '', 0, now())`,
		`INSERT INTO runtime_settings (tenant_id, setting_key, payload, updated_at) VALUES (` + tenant + `, 'portal-registration-home', '{}', '')`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if err := ApplyMigrations(ctx, db, []Migration{{Version: "test_invite_rules", SQL: inviteRulesSQL}}); err != nil {
		t.Fatalf("replay migration: %v", err)
	}
	type rule struct {
		To, When, Give string
		WhenParams     map[string]float64 `json:"when_params"`
		GiveParams     map[string]float64 `json:"give_params"`
	}
	expect := func(got rule) {
		t.Helper()
		if got.To != "invitee" || got.When != "signup" || got.Give != "credit" || got.WhenParams == nil || got.GiveParams["usd"] != 2.5 {
			t.Fatalf("rule = %+v", got)
		}
	}
	var stored string
	if err := db.QueryRowContext(ctx, `SELECT terms FROM signup_invite_codes WHERE id = 'rich' AND owner_id = ''`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	var terms struct{ Rules []rule }
	if err := json.Unmarshal([]byte(stored), &terms); err != nil || len(terms.Rules) != 1 {
		t.Fatalf("terms = %s, %v", stored, err)
	}
	expect(terms.Rules[0])
	if err := db.QueryRowContext(ctx, `SELECT terms FROM signup_invite_codes WHERE id = 'poor'`).Scan(&stored); err != nil || stored != "{}" {
		t.Fatalf("a code that gave nothing promises %s, %v", stored, err)
	}
	var user, status string
	var amount float64
	if err := db.QueryRowContext(ctx, `SELECT user_id, status, amount_usd, rule FROM signup_rewards WHERE settled_at IS NOT NULL`).Scan(&user, &status, &amount, &stored); err != nil {
		t.Fatal(err)
	}
	var given rule
	if err := json.Unmarshal([]byte(stored), &given); err != nil || user != "u1" || status != "granted" || amount != 2.5 {
		t.Fatalf("reward = %s %s %v %s, %v", user, status, amount, stored, err)
	}
	expect(given)
	var rewards, home int
	if err := db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM signup_rewards), (SELECT COUNT(*) FROM runtime_settings WHERE setting_key = 'portal-registration-home')`).Scan(&rewards, &home); err != nil || rewards != 1 || home != 0 {
		t.Fatalf("%d rewards, %d rows of the old setting, %v", rewards, home, err)
	}
}
