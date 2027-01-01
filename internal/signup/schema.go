package signup

import (
	"database/sql"
	"strings"
)

// sqliteTablesSQL mirrors signupSQL and inviteRulesSQL in
// internal/storage/postgres for databases the Postgres migrations do not run on.
const sqliteTablesSQL = `
CREATE TABLE IF NOT EXISTS signup_email_codes (
  tenant_id         TEXT NOT NULL,
  email_key         TEXT NOT NULL,
  email             TEXT NOT NULL,
  code_hash         TEXT NOT NULL DEFAULT '',
  attempts          INTEGER NOT NULL DEFAULT 0,
  sent_at           TIMESTAMP NOT NULL,
  expires_at        TIMESTAMP NOT NULL,
  window_started_at TIMESTAMP NOT NULL,
  window_sends      INTEGER NOT NULL DEFAULT 1,
  ticket_hash       TEXT NOT NULL DEFAULT '',
  ticket_expires_at TIMESTAMP,
  PRIMARY KEY (tenant_id, email_key)
);

CREATE TABLE IF NOT EXISTS signup_invite_codes (
  id          TEXT PRIMARY KEY,
  tenant_id   TEXT NOT NULL,
  code        TEXT NOT NULL,
  code_key    TEXT NOT NULL,
  owner_id    TEXT NOT NULL DEFAULT '',
  terms       TEXT NOT NULL DEFAULT '{}',
  note        TEXT NOT NULL DEFAULT '',
  max_uses    INTEGER NOT NULL DEFAULT 1 CHECK (max_uses >= 0),
  used_count  INTEGER NOT NULL DEFAULT 0 CHECK (used_count >= 0),
  expires_at  TIMESTAMP,
  enabled     INTEGER NOT NULL DEFAULT 1,
  created_by  TEXT NOT NULL DEFAULT '',
  created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_signup_invite_codes_key ON signup_invite_codes(tenant_id, code_key);
CREATE UNIQUE INDEX IF NOT EXISTS uq_signup_invite_codes_owner ON signup_invite_codes(tenant_id, owner_id) WHERE owner_id <> '';

CREATE TABLE IF NOT EXISTS signup_records (
  id                 TEXT PRIMARY KEY,
  tenant_id          TEXT NOT NULL,
  end_user_id        TEXT NOT NULL,
  email              TEXT NOT NULL,
  email_key          TEXT NOT NULL,
  email_verified     INTEGER NOT NULL DEFAULT 0,
  invite_code_id     TEXT NOT NULL DEFAULT '',
  invite_code        TEXT NOT NULL DEFAULT '',
  initial_credit_usd REAL NOT NULL DEFAULT 0,
  created_at         TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_signup_records_tenant_created ON signup_records(tenant_id, created_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS uq_signup_records_invite_email
  ON signup_records(tenant_id, invite_code_id, email_key) WHERE invite_code_id <> '';

CREATE TABLE IF NOT EXISTS signup_rewards (
  id         TEXT PRIMARY KEY,
  tenant_id  TEXT NOT NULL,
  record_id  TEXT NOT NULL,
  rule_index INTEGER NOT NULL,
  recipient  TEXT NOT NULL,
  user_id    TEXT NOT NULL,
  invitee_id TEXT NOT NULL,
  rule       TEXT NOT NULL,
  max_people INTEGER NOT NULL DEFAULT 0,
  max_usd    REAL NOT NULL DEFAULT 0,
  amount_usd REAL NOT NULL DEFAULT 0,
  status     TEXT NOT NULL,
  reason     TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMP NOT NULL,
  checked_at TIMESTAMP NOT NULL,
  settled_at TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_signup_rewards_rule ON signup_rewards(record_id, rule_index);
CREATE INDEX IF NOT EXISTS idx_signup_rewards_user ON signup_rewards(tenant_id, user_id, recipient, status);
CREATE INDEX IF NOT EXISTS idx_signup_rewards_pending ON signup_rewards(checked_at, id) WHERE status = 'pending';
`

// InitSQLiteTables creates the sign-up tables on a SQLite database, and the
// email columns of end_users when that table is there.
func InitSQLiteTables(db *sql.DB) error {
	if _, err := db.Exec(sqliteTablesSQL); err != nil {
		return err
	}
	for _, column := range []string{"email TEXT NOT NULL DEFAULT ''", "email_key TEXT NOT NULL DEFAULT ''", "email_verified_at TIMESTAMP"} {
		if _, err := db.Exec("ALTER TABLE end_users ADD COLUMN " + column); err != nil {
			message := strings.ToLower(err.Error())
			if strings.Contains(message, "no such table") {
				return nil
			}
			if !strings.Contains(message, "duplicate") {
				return err
			}
		}
	}
	_, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS uq_end_users_email_key ON end_users(email_key) WHERE email_key <> ''`)
	return err
}
