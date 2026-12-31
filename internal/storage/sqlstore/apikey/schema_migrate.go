package apikey

import (
	"database/sql"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/configsync"
	log "github.com/sirupsen/logrus"
)

const createAPIKeysTableSQL = `
CREATE TABLE IF NOT EXISTS api_keys (
  key               TEXT PRIMARY KEY NOT NULL,
  tenant_id         TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001',
  id                TEXT NOT NULL DEFAULT '',
  name              TEXT NOT NULL DEFAULT '',
  disabled          INTEGER NOT NULL DEFAULT 0,
  permission_profile_id TEXT NOT NULL DEFAULT '',
  daily_limit       INTEGER NOT NULL DEFAULT 0,
  total_quota       INTEGER NOT NULL DEFAULT 0,
  spending_limit    REAL NOT NULL DEFAULT 0,
  daily_spending_limit REAL NOT NULL DEFAULT 0,
  five_hour_spending_limit REAL NOT NULL DEFAULT 0,
  weekly_spending_limit REAL NOT NULL DEFAULT 0,
  monthly_spending_limit REAL NOT NULL DEFAULT 0,
  concurrency_limit INTEGER NOT NULL DEFAULT 0,
  rpm_limit         INTEGER NOT NULL DEFAULT 0,
  tpm_limit         INTEGER NOT NULL DEFAULT 0,
  allowed_models    TEXT NOT NULL DEFAULT '[]',
  allowed_channels  TEXT NOT NULL DEFAULT '[]',
  allowed_channel_groups TEXT NOT NULL DEFAULT '[]',
  system_prompt     TEXT NOT NULL DEFAULT '',
  created_at        TEXT NOT NULL DEFAULT '',
  updated_at        TEXT NOT NULL DEFAULT '',
  access_policy     TEXT NOT NULL DEFAULT '{}',
  pricing           TEXT NOT NULL DEFAULT '{}',
  bonus_requests    INTEGER NOT NULL DEFAULT 0,
  bonus_tokens      INTEGER NOT NULL DEFAULT 0
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_api_keys_id ON api_keys(id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_api_keys_key ON api_keys(key);
`

// createKeyTemplateTablesSQL is the SQLite form of the PostgreSQL migrations
// portalKeyTemplatesSQL and ownerRatesSQL (internal/storage/postgres), which say
// why the binding and the rate are not columns of api_keys.
const createKeyTemplateTablesSQL = `
CREATE TABLE IF NOT EXISTS portal_key_templates (
  id          TEXT PRIMARY KEY,
  tenant_id   TEXT NOT NULL,
  end_user_id TEXT NOT NULL,
  name        TEXT NOT NULL,
  policy      TEXT NOT NULL DEFAULT '{}',
  version     INTEGER NOT NULL DEFAULT 1,
  created_at  TEXT NOT NULL DEFAULT '',
  updated_at  TEXT NOT NULL DEFAULT '',
  pricing     TEXT NOT NULL DEFAULT '{}'
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_portal_key_templates_name ON portal_key_templates(end_user_id, LOWER(name));
CREATE TABLE IF NOT EXISTS portal_key_template_keys (
  key_id      TEXT PRIMARY KEY,
  template_id TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_portal_key_template_keys_template ON portal_key_template_keys(template_id);
CREATE TABLE IF NOT EXISTS portal_key_rates (
  key_id      TEXT PRIMARY KEY,
  end_user_id TEXT NOT NULL,
  pricing     TEXT NOT NULL
);
`

func InitTable(db *sql.DB) {
	if db == nil {
		return
	}
	// Whole-replace writes of this table bump its collection version.
	configsync.InitTables(db)
	if _, err := db.Exec(createAPIKeysTableSQL); err != nil {
		log.Errorf("sqlite/apikey: create api_keys table: %v", err)
	}
	if _, err := db.Exec(createKeyTemplateTablesSQL); err != nil {
		log.Errorf("sqlite/apikey: create portal key template tables: %v", err)
	}
	if _, err := db.Exec("ALTER TABLE portal_key_templates ADD COLUMN pricing TEXT NOT NULL DEFAULT '{}'"); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate") {
		log.Warnf("sqlite/apikey: migrate portal_key_templates column pricing: %v", err)
	}
	migrateColumns(db)
	backfillIDs(db)
	backfillNames(db)
}

func BackfillNames(db *sql.DB) {
	if db == nil {
		return
	}
	backfillNames(db)
}

func migrateColumns(db *sql.DB) {
	for _, col := range []struct {
		name       string
		definition string
	}{
		{name: "tenant_id", definition: "TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001'"},
		{name: "id", definition: "TEXT NOT NULL DEFAULT ''"},
		{name: "permission_profile_id", definition: "TEXT NOT NULL DEFAULT ''"},
		{name: "allowed_channels", definition: "TEXT NOT NULL DEFAULT '[]'"},
		{name: "allowed_channel_groups", definition: "TEXT NOT NULL DEFAULT '[]'"},
		{name: "daily_spending_limit", definition: "REAL NOT NULL DEFAULT 0"},
		{name: "five_hour_spending_limit", definition: "REAL NOT NULL DEFAULT 0"},
		{name: "weekly_spending_limit", definition: "REAL NOT NULL DEFAULT 0"},
		{name: "monthly_spending_limit", definition: "REAL NOT NULL DEFAULT 0"},
		{name: "end_user_id", definition: "TEXT"},
		{name: "is_default", definition: "INTEGER NOT NULL DEFAULT 0"},
		{name: "access_policy", definition: "TEXT NOT NULL DEFAULT '{}'"},
		{name: "pricing", definition: "TEXT NOT NULL DEFAULT '{}'"},
		{name: "bonus_requests", definition: "INTEGER NOT NULL DEFAULT 0"},
		{name: "bonus_tokens", definition: "INTEGER NOT NULL DEFAULT 0"},
	} {
		if _, err := db.Exec("ALTER TABLE api_keys ADD COLUMN " + col.name + " " + col.definition); err != nil {
			if !strings.Contains(strings.ToLower(err.Error()), "duplicate") {
				log.Warnf("sqlite/apikey: migrate api_keys column %s: %v", col.name, err)
			}
		}
	}
	if _, err := db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_api_keys_id ON api_keys(id)"); err != nil {
		log.Warnf("sqlite/apikey: ensure api_keys id index: %v", err)
	}
	if _, err := db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_api_keys_key ON api_keys(key)"); err != nil {
		log.Warnf("sqlite/apikey: ensure api_keys key index: %v", err)
	}
}

func backfillIDs(db *sql.DB) {
	rows, err := db.Query(`SELECT key FROM api_keys WHERE trim(coalesce(id, '')) = '' ORDER BY created_at ASC, key ASC`)
	if err != nil {
		log.Warnf("sqlite/apikey: query api_keys without id: %v", err)
		return
	}
	defer rows.Close()

	keys := make([]string, 0)
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err == nil && strings.TrimSpace(key) != "" {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return
	}

	tx, err := db.Begin()
	if err != nil {
		log.Warnf("sqlite/apikey: begin api_keys id backfill: %v", err)
		return
	}

	stmt, err := tx.Prepare(`UPDATE api_keys SET id = ?, updated_at = ? WHERE key = ? AND trim(coalesce(id, '')) = ''`)
	if err != nil {
		_ = tx.Rollback()
		log.Warnf("sqlite/apikey: prepare api_keys id backfill: %v", err)
		return
	}
	defer stmt.Close()

	now := time.Now().UTC().Format(time.RFC3339)
	for _, key := range keys {
		if _, err := stmt.Exec(uuid.NewString(), now, key); err != nil {
			_ = tx.Rollback()
			log.Warnf("sqlite/apikey: update api_keys id backfill for %s: %v", key, err)
			return
		}
	}

	if err := tx.Commit(); err != nil {
		log.Warnf("sqlite/apikey: commit api_keys id backfill: %v", err)
		return
	}

	log.Infof("sqlite/apikey: backfilled ids for %d api_keys", len(keys))
}

func backfillNames(db *sql.DB) {
	rows, err := db.Query(`SELECT key FROM api_keys WHERE trim(coalesce(name, '')) = '' ORDER BY created_at ASC, key ASC`)
	if err != nil {
		log.Warnf("sqlite/apikey: query unnamed api_keys: %v", err)
		return
	}
	defer rows.Close()

	keys := make([]string, 0)
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err == nil && strings.TrimSpace(key) != "" {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return
	}

	tx, err := db.Begin()
	if err != nil {
		log.Warnf("sqlite/apikey: begin api_keys name backfill: %v", err)
		return
	}

	stmt, err := tx.Prepare(`UPDATE api_keys SET name = ?, updated_at = ? WHERE key = ? AND trim(coalesce(name, '')) = ''`)
	if err != nil {
		_ = tx.Rollback()
		log.Warnf("sqlite/apikey: prepare api_keys name backfill: %v", err)
		return
	}
	defer stmt.Close()

	now := time.Now().UTC().Format(time.RFC3339)
	for idx, key := range keys {
		if _, err := stmt.Exec(DefaultAPIKeyName(idx), now, key); err != nil {
			_ = tx.Rollback()
			log.Warnf("sqlite/apikey: update api_keys name backfill for %s: %v", key, err)
			return
		}
	}

	if err := tx.Commit(); err != nil {
		log.Warnf("sqlite/apikey: commit api_keys name backfill: %v", err)
		return
	}

	log.Infof("sqlite/apikey: backfilled names for %d api_keys", len(keys))
}
