package announcement

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

var (
	// ErrNoDatabase is returned when there is nowhere to keep announcements.
	ErrNoDatabase = errors.New("announcements: no database")
	// ErrNotFound is an id the tenant has no announcement under.
	ErrNotFound = errors.New("announcement not found")
	// ErrChanged is returned when somebody else has changed the announcement
	// since the editor read it.
	ErrChanged = errors.New("the announcement was changed by somebody else")
)

// listLimit bounds the operator's list; live ones are far fewer.
const listLimit = 500

// Store keeps the announcements of every tenant (PostgreSQL; see
// internal/storage/postgres/announcement_migrations.go).
type Store struct {
	// DB is asked on every call: the usage database is opened after the server is
	// assembled, and tests replace it.
	DB func() *sql.DB
}

const columns = `id, tenant_id, title, body, level, audience, account_ids, key_ids, starts_at, ends_at, revised_at, created_by, created_at, updated_by, updated_at, version`

func scan(row interface{ Scan(...any) error }) (Announcement, error) {
	var a Announcement
	var accounts, keys string
	var ends sql.NullTime
	if err := row.Scan(&a.ID, &a.TenantID, &a.Title, &a.Body, &a.Level, &a.Audience, &accounts, &keys, &a.StartsAt, &ends,
		&a.RevisedAt, &a.CreatedBy, &a.CreatedAt, &a.UpdatedBy, &a.UpdatedAt, &a.Version); err != nil {
		return Announcement{}, err
	}
	if err := errors.Join(json.Unmarshal([]byte(accounts), &a.AccountIDs), json.Unmarshal([]byte(keys), &a.KeyIDs)); err != nil {
		return Announcement{}, err
	}
	if ends.Valid {
		at := ends.Time.UTC()
		a.EndsAt = &at
	}
	a.StartsAt, a.RevisedAt, a.CreatedAt, a.UpdatedAt = a.StartsAt.UTC(), a.RevisedAt.UTC(), a.CreatedAt.UTC(), a.UpdatedAt.UTC()
	return a, nil
}

func (s Store) query(ctx context.Context, where string, args ...any) ([]Announcement, error) {
	db := s.DB()
	if db == nil {
		return nil, ErrNoDatabase
	}
	rows, err := db.QueryContext(ctx, `SELECT `+columns+` FROM announcements WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Announcement{}
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// List returns the tenant's announcements, the latest first.
func (s Store) List(ctx context.Context, tenantID string) ([]Announcement, error) {
	return s.query(ctx, `tenant_id = ? ORDER BY starts_at DESC, created_at DESC LIMIT ?`, tenantID, listLimit)
}

// Get returns one announcement of the tenant.
func (s Store) Get(ctx context.Context, tenantID, id string) (Announcement, error) {
	if _, err := uuid.Parse(id); err != nil {
		return Announcement{}, ErrNotFound
	}
	items, err := s.query(ctx, `tenant_id = ? AND id = ?`, tenantID, id)
	if err != nil {
		return Announcement{}, err
	}
	if len(items) == 0 {
		return Announcement{}, ErrNotFound
	}
	return items[0], nil
}

// LiveFor returns what the tenant tells reader at now, in the order to show it.
func (s Store) LiveFor(ctx context.Context, tenantID string, reader Reader, now time.Time) ([]Announcement, error) {
	items, err := s.query(ctx, `tenant_id = ? AND starts_at <= ? AND (ends_at IS NULL OR ends_at > ?)`, tenantID, now.UTC(), now.UTC())
	if err != nil {
		return nil, err
	}
	out := []Announcement{}
	for _, item := range items {
		if item.For(reader) {
			out = append(out, item)
		}
	}
	Sort(out)
	return out, nil
}

// Create stores a new announcement of the tenant.
func (s Store) Create(ctx context.Context, tenantID, author string, draft Draft, now time.Time) (Announcement, error) {
	item, err := draft.Create(now)
	if err != nil {
		return Announcement{}, err
	}
	db := s.DB()
	if db == nil {
		return Announcement{}, ErrNoDatabase
	}
	at := now.UTC().Truncate(time.Second)
	item.ID, item.TenantID, item.Version = uuid.NewString(), tenantID, 1
	item.CreatedBy, item.CreatedAt, item.UpdatedBy, item.UpdatedAt = author, at, author, at
	accounts, keys := encodeIDs(item.AccountIDs), encodeIDs(item.KeyIDs)
	_, err = db.ExecContext(ctx, `INSERT INTO announcements (`+columns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		item.ID, item.TenantID, item.Title, item.Body, string(item.Level), string(item.Audience), accounts, keys,
		item.StartsAt, nullTime(item.EndsAt), item.RevisedAt, item.CreatedBy, item.CreatedAt, item.UpdatedBy, item.UpdatedAt, item.Version)
	return item, err
}

// Update applies draft to the announcement.
func (s Store) Update(ctx context.Context, tenantID, id, author string, draft Draft, now time.Time) (Announcement, error) {
	current, err := s.Get(ctx, tenantID, id)
	if err != nil {
		return Announcement{}, err
	}
	if draft.Version != current.Version {
		return Announcement{}, ErrChanged
	}
	next, err := draft.Apply(current, now)
	if err != nil {
		return Announcement{}, err
	}
	return s.save(ctx, next, author, now)
}

// TakeDown ends the announcement now, also one that has not started yet. One
// that is over stays as it is.
func (s Store) TakeDown(ctx context.Context, tenantID, id, author string, now time.Time) (Announcement, error) {
	current, err := s.Get(ctx, tenantID, id)
	if err != nil || current.StatusAt(now) == Over {
		return current, err
	}
	at := now.UTC().Truncate(time.Second)
	current.EndsAt = &at
	return s.save(ctx, current, author, now)
}

// save writes item over the version it was made from.
func (s Store) save(ctx context.Context, item Announcement, author string, now time.Time) (Announcement, error) {
	db := s.DB()
	if db == nil {
		return Announcement{}, ErrNoDatabase
	}
	item.UpdatedBy, item.UpdatedAt = author, now.UTC().Truncate(time.Second)
	result, err := db.ExecContext(ctx, `
		UPDATE announcements SET title = ?, body = ?, level = ?, audience = ?, account_ids = ?, key_ids = ?,
		  starts_at = ?, ends_at = ?, revised_at = ?, updated_by = ?, updated_at = ?, version = version + 1
		WHERE tenant_id = ? AND id = ? AND version = ?`,
		item.Title, item.Body, string(item.Level), string(item.Audience), encodeIDs(item.AccountIDs), encodeIDs(item.KeyIDs),
		item.StartsAt, nullTime(item.EndsAt), item.RevisedAt, item.UpdatedBy, item.UpdatedAt, item.TenantID, item.ID, item.Version)
	if err != nil {
		return Announcement{}, err
	}
	if changed, err := result.RowsAffected(); err != nil || changed == 0 {
		return Announcement{}, errors.Join(err, ErrChanged)
	}
	item.Version++
	return item, nil
}

// Delete removes the announcement from the record.
func (s Store) Delete(ctx context.Context, tenantID, id string) error {
	if _, err := s.Get(ctx, tenantID, id); err != nil {
		return err
	}
	_, err := s.DB().ExecContext(ctx, `DELETE FROM announcements WHERE tenant_id = ? AND id = ?`, tenantID, id)
	return err
}

func encodeIDs(ids []string) string {
	if len(ids) == 0 {
		return "[]"
	}
	raw, _ := json.Marshal(ids)
	return string(raw)
}

func nullTime(at *time.Time) any {
	if at == nil {
		return nil
	}
	return *at
}
