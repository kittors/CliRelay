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
  access_policy     TEXT NOT NULL DEFAULT '{}'
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_api_keys_id ON api_keys(id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_api_keys_key ON api_keys(key);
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
	migrateColumns(db)
	backfillIDs(db)
	backfillNames(db)
	// One-time repair: soft-delete used to leave the original secret in place.
	// Tombstone those rows so deleted keys cannot be re-enabled and reused.
	// Intentional disable (power toggle) is the same disabled=1 bit; after this
	// repair, only DELETE path tombstones. Operators who only disabled a key
	// lose re-enable-with-same-secret once — create a new key instead.
	tombstoneStaleDisabledOwnedSecrets(db)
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

// tombstoneStaleDisabledOwnedSecrets invalidates secrets for already soft-deleted
// owned keys that still hold their original plaintext (pre-fix rows).
func tombstoneStaleDisabledOwnedSecrets(db *sql.DB) {
	if db == nil {
		return
	}
	rows, err := db.Query(`
		SELECT id FROM api_keys
		WHERE disabled != 0
		  AND end_user_id IS NOT NULL AND trim(end_user_id) != ''
		  AND key NOT LIKE 'sk-deleted-%'
	`)
	if err != nil {
		log.Warnf("sqlite/apikey: list stale disabled owned secrets: %v", err)
		return
	}
	defer rows.Close()

	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			log.Warnf("sqlite/apikey: scan stale disabled owned secret: %v", err)
			return
		}
		id = strings.TrimSpace(id)
		if id != "" {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		log.Warnf("sqlite/apikey: iterate stale disabled owned secrets: %v", err)
		return
	}
	if len(ids) == 0 {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	fixed := 0
	for _, id := range ids {
		tombstone, genErr := newTombstoneSecret()
		if genErr != nil {
			log.Warnf("sqlite/apikey: tombstone secret: %v", genErr)
			return
		}
		res, execErr := db.Exec(`
			UPDATE api_keys SET key = ?, is_default = false, updated_at = ?
			WHERE id = ? AND disabled != 0 AND key NOT LIKE 'sk-deleted-%'
		`, tombstone, now, id)
		if execErr != nil {
			log.Warnf("sqlite/apikey: tombstone owned secret id=%s: %v", id, execErr)
			continue
		}
		if n, _ := res.RowsAffected(); n > 0 {
			fixed++
		}
	}
	if fixed > 0 {
		log.Infof("sqlite/apikey: invalidated secrets for %d soft-deleted owned keys", fixed)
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
