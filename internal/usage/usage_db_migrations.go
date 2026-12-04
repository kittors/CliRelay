package usage

import (
	"database/sql"
	"fmt"
	"slices"
	"sort"
	"strings"

	log "github.com/sirupsen/logrus"
)

const createTableSQL = `
CREATE TABLE IF NOT EXISTS request_logs (
  tenant_id        TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001',
  id               INTEGER PRIMARY KEY AUTOINCREMENT,
  timestamp        DATETIME NOT NULL,
  api_key          TEXT NOT NULL DEFAULT '',
  api_key_id       TEXT NOT NULL DEFAULT '',
  auth_subject_id  TEXT NOT NULL DEFAULT '',
  model            TEXT NOT NULL DEFAULT '',
  thinking_level   TEXT NOT NULL DEFAULT '',
  upstream_model   TEXT NOT NULL DEFAULT '',
  vision_fallback_model TEXT NOT NULL DEFAULT '',
  source           TEXT NOT NULL DEFAULT '',
  channel_name     TEXT NOT NULL DEFAULT '',
  auth_index       TEXT NOT NULL DEFAULT '',
  failed           INTEGER NOT NULL DEFAULT 0,
  streaming        INTEGER NOT NULL DEFAULT 0,
  latency_ms       INTEGER NOT NULL DEFAULT 0,
  first_token_ms   INTEGER NOT NULL DEFAULT 0,
  input_tokens     INTEGER NOT NULL DEFAULT 0,
  output_tokens    INTEGER NOT NULL DEFAULT 0,
  reasoning_tokens INTEGER NOT NULL DEFAULT 0,
  cached_tokens    INTEGER NOT NULL DEFAULT 0,
  total_tokens     INTEGER NOT NULL DEFAULT 0,
  input_content    TEXT NOT NULL DEFAULT '',
  output_content   TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS request_log_content (
  tenant_id        TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001',
  log_id           INTEGER PRIMARY KEY,
  timestamp        DATETIME NOT NULL,
  compression      TEXT NOT NULL DEFAULT 'zstd',
  input_content    BLOB NOT NULL DEFAULT X'',
  output_content   BLOB NOT NULL DEFAULT X'',
  detail_content   BLOB NOT NULL DEFAULT X'',
  session_id       TEXT NOT NULL DEFAULT '',
  bodies_stripped  INTEGER NOT NULL DEFAULT 0,
  FOREIGN KEY(log_id) REFERENCES request_logs(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_logs_timestamp ON request_logs(timestamp DESC);
CREATE INDEX IF NOT EXISTS idx_logs_api_key ON request_logs(api_key);
CREATE INDEX IF NOT EXISTS idx_logs_api_key_timestamp ON request_logs(api_key, timestamp DESC);
CREATE INDEX IF NOT EXISTS idx_logs_model ON request_logs(model);
CREATE INDEX IF NOT EXISTS idx_logs_failed ON request_logs(failed);
CREATE INDEX IF NOT EXISTS idx_logs_auth_index ON request_logs(auth_index);
CREATE INDEX IF NOT EXISTS idx_log_content_timestamp ON request_log_content(timestamp DESC);

CREATE TABLE IF NOT EXISTS auth_file_quota_snapshots (
	  tenant_id    TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001',
  date_key      TEXT NOT NULL,
  auth_index    TEXT NOT NULL,
  auth_subject_id TEXT NOT NULL DEFAULT '',
  provider      TEXT NOT NULL DEFAULT '',
  quota_key     TEXT NOT NULL,
  percent       REAL,
  recorded_at   DATETIME NOT NULL,
	  PRIMARY KEY (tenant_id, date_key, auth_index, quota_key)
);

CREATE INDEX IF NOT EXISTS idx_quota_snapshots_date ON auth_file_quota_snapshots(date_key);
CREATE INDEX IF NOT EXISTS idx_quota_snapshots_auth ON auth_file_quota_snapshots(auth_index);

CREATE TABLE IF NOT EXISTS auth_file_quota_snapshot_points (
	  tenant_id      TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001',
  id             INTEGER PRIMARY KEY AUTOINCREMENT,
  recorded_at    DATETIME NOT NULL,
  auth_index     TEXT NOT NULL,
  auth_subject_id TEXT NOT NULL DEFAULT '',
  provider       TEXT NOT NULL DEFAULT '',
  quota_key      TEXT NOT NULL,
  quota_label    TEXT NOT NULL DEFAULT '',
  percent        REAL,
  reset_at       DATETIME,
  window_seconds INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_quota_snapshot_points_auth_time ON auth_file_quota_snapshot_points(auth_index, recorded_at);
CREATE INDEX IF NOT EXISTS idx_quota_snapshot_points_auth_key_time ON auth_file_quota_snapshot_points(auth_index, quota_key, recorded_at);

CREATE TABLE IF NOT EXISTS auth_subject_quota_cycles (
	  tenant_id       TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001',
  subject_id       TEXT NOT NULL,
  auth_index       TEXT NOT NULL DEFAULT '',
  provider         TEXT NOT NULL DEFAULT '',
  quota_key        TEXT NOT NULL,
  cycle_start_at   DATETIME NOT NULL,
  reset_at         DATETIME NOT NULL,
  window_seconds   INTEGER NOT NULL DEFAULT 0,
  last_verified_at DATETIME NOT NULL,
	  PRIMARY KEY (tenant_id, subject_id, quota_key)
);

CREATE INDEX IF NOT EXISTS idx_auth_subject_quota_cycles_subject_window
  ON auth_subject_quota_cycles(subject_id, window_seconds, last_verified_at);
`

// migrateContentColumns adds input_content/output_content columns to an
// existing request_logs table that was created before this feature.
func migrateContentColumns(db *sql.DB) {
	for _, col := range []string{"input_content", "output_content"} {
		_, err := db.Exec(fmt.Sprintf("ALTER TABLE request_logs ADD COLUMN %s TEXT NOT NULL DEFAULT ''", col))
		if err != nil {
			// "duplicate column name" is expected when already migrated
			if !strings.Contains(err.Error(), "duplicate") {
				log.Warnf("usage: migrate column %s: %v", col, err)
			}
		}
	}
}

// migrateCostColumn adds cost column to an existing request_logs table.
func migrateCostColumn(db *sql.DB) {
	_, err := db.Exec("ALTER TABLE request_logs ADD COLUMN cost REAL NOT NULL DEFAULT 0")
	if err != nil {
		if !strings.Contains(err.Error(), "duplicate") {
			log.Warnf("usage: migrate column cost: %v", err)
		}
	}
}

// migrateApiKeyNameColumn adds api_key_name column to an existing request_logs table.
// This stores the display name of the API key at the time of the request, so that
// the name is preserved even if the key is later deleted.
func migrateApiKeyNameColumn(db *sql.DB) {
	_, err := db.Exec("ALTER TABLE request_logs ADD COLUMN api_key_name TEXT NOT NULL DEFAULT ''")
	if err != nil {
		if !strings.Contains(err.Error(), "duplicate") {
			log.Warnf("usage: migrate column api_key_name: %v", err)
		}
	}
}

func migrateAPIKeyIDColumn(db *sql.DB) {
	_, err := db.Exec("ALTER TABLE request_logs ADD COLUMN api_key_id TEXT NOT NULL DEFAULT ''")
	if err != nil {
		if !strings.Contains(err.Error(), "duplicate") {
			log.Warnf("usage: migrate column api_key_id: %v", err)
		}
	}
	if _, err := db.Exec("CREATE INDEX IF NOT EXISTS idx_logs_api_key_id ON request_logs(api_key_id)"); err != nil {
		log.Warnf("usage: create idx_logs_api_key_id: %v", err)
	}
}

func ensureRequestLogLookupIndexes(db *sql.DB) {
	for _, stmt := range []string{
		"CREATE INDEX IF NOT EXISTS idx_logs_api_key_timestamp ON request_logs(api_key, timestamp DESC)",
		"CREATE INDEX IF NOT EXISTS idx_logs_api_key_id_timestamp ON request_logs(api_key_id, timestamp DESC)",
		"CREATE INDEX IF NOT EXISTS idx_logs_api_key_chart_cover ON request_logs(api_key, api_key_id, timestamp DESC, model, failed, input_tokens, output_tokens, total_tokens, cost, cached_tokens)",
		"CREATE INDEX IF NOT EXISTS idx_logs_api_key_id_chart_cover ON request_logs(api_key_id, timestamp DESC, model, failed, input_tokens, output_tokens, total_tokens, cost, cached_tokens)",
		// AI Accounts entity-stats / auth-file-trend: tenant + auth identity + time.
		"CREATE INDEX IF NOT EXISTS idx_logs_tenant_auth_index_timestamp ON request_logs(tenant_id, auth_index, timestamp DESC)",
		"CREATE INDEX IF NOT EXISTS idx_logs_tenant_auth_subject_timestamp ON request_logs(tenant_id, auth_subject_id, timestamp DESC)",
	} {
		if _, err := db.Exec(stmt); err != nil {
			log.Warnf("usage: create request log lookup index: %v", err)
		}
	}
}

func migrateAuthSubjectIDColumns(db *sql.DB) {
	for _, stmt := range []string{
		"ALTER TABLE request_logs ADD COLUMN auth_subject_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE auth_file_quota_snapshots ADD COLUMN auth_subject_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE auth_file_quota_snapshot_points ADD COLUMN auth_subject_id TEXT NOT NULL DEFAULT ''",
	} {
		if _, err := db.Exec(stmt); err != nil {
			if !strings.Contains(err.Error(), "duplicate") {
				log.Warnf("usage: migrate auth subject column: %v", err)
			}
		}
	}
	for _, stmt := range []string{
		"CREATE INDEX IF NOT EXISTS idx_logs_auth_subject_id ON request_logs(auth_subject_id)",
		"CREATE INDEX IF NOT EXISTS idx_quota_snapshots_subject ON auth_file_quota_snapshots(auth_subject_id)",
		"CREATE INDEX IF NOT EXISTS idx_quota_snapshot_points_subject_time ON auth_file_quota_snapshot_points(auth_subject_id, recorded_at)",
	} {
		if _, err := db.Exec(stmt); err != nil {
			log.Warnf("usage: create auth subject index: %v", err)
		}
	}
	if _, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS auth_subject_quota_cycles (
		  tenant_id       TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001',
		  subject_id       TEXT NOT NULL,
		  auth_index       TEXT NOT NULL DEFAULT '',
		  provider         TEXT NOT NULL DEFAULT '',
		  quota_key        TEXT NOT NULL,
		  cycle_start_at   DATETIME NOT NULL,
		  reset_at         DATETIME NOT NULL,
		  window_seconds   INTEGER NOT NULL DEFAULT 0,
		  last_verified_at DATETIME NOT NULL,
		  PRIMARY KEY (tenant_id, subject_id, quota_key)
		)
	`); err != nil {
		log.Warnf("usage: create auth_subject_quota_cycles table: %v", err)
	}
	if _, err := db.Exec(`
		CREATE INDEX IF NOT EXISTS idx_auth_subject_quota_cycles_subject_window
		ON auth_subject_quota_cycles(subject_id, window_seconds, last_verified_at)
	`); err != nil {
		log.Warnf("usage: create idx_auth_subject_quota_cycles_subject_window: %v", err)
	}
}

func migrateRequestLogTenantColumns(db *sql.DB) {
	for _, table := range []string{"request_logs", "request_log_content"} {
		_, err := db.Exec("ALTER TABLE " + table + " ADD COLUMN tenant_id TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001'")
		if err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			log.Warnf("usage: migrate %s tenant_id: %v", table, err)
		}
	}
	for _, stmt := range []string{
		"CREATE INDEX IF NOT EXISTS idx_logs_tenant_timestamp ON request_logs(tenant_id, timestamp DESC)",
		"CREATE INDEX IF NOT EXISTS idx_logs_tenant_api_key_timestamp ON request_logs(tenant_id, api_key_id, timestamp DESC)",
	} {
		if _, err := db.Exec(stmt); err != nil {
			log.Warnf("usage: create tenant request log index: %v", err)
		}
	}
}

func migrateQuotaTenantColumns(db *sql.DB) {
	for _, table := range []string{"auth_file_quota_snapshots", "auth_file_quota_snapshot_points", "auth_subject_quota_cycles"} {
		_, err := db.Exec("ALTER TABLE " + table + " ADD COLUMN tenant_id TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001'")
		if err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			log.Warnf("usage: migrate %s tenant_id: %v", table, err)
		}
	}
	for _, stmt := range []string{
		"CREATE INDEX IF NOT EXISTS idx_quota_snapshots_tenant_date ON auth_file_quota_snapshots(tenant_id, date_key)",
		"CREATE INDEX IF NOT EXISTS idx_quota_points_tenant_auth_time ON auth_file_quota_snapshot_points(tenant_id, auth_index, recorded_at)",
		"CREATE INDEX IF NOT EXISTS idx_quota_cycles_tenant_subject ON auth_subject_quota_cycles(tenant_id, subject_id, last_verified_at)",
	} {
		if _, err := db.Exec(stmt); err != nil {
			log.Warnf("usage: create tenant quota index: %v", err)
		}
	}
}

func sqlitePrimaryKeyColumns(db *sql.DB, table string) ([]string, error) {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type column struct {
		name string
		pk   int
	}
	var columns []column
	for rows.Next() {
		var cid, notNull, pk int
		var name, columnType string
		var defaultValue any
		if err = rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			return nil, err
		}
		if pk > 0 {
			columns = append(columns, column{name: name, pk: pk})
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(columns, func(i, j int) bool { return columns[i].pk < columns[j].pk })
	result := make([]string, 0, len(columns))
	for _, item := range columns {
		result = append(result, item.name)
	}
	return result, nil
}

func migrateQuotaTenantPrimaryKeys(db *sql.DB) {
	for _, migration := range []struct {
		table   string
		wantPK  []string
		create  string
		columns string
		indexes []string
	}{
		{
			table:  "auth_file_quota_snapshots",
			wantPK: []string{"tenant_id", "date_key", "auth_index", "quota_key"},
			create: `CREATE TABLE auth_file_quota_snapshots_tenant_migration (
				tenant_id TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001',
				date_key TEXT NOT NULL, auth_index TEXT NOT NULL, auth_subject_id TEXT NOT NULL DEFAULT '',
				provider TEXT NOT NULL DEFAULT '', quota_key TEXT NOT NULL, percent REAL,
				recorded_at DATETIME NOT NULL, PRIMARY KEY (tenant_id, date_key, auth_index, quota_key))`,
			columns: "tenant_id,date_key,auth_index,auth_subject_id,provider,quota_key,percent,recorded_at",
			indexes: []string{
				"CREATE INDEX IF NOT EXISTS idx_quota_snapshots_date ON auth_file_quota_snapshots(date_key)",
				"CREATE INDEX IF NOT EXISTS idx_quota_snapshots_auth ON auth_file_quota_snapshots(auth_index)",
				"CREATE INDEX IF NOT EXISTS idx_quota_snapshots_subject ON auth_file_quota_snapshots(auth_subject_id)",
				"CREATE INDEX IF NOT EXISTS idx_quota_snapshots_tenant_date ON auth_file_quota_snapshots(tenant_id, date_key)",
			},
		},
		{
			table:  "auth_subject_quota_cycles",
			wantPK: []string{"tenant_id", "subject_id", "quota_key"},
			create: `CREATE TABLE auth_subject_quota_cycles_tenant_migration (
				tenant_id TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001',
				subject_id TEXT NOT NULL, auth_index TEXT NOT NULL DEFAULT '', provider TEXT NOT NULL DEFAULT '',
				quota_key TEXT NOT NULL, cycle_start_at DATETIME NOT NULL, reset_at DATETIME NOT NULL,
				window_seconds INTEGER NOT NULL DEFAULT 0, last_verified_at DATETIME NOT NULL,
				PRIMARY KEY (tenant_id, subject_id, quota_key))`,
			columns: "tenant_id,subject_id,auth_index,provider,quota_key,cycle_start_at,reset_at,window_seconds,last_verified_at",
			indexes: []string{
				"CREATE INDEX IF NOT EXISTS idx_auth_subject_quota_cycles_subject_window ON auth_subject_quota_cycles(subject_id, window_seconds, last_verified_at)",
				"CREATE INDEX IF NOT EXISTS idx_quota_cycles_tenant_subject ON auth_subject_quota_cycles(tenant_id, subject_id, last_verified_at)",
			},
		},
	} {
		currentPK, err := sqlitePrimaryKeyColumns(db, migration.table)
		if err != nil {
			log.Warnf("usage: inspect %s primary key: %v", migration.table, err)
			continue
		}
		if slices.Equal(currentPK, migration.wantPK) {
			continue
		}
		tx, err := db.Begin()
		if err != nil {
			log.Warnf("usage: begin %s tenant primary key migration: %v", migration.table, err)
			continue
		}
		migrationTable := migration.table + "_tenant_migration"
		if _, err = tx.Exec("DROP TABLE IF EXISTS " + migrationTable); err == nil {
			_, err = tx.Exec(migration.create)
		}
		if err == nil {
			_, err = tx.Exec("INSERT INTO " + migrationTable + " (" + migration.columns + ") SELECT " + migration.columns + " FROM " + migration.table)
		}
		if err == nil {
			_, err = tx.Exec("DROP TABLE " + migration.table)
		}
		if err == nil {
			_, err = tx.Exec("ALTER TABLE " + migrationTable + " RENAME TO " + migration.table)
		}
		for _, indexSQL := range migration.indexes {
			if err == nil {
				_, err = tx.Exec(indexSQL)
			}
		}
		if err != nil {
			_ = tx.Rollback()
			log.Warnf("usage: migrate %s tenant primary key: %v", migration.table, err)
			continue
		}
		if err = tx.Commit(); err != nil {
			log.Warnf("usage: commit %s tenant primary key migration: %v", migration.table, err)
		}
	}
}

// migrateFirstTokenColumn adds first_token_ms column to an existing request_logs table.
func migrateFirstTokenColumn(db *sql.DB) {
	_, err := db.Exec("ALTER TABLE request_logs ADD COLUMN first_token_ms INTEGER NOT NULL DEFAULT 0")
	if err != nil {
		if !strings.Contains(err.Error(), "duplicate") {
			log.Warnf("usage: migrate column first_token_ms: %v", err)
		}
	}
}

func migrateStreamingColumn(db *sql.DB) {
	_, err := db.Exec("ALTER TABLE request_logs ADD COLUMN streaming INTEGER NOT NULL DEFAULT 0")
	if err != nil {
		if !strings.Contains(err.Error(), "duplicate") {
			log.Warnf("usage: migrate column streaming: %v", err)
		}
	}
}
