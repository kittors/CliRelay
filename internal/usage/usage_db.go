package usage

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/contentmoderation"
	postgresstore "github.com/router-for-me/CLIProxyAPI/v6/internal/storage/postgres"
	log "github.com/sirupsen/logrus"
)

var (
	usageDBLifecycleMu sync.Mutex
	usageDB            *sql.DB
	usageReadDB        *sql.DB
	usageDBMu          sync.Mutex
	usageDBPath        string
	usageDriver        string
	usageLoc           *time.Location
)

// DatabaseStats summarizes the active runtime database for management telemetry.
type DatabaseStats struct {
	Driver    string
	SizeBytes int64
}

// InitDB opens an embedded database for tests. Production startup uses InitPostgres.
// Tests must register the sqlite driver (blank-import modernc.org/sqlite) before calling InitDB.
func InitDB(dbPath string, storageCfg config.RequestLogStorageConfig, loc *time.Location) error {
	usageDBLifecycleMu.Lock()
	defer usageDBLifecycleMu.Unlock()
	usageWriteLease.Lock()
	defer usageWriteLease.Unlock()

	usageDBMu.Lock()
	defer usageDBMu.Unlock()

	if usageDB != nil {
		return nil // already initialised
	}

	if loc == nil {
		loc = time.Local
	}
	usageLoc = loc

	log.Debugf("usage: opening test database at %s", dbPath)
	// NOTE: Do NOT use _journal_mode or _busy_timeout in the connection string.
	// Those are mattn/go-sqlite3 (CGO) conventions. modernc.org/sqlite ignores them,
	// causing data to stay in-memory without flushing to disk.
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return fmt.Errorf("usage: open sqlite: %w", err)
	}

	db.SetMaxOpenConns(1) // SQLite performs best with a single writer
	db.SetMaxIdleConns(1)

	// Verify connectivity with a timeout to avoid hanging on WAL recovery
	log.Debugf("usage: pinging database to verify connectivity")
	// Test-only ping is a bootstrap health check, not bound to a request lifecycle.
	// Use a timed root context so WAL recovery cannot block forever.
	pingCtx, pingCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer pingCancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return fmt.Errorf("usage: ping sqlite: %w", err)
	}

	// Set PRAGMAs explicitly via Exec because modernc.org/sqlite does NOT
	// support the _pragma=value connection-string syntax used by mattn/go-sqlite3.
	if _, err := db.Exec("PRAGMA busy_timeout = 5000"); err != nil {
		_ = db.Close()
		return fmt.Errorf("usage: set busy_timeout: %w", err)
	}
	if res, err := db.Exec("PRAGMA journal_mode = WAL"); err != nil {
		log.Warnf("usage: failed to enable WAL journal mode: %v (data may not persist correctly)", err)
	} else {
		log.Debugf("usage: journal_mode set (result: %v)", res)
	}
	// synchronous=NORMAL under WAL is safe (no corruption on power loss for
	// committed txns) and reduces fsync contention between the writer and readers.
	if _, err := db.Exec("PRAGMA synchronous = NORMAL"); err != nil {
		log.Warnf("usage: failed to set synchronous=NORMAL: %v", err)
	}

	// Open a separate read-only connection pool so management reads (QueryLogs,
	// QueryStats, QueryFilters, content queries) do not serialize behind the
	// single writer or maintenance ops (wal_checkpoint/VACUUM). WAL mode allows
	// concurrent readers alongside a writer, so reads stay responsive while inserts
	// or maintenance hold the write connection. WAL is persisted on the DB file by
	// the writer above, so the read-only handle opens in WAL mode automatically.
	readDB, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		_ = db.Close()
		return fmt.Errorf("usage: open sqlite read-only handle: %w", err)
	}
	// Readers can run concurrently with each other and with the writer under WAL.
	readDB.SetMaxOpenConns(4)
	readDB.SetMaxIdleConns(2)
	readDB.SetConnMaxLifetime(30 * time.Minute)
	if err := readDB.PingContext(pingCtx); err != nil {
		_ = db.Close()
		_ = readDB.Close()
		return fmt.Errorf("usage: ping sqlite read-only handle: %w", err)
	}

	return initOpenedDBLocked(db, readDB, dbPath, "sqlite", storageCfg, loc, true)
}

const (
	postgresMigrationTimeoutEnv     = "CLIRELAY_MIGRATION_TIMEOUT"
	defaultPostgresMigrationTimeout = 30 * time.Second
)

func postgresMigrationTimeout() (time.Duration, error) {
	raw, ok := os.LookupEnv(postgresMigrationTimeoutEnv)
	if !ok {
		return defaultPostgresMigrationTimeout, nil
	}
	timeout, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil {
		return 0, fmt.Errorf("usage: invalid %s %q: %w", postgresMigrationTimeoutEnv, raw, err)
	}
	if timeout <= 0 {
		return 0, fmt.Errorf("usage: invalid %s %q: duration must be greater than zero", postgresMigrationTimeoutEnv, raw)
	}
	return timeout, nil
}

func InitPostgres(pgCfg config.PostgresConfig, storageCfg config.RequestLogStorageConfig, loc *time.Location) error {
	migrationTimeout, err := postgresMigrationTimeout()
	if err != nil {
		return err
	}

	usageDBLifecycleMu.Lock()
	defer usageDBLifecycleMu.Unlock()
	usageWriteLease.Lock()
	defer usageWriteLease.Unlock()

	usageDBMu.Lock()
	defer usageDBMu.Unlock()

	if usageDB != nil {
		return nil
	}
	if loc == nil {
		loc = time.Local
	}
	db, err := postgresstore.OpenRuntimeDBWithMigrationTimeout(context.Background(), pgCfg, migrationTimeout)
	if err != nil {
		return err
	}
	return initOpenedDBLocked(db, db, "postgres", "postgres", storageCfg, loc, false)
}

func initOpenedDBLocked(db, readDB *sql.DB, dbPath, driver string, storageCfg config.RequestLogStorageConfig, loc *time.Location, runSQLiteBootstrap bool) (err error) {
	if loc == nil {
		loc = time.Local
	}
	usageLoc = loc
	metadata := usageDBMetadata{driver: driver, loc: loc}
	usageDBMetadataByHandle.Store(db, metadata)
	usageDBMetadataByHandle.Store(readDB, metadata)
	defer func() {
		if err != nil {
			usageDBMetadataByHandle.Delete(db)
			usageDBMetadataByHandle.Delete(readDB)
		}
	}()

	log.Debugf("usage: creating tables")
	if runSQLiteBootstrap {
		if _, err := db.Exec(createTableSQL); err != nil {
			_ = db.Close()
			return fmt.Errorf("usage: create table: %w", err)
		}
	}
	usageDB = db
	usageReadDB = readDB
	usageDBPath = dbPath
	usageDriver = driver
	ApplyRequestLogStorageConfig(storageCfg)
	if runSQLiteBootstrap {
		runSQLiteRequestLogColumnMigrations(db)
		if err := ensureRequestLogIdempotencyTable(db); err != nil {
			_ = db.Close()
			usageDB, usageReadDB = nil, nil
			return err
		}
	}
	bootstrapAIAccountStatusReadModels(db, loc)
	if err := ensureAIAccountSharedSubjectTables(db); err != nil {
		_ = db.Close()
		usageDB, usageReadDB = nil, nil
		return err
	}
	if err := loadAIAccountSubjectCycleCache(db); err != nil {
		_ = db.Close()
		usageDB, usageReadDB = nil, nil
		return fmt.Errorf("usage: load shared ai account cycles: %w", err)
	}
	if err := bootstrapAPIKeyDailySpendingResets(db); err != nil {
		_ = db.Close()
		usageDB, usageReadDB = nil, nil
		return err
	}
	if err := bootstrapAPIKeyDailySpendingResetEvents(db); err != nil {
		_ = db.Close()
		usageDB, usageReadDB = nil, nil
		return err
	}
	if err := bootstrapEndUserDailySpendingResets(db); err != nil {
		_ = db.Close()
		usageDB, usageReadDB = nil, nil
		return err
	}
	if err := bootstrapEndUserDailySpendingResetEvents(db); err != nil {
		_ = db.Close()
		usageDB, usageReadDB = nil, nil
		return err
	}
	log.Debugf("usage: initializing pricing table")
	initPricingTable(db)
	log.Debugf("usage: initializing model config tables")
	initModelConfigTables(db)
	log.Debugf("usage: initializing api_keys table")
	initAPIKeysTable(db)
	log.Debugf("usage: backfilling request log api_key_id values")
	backfillRequestLogAPIKeyIDs(db)
	// Rollup backfill after api_keys + api_key_id repair so historical rows resolve
	// stable key/end-user dimensions before marker is set.
	if err := bootstrapUsageRollup(db, loc); err != nil {
		_ = db.Close()
		usageDB, usageReadDB = nil, nil
		return fmt.Errorf("usage: bootstrap usage rollup: %w", err)
	}
	log.Debugf("usage: initializing api_key_permission_profiles table")
	initAPIKeyPermissionProfilesTable(db)
	log.Debugf("usage: initializing ccswitch_import_configs table")
	initCcSwitchImportConfigsTable(db)
	log.Debugf("usage: initializing routing_config table")
	initRoutingConfigTable(db)
	log.Debugf("usage: initializing proxy_pool table")
	initProxyPoolTable(db)
	log.Debugf("usage: initializing runtime_settings table")
	initRuntimeSettingsTable(db)
	log.Debugf("usage: initializing identity_fingerprints table")
	initIdentityFingerprintsTable(db)
	log.Debugf("usage: initializing content moderation tables")
	if err := contentmoderation.InitTables(db); err != nil {
		_ = db.Close()
		usageDB, usageReadDB = nil, nil
		return err
	}
	startRequestLogMaintenance(db, driver)
	// Do not backfill session_id from historical detail_content on startup:
	// new writes populate session_id inline, while historical blobs can be gigabytes.
	log.Infof("usage: %s database initialised at %s", driver, dbPath)
	return nil
}

// MigrateFromSnapshot imports all request details from an existing
// MigrateFromSnapshot is retained for API compatibility but no longer
// migrates individual request details as they are no longer stored in memory.
func MigrateFromSnapshot(snapshot StatisticsSnapshot) (int64, error) {
	// Re-enable this to logic to parse aggregates if needed.
	// We no longer migrate Details since we no longer keep track of them in memory
	// and they are persisted real-time.
	return 0, nil
}

// --- internal helpers ---

func getDB() *sql.DB {
	usageDBMu.Lock()
	defer usageDBMu.Unlock()
	return usageDB
}

func currentUsageDriver() string {
	usageDBMu.Lock()
	defer usageDBMu.Unlock()
	return usageDriver
}

// getReadDB returns the dedicated read-only connection pool used by management
// read paths (QueryLogs/QueryStats/QueryFilters/content queries) so they do not
// block on the single writer or maintenance ops. It falls back to the write
// handle when no read pool is available, preserving correctness.
func getReadDB() *sql.DB {
	usageDBMu.Lock()
	defer usageDBMu.Unlock()
	if usageReadDB != nil {
		return usageReadDB
	}
	return usageDB
}

func getUsageLocation() *time.Location {
	usageDBMu.Lock()
	defer usageDBMu.Unlock()
	if usageLoc == nil {
		return time.Local
	}
	return usageLoc
}

// GetDBPath returns the SQLite database file path, or empty for non-file databases.
func GetDBPath() string {
	usageDBMu.Lock()
	defer usageDBMu.Unlock()
	if usageDriver != "sqlite" {
		return ""
	}
	return usageDBPath
}

// GetDatabaseStats returns runtime database engine and size telemetry.
func GetDatabaseStats() (DatabaseStats, error) {
	usageDBMu.Lock()
	driver := usageDriver
	path := usageDBPath
	db := usageReadDB
	if db == nil {
		db = usageDB
	}
	usageDBMu.Unlock()

	stats := DatabaseStats{Driver: driver}
	switch driver {
	case "postgres":
		if db == nil {
			return stats, nil
		}
		var size sql.NullInt64
		if err := db.QueryRow("SELECT pg_database_size(current_database())").Scan(&size); err != nil {
			return stats, fmt.Errorf("usage: query postgres database size: %w", err)
		}
		if size.Valid {
			stats.SizeBytes = size.Int64
		}
	case "sqlite":
		size, err := sqliteDatabaseSizeBytes(path)
		if err != nil {
			return stats, err
		}
		stats.SizeBytes = size
	}
	return stats, nil
}

func sqliteDatabaseSizeBytes(path string) (int64, error) {
	if strings.TrimSpace(path) == "" {
		return 0, nil
	}
	var size int64
	for _, candidate := range []string{path, path + "-wal", path + "-shm"} {
		info, err := os.Stat(candidate)
		if err == nil {
			size += info.Size()
			continue
		}
		if !os.IsNotExist(err) {
			return 0, fmt.Errorf("usage: stat sqlite database file %s: %w", candidate, err)
		}
	}
	return size, nil
}

// RuntimeDB returns the initialized runtime database handle for internal services
// that share PostgreSQL as the source of truth.
func RuntimeDB() *sql.DB {
	return getDB()
}

type storedTime struct {
	Time  time.Time
	Valid bool
}

func (t *storedTime) Scan(value any) error {
	parsed, ok := parseStoredTimeValue(value)
	t.Time = parsed
	t.Valid = ok
	return nil
}

func parseStoredTimeValue(value any) (time.Time, bool) {
	switch v := value.(type) {
	case nil:
		return time.Time{}, false
	case time.Time:
		return v.UTC(), true
	case string:
		return parseStoredTimeString(v)
	case []byte:
		return parseStoredTimeString(string(v))
	default:
		return time.Time{}, false
	}
}

func parseStoredTimeString(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	// Include Postgres text forms of timestamptz (space separator, +00 / -07 offsets).
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999-07",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05-07",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC(), true
		}
	}
	return time.Time{}, false
}
