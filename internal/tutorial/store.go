package tutorial

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	// ErrNoDatabase is returned when there is nowhere to keep tutorials.
	ErrNoDatabase = errors.New("tutorials: no database")
	ErrNotFound   = errors.New("tutorial not found")
	// ErrChanged is returned when somebody else has changed the tutorial since the
	// editor read it.
	ErrChanged = errors.New("the tutorial was changed by somebody else")
)

// imageGrace is how long a picture no tutorial shows is kept: it may belong to one
// that is still being written.
const imageGrace = 48 * time.Hour

// Store keeps every tenant's tutorials and their pictures (PostgreSQL; see
// internal/storage/postgres/tutorial_migrations.go).
type Store struct {
	// DB is asked on every call: the usage database is opened after the server is
	// assembled, and tests replace it.
	DB func() *sql.DB
}

const columns = `id, tenant_id, title, summary, body, based_on, created_by, created_at, updated_by, updated_at, version`

func (s Store) query(ctx context.Context, where string, args ...any) ([]Tutorial, error) {
	db := s.DB()
	if db == nil {
		return nil, ErrNoDatabase
	}
	rows, err := db.QueryContext(ctx, `SELECT `+columns+` FROM tutorials WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Tutorial{}
	for rows.Next() {
		var t Tutorial
		if err := rows.Scan(&t.ID, &t.TenantID, &t.Title, &t.Summary, &t.Body, &t.BasedOn, &t.CreatedBy, &t.CreatedAt,
			&t.UpdatedBy, &t.UpdatedAt, &t.Version); err != nil {
			return nil, err
		}
		t.CreatedAt, t.UpdatedAt = t.CreatedAt.UTC(), t.UpdatedAt.UTC()
		out = append(out, t)
	}
	return out, rows.Err()
}

// List returns what the tenant has written, the oldest first.
func (s Store) List(ctx context.Context, tenantID string) ([]Tutorial, error) {
	return s.query(ctx, `tenant_id = ? ORDER BY created_at, id`, tenantID)
}

// Get returns one of the tenant's tutorials.
func (s Store) Get(ctx context.Context, tenantID, id string) (Tutorial, error) {
	if _, err := uuid.Parse(id); err != nil {
		return Tutorial{}, ErrNotFound
	}
	items, err := s.query(ctx, `tenant_id = ? AND id = ?`, tenantID, id)
	if err != nil {
		return Tutorial{}, err
	}
	if len(items) == 0 {
		return Tutorial{}, ErrNotFound
	}
	return items[0], nil
}

// Create stores a new tutorial.
func (s Store) Create(ctx context.Context, tenantID, author string, draft Draft, now time.Time) (Tutorial, error) {
	draft, err := draft.checked()
	if err != nil {
		return Tutorial{}, err
	}
	db := s.DB()
	if db == nil {
		return Tutorial{}, ErrNoDatabase
	}
	var kept int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tutorials WHERE tenant_id = ?`, tenantID).Scan(&kept); err != nil {
		return Tutorial{}, err
	}
	if kept >= MaxPerTenant {
		return Tutorial{}, ErrTooMany
	}
	at := now.UTC().Truncate(time.Microsecond)
	t := Tutorial{ID: uuid.NewString(), TenantID: tenantID, Title: draft.Title, Summary: draft.Summary, Body: draft.Body, BasedOn: draft.BasedOn,
		CreatedBy: author, CreatedAt: at, UpdatedBy: author, UpdatedAt: at, Version: 1}
	_, err = db.ExecContext(ctx, `INSERT INTO tutorials (`+columns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.TenantID, t.Title, t.Summary, t.Body, t.BasedOn, t.CreatedBy, t.CreatedAt, t.UpdatedBy, t.UpdatedAt, t.Version)
	return t, err
}

// Update writes draft over the version it was made from.
func (s Store) Update(ctx context.Context, tenantID, id, author string, draft Draft, now time.Time) (Tutorial, error) {
	draft, err := draft.checked()
	if err != nil {
		return Tutorial{}, err
	}
	current, err := s.Get(ctx, tenantID, id)
	if err != nil {
		return Tutorial{}, err
	}
	result, err := s.DB().ExecContext(ctx, `
		UPDATE tutorials SET title = ?, summary = ?, body = ?, updated_by = ?, updated_at = ?, version = version + 1
		WHERE tenant_id = ? AND id = ? AND version = ?`,
		draft.Title, draft.Summary, draft.Body, author, now.UTC().Truncate(time.Microsecond), tenantID, current.ID, draft.Version)
	if err != nil {
		return Tutorial{}, err
	}
	if changed, err := result.RowsAffected(); err != nil || changed == 0 {
		return Tutorial{}, errors.Join(err, ErrChanged)
	}
	if err := s.dropUnusedImages(ctx, tenantID, now); err != nil {
		return Tutorial{}, err
	}
	return s.Get(ctx, tenantID, id)
}

// Delete removes a tutorial and the pictures nothing else shows.
func (s Store) Delete(ctx context.Context, tenantID, id string, now time.Time) error {
	if _, err := s.Get(ctx, tenantID, id); err != nil {
		return err
	}
	if _, err := s.DB().ExecContext(ctx, `DELETE FROM tutorials WHERE tenant_id = ? AND id = ?`, tenantID, id); err != nil {
		return err
	}
	return s.dropUnusedImages(ctx, tenantID, now)
}

// Image is a picture in a tutorial.
type Image struct {
	ID    string
	Type  string
	Bytes []byte
}

var imageTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

// AddImage stores a picture. What it is comes from its bytes, not from what the
// sender says: it is served to every reader.
func (s Store) AddImage(ctx context.Context, tenantID, author string, data []byte, now time.Time) (Image, error) {
	if len(data) > MaxImageBytes {
		return Image{}, ErrImageTooLarge
	}
	kind := http.DetectContentType(data)
	if !slices.Contains(imageTypes, kind) {
		return Image{}, ErrNotAnImage
	}
	db := s.DB()
	if db == nil {
		return Image{}, ErrNoDatabase
	}
	if err := s.dropUnusedImages(ctx, tenantID, now); err != nil {
		return Image{}, err
	}
	var kept int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tutorial_images WHERE tenant_id = ?`, tenantID).Scan(&kept); err != nil {
		return Image{}, err
	}
	if kept >= MaxImages {
		return Image{}, ErrTooManyImages
	}
	image := Image{ID: uuid.NewString(), Type: kind, Bytes: data}
	_, err := db.ExecContext(ctx, `INSERT INTO tutorial_images (id, tenant_id, content_type, data, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		image.ID, tenantID, image.Type, image.Bytes, author, now.UTC())
	return image, err
}

// ReadImage returns a picture by its id alone, which nobody can guess: a page
// shows it with a plain address, and such a request carries no session.
func (s Store) ReadImage(ctx context.Context, id string) (Image, error) {
	if _, err := uuid.Parse(id); err != nil {
		return Image{}, ErrNotFound
	}
	db := s.DB()
	if db == nil {
		return Image{}, ErrNoDatabase
	}
	image := Image{ID: strings.ToLower(id)}
	err := db.QueryRowContext(ctx, `SELECT content_type, data FROM tutorial_images WHERE id = ?`, image.ID).Scan(&image.Type, &image.Bytes)
	if errors.Is(err, sql.ErrNoRows) {
		return Image{}, ErrNotFound
	}
	return image, err
}

func (s Store) dropUnusedImages(ctx context.Context, tenantID string, now time.Time) error {
	_, err := s.DB().ExecContext(ctx, `
		DELETE FROM tutorial_images WHERE tenant_id = ? AND created_at < ? AND NOT EXISTS (
		  SELECT 1 FROM tutorials t WHERE t.tenant_id = tutorial_images.tenant_id AND t.body LIKE '%' || CAST(tutorial_images.id AS TEXT) || '%')`,
		tenantID, now.UTC().Add(-imageGrace))
	return err
}
