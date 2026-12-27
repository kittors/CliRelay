package quotareset

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// feedID is the only row of quota_reset_feed: the page is the same for every
// tenant. It has a table of its own because every write to runtime_settings
// makes the nodes of a cluster reload their configuration, and this one is
// written every quarter of an hour.
const feedID = "codexradar"

// ErrNoDatabase is returned when there is nowhere to keep the feed.
var ErrNoDatabase = errors.New("quota reset feed: no database")

// Store keeps the last reading of the page for every node.
type Store struct {
	// DB is asked on every call: the usage database is opened after the server
	// is assembled, and tests replace it.
	DB func() *sql.DB
}

// Load returns the stored feed. The second result is false until the page has
// been tried at least once.
func (s Store) Load(ctx context.Context) (Feed, bool, error) {
	db := s.DB()
	if db == nil {
		return Feed{}, false, ErrNoDatabase
	}
	var payload string
	err := db.QueryRowContext(ctx, `SELECT payload FROM quota_reset_feed WHERE id = ?`, feedID).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return Feed{}, false, nil
	}
	if err != nil {
		return Feed{}, false, err
	}
	var feed Feed
	if err := json.Unmarshal([]byte(payload), &feed); err != nil {
		return Feed{}, false, err
	}
	return feed, true, nil
}

// Save replaces the stored feed.
func (s Store) Save(ctx context.Context, feed Feed) error {
	db := s.DB()
	if db == nil {
		return ErrNoDatabase
	}
	payload, err := json.Marshal(feed)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO quota_reset_feed (id, payload, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET payload = excluded.payload, updated_at = excluded.updated_at
	`, feedID, string(payload), time.Now().UTC().Format(time.RFC3339Nano))
	return err
}
