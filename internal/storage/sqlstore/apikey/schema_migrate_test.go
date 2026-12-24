package apikey

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	_ "modernc.org/sqlite"
)

func openFileSQLite(t *testing.T, dbPath string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite %s: %v", dbPath, err)
	}
	db.SetMaxOpenConns(1)
	return db
}

func TestInitTablePreservesPausedOwnedKeyAcrossRestarts(t *testing.T) {
	t.Parallel()

	dbPath := filepath.Join(t.TempDir(), "apikey.db")
	const tenantID = "00000000-0000-0000-0000-00000000000a"
	const ownerID = "eu-pause-1"
	const keptSecret = "sk-owned-active-1"
	const pausedSecret = "sk-owned-paused-2"

	db := openFileSQLite(t, dbPath)
	InitTable(db)
	if _, err := db.Exec(`CREATE TABLE end_users (id TEXT PRIMARY KEY)`); err != nil {
		_ = db.Close()
		t.Fatalf("create end_users: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO end_users (id) VALUES (?)`, ownerID); err != nil {
		_ = db.Close()
		t.Fatalf("insert end_user: %v", err)
	}

	store := NewTenantStore(db, tenantID)
	if err := store.Upsert(APIKeyRow{
		ID: "k-active", Key: keptSecret, Name: "active", EndUserID: ownerID, IsDefault: true,
	}); err != nil {
		_ = db.Close()
		t.Fatalf("seed active key: %v", err)
	}
	if err := store.Upsert(APIKeyRow{
		ID: "k-paused", Key: pausedSecret, Name: "paused", EndUserID: ownerID, IsDefault: false,
	}); err != nil {
		_ = db.Close()
		t.Fatalf("seed paused key: %v", err)
	}

	paused := *store.GetByID("k-paused")
	paused.Disabled = true
	if err := store.UpdateByID(paused); err != nil {
		_ = db.Close()
		t.Fatalf("pause key: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close initial db: %v", err)
	}

	// Reopen and run InitTable twice to prove boot-time migration never rewrites paused owned keys.
	for attempt := 1; attempt <= 2; attempt++ {
		db = openFileSQLite(t, dbPath)
		InitTable(db)
		store = NewTenantStore(db, tenantID)
		got := store.GetByID("k-paused")
		if got == nil {
			_ = db.Close()
			t.Fatalf("reopen %d: paused key disappeared", attempt)
		}
		if !got.Disabled {
			_ = db.Close()
			t.Fatalf("reopen %d: paused key became enabled: %+v", attempt, got)
		}
		if got.Key != pausedSecret {
			_ = db.Close()
			t.Fatalf("reopen %d: paused key secret rewritten: got %q, want %q", attempt, got.Key, pausedSecret)
		}
		if err := db.Close(); err != nil {
			t.Fatalf("close db after reopen %d: %v", attempt, err)
		}
	}

	// Resume the paused key and verify the original secret works again.
	db = openFileSQLite(t, dbPath)
	t.Cleanup(func() { _ = db.Close() })
	InitTable(db)
	store = NewTenantStore(db, tenantID)
	resumed := *store.GetByID("k-paused")
	resumed.Disabled = false
	if err := store.UpdateByID(resumed); err != nil {
		t.Fatalf("resume key: %v", err)
	}
	if got := store.Get(pausedSecret); got == nil || got.Disabled || got.ID != "k-paused" {
		t.Fatalf("resumed key unusable by original secret: %+v", got)
	}

	// Delete the key and verify the original secret can no longer be used.
	if err := store.DeleteByID("k-paused"); err != nil {
		t.Fatalf("delete key: %v", err)
	}
	if got := store.Get(pausedSecret); got != nil {
		t.Fatalf("deleted key still resolvable by original secret: %+v", got)
	}
	if got := store.GetByID("k-paused"); got == nil || !got.Disabled || !strings.HasPrefix(got.Key, "sk-deleted-") {
		t.Fatalf("deleted key missing tombstone state: %+v", got)
	}
}

type recordingConnector struct {
	mu      sync.Mutex
	queries []string
}

func (c *recordingConnector) Connect(context.Context) (driver.Conn, error) {
	return &recordingConn{parent: c}, nil
}

func (c *recordingConnector) Driver() driver.Driver { return recordingDriver{} }

func (c *recordingConnector) record(query string) {
	c.mu.Lock()
	c.queries = append(c.queries, query)
	c.mu.Unlock()
}

func (c *recordingConnector) snapshot() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, len(c.queries))
	copy(out, c.queries)
	return out
}

var errUnexpectedLegacyDriverCall = errors.New("unexpected legacy driver call")

type recordingDriver struct{}

func (recordingDriver) Open(string) (driver.Conn, error) { return nil, errUnexpectedLegacyDriverCall }

type recordingConn struct {
	parent *recordingConnector
}

func (c *recordingConn) Prepare(string) (driver.Stmt, error) { return nil, errUnexpectedLegacyDriverCall }
func (c *recordingConn) Close() error                        { return nil }
func (c *recordingConn) Begin() (driver.Tx, error)           { return nil, errUnexpectedLegacyDriverCall }

func (c *recordingConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.parent.record(query)
	return driver.RowsAffected(0), nil
}

func (c *recordingConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.parent.record(query)
	return &emptyRows{}, nil
}

type emptyRows struct{}

func (*emptyRows) Columns() []string         { return []string{"id"} }
func (*emptyRows) Close() error              { return nil }
func (*emptyRows) Next([]driver.Value) error { return io.EOF }

func TestInitTableSkipsLegacyDisabledOwnedSecretCleanupSQL(t *testing.T) {
	t.Parallel()

	connector := &recordingConnector{}
	db := sql.OpenDB(connector)
	t.Cleanup(func() { _ = db.Close() })

	InitTable(db)

	for _, q := range connector.snapshot() {
		lower := strings.ToLower(q)
		if strings.Contains(lower, "trim(end_user_id)") ||
			strings.Contains(lower, "sk-deleted-") ||
			strings.Contains(lower, "update api_keys set key =") {
			t.Fatalf("InitTable executed forbidden legacy secret cleanup SQL: %s", q)
		}
	}
}
