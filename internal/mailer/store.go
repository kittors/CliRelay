package mailer

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ErrUnavailable: there is no database to keep the settings in.
var ErrUnavailable = errors.New("mail settings storage is unavailable")

// Store keeps each tenant's mail channel. Like the payment secrets, the
// password and the token are stored as they are: the gateway has to present
// them, and everyone who can read the table can already read the API keys.
type Store struct{ db *sql.DB }

// NewStore returns a store on db, which may be nil.
func NewStore(db *sql.DB) *Store { return &Store{db: db} }

func (s *Store) usable() bool { return s != nil && s.db != nil }

// sqliteTableSQL mirrors signupSQL in internal/storage/postgres/signup_migrations.go
// for databases the Postgres migrations do not run on.
const sqliteTableSQL = `CREATE TABLE IF NOT EXISTS mail_settings (
  tenant_id             TEXT PRIMARY KEY,
  provider              TEXT NOT NULL DEFAULT '',
  from_address          TEXT NOT NULL DEFAULT '',
  from_name             TEXT NOT NULL DEFAULT '',
  smtp_host             TEXT NOT NULL DEFAULT '',
  smtp_port             INTEGER NOT NULL DEFAULT 0,
  smtp_security         TEXT NOT NULL DEFAULT 'tls',
  smtp_username         TEXT NOT NULL DEFAULT '',
  smtp_password         TEXT NOT NULL DEFAULT '',
  cloudflare_account_id TEXT NOT NULL DEFAULT '',
  cloudflare_api_token  TEXT NOT NULL DEFAULT '',
  tested_at             TIMESTAMP,
  last_error            TEXT NOT NULL DEFAULT '',
  last_error_at         TIMESTAMP,
  version               INTEGER NOT NULL DEFAULT 1,
  updated_at            TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_by            TEXT NOT NULL DEFAULT ''
)`

// InitSQLiteTable creates the table on a SQLite database.
func InitSQLiteTable(db *sql.DB) error {
	_, err := db.Exec(sqliteTableSQL)
	return err
}

// Load returns the tenant's settings; a tenant that never saved any gets the
// zero value.
func (s *Store) Load(ctx context.Context, tenantID string) (Settings, error) {
	if !s.usable() {
		return Settings{}, ErrUnavailable
	}
	if _, err := uuid.Parse(tenantID); err != nil {
		return Settings{}, nil
	}
	var out Settings
	var tested, failed sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT provider, from_address, from_name, smtp_host, smtp_port, smtp_security,
		smtp_username, smtp_password, cloudflare_account_id, cloudflare_api_token,
		tested_at, last_error, last_error_at, version, updated_at
		FROM mail_settings WHERE tenant_id = ?`, tenantID).Scan(
		&out.Provider, &out.FromAddress, &out.FromName, &out.SMTPHost, &out.SMTPPort, &out.SMTPSecurity,
		&out.SMTPUsername, &out.SMTPPassword, &out.CloudflareAccountID, &out.CloudflareAPIToken,
		&tested, &out.LastError, &failed, &out.Version, &out.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Settings{}, nil
	}
	if err != nil {
		return Settings{}, err
	}
	if tested.Valid {
		out.TestedAt = &tested.Time
	}
	if failed.Valid {
		out.LastErrorAt = &failed.Time
	}
	return out, nil
}

// Save stores what an operator entered. Anything that decides whether mail is
// accepted invalidates the earlier test.
func (s *Store) Save(ctx context.Context, tenantID string, input Input, actor string) (Settings, error) {
	current, err := s.Load(ctx, tenantID)
	if err != nil {
		return Settings{}, err
	}
	next, err := input.Apply(current)
	if err != nil {
		return Settings{}, err
	}
	var tested, failed any
	lastError := ""
	if !affectsDelivery(current, next) {
		if current.TestedAt != nil {
			tested = current.TestedAt.UTC()
		}
		if current.LastErrorAt != nil {
			failed, lastError = current.LastErrorAt.UTC(), current.LastError
		}
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO mail_settings (
			tenant_id, provider, from_address, from_name, smtp_host, smtp_port, smtp_security,
			smtp_username, smtp_password, cloudflare_account_id, cloudflare_api_token,
			tested_at, last_error, last_error_at, version, updated_at, updated_by
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)
		ON CONFLICT (tenant_id) DO UPDATE SET
			provider = EXCLUDED.provider, from_address = EXCLUDED.from_address, from_name = EXCLUDED.from_name,
			smtp_host = EXCLUDED.smtp_host, smtp_port = EXCLUDED.smtp_port, smtp_security = EXCLUDED.smtp_security,
			smtp_username = EXCLUDED.smtp_username, smtp_password = EXCLUDED.smtp_password,
			cloudflare_account_id = EXCLUDED.cloudflare_account_id, cloudflare_api_token = EXCLUDED.cloudflare_api_token,
			tested_at = EXCLUDED.tested_at, last_error = EXCLUDED.last_error, last_error_at = EXCLUDED.last_error_at,
			version = mail_settings.version + 1, updated_at = EXCLUDED.updated_at, updated_by = EXCLUDED.updated_by`,
		tenantID, string(next.Provider), next.FromAddress, next.FromName, next.SMTPHost, next.SMTPPort, string(next.SMTPSecurity),
		next.SMTPUsername, next.SMTPPassword, next.CloudflareAccountID, next.CloudflareAPIToken,
		tested, lastError, failed, time.Now().UTC(), actor,
	); err != nil {
		return Settings{}, err
	}
	return s.Load(ctx, tenantID)
}

// RecordSent notes that a mail was accepted. A test also vouches for the
// settings, but only for the version it was sent with.
func (s *Store) RecordSent(ctx context.Context, tenantID string, version int64, test bool) error {
	if !s.usable() {
		return ErrUnavailable
	}
	if test {
		_, err := s.db.ExecContext(ctx, `UPDATE mail_settings SET tested_at = ?, last_error = '', last_error_at = NULL
			WHERE tenant_id = ? AND version = ?`, time.Now().UTC(), tenantID, version)
		return err
	}
	// Almost every mail is accepted: do not write a row for each of them.
	_, err := s.db.ExecContext(ctx, `UPDATE mail_settings SET last_error = '', last_error_at = NULL
		WHERE tenant_id = ? AND version = ? AND last_error <> ''`, tenantID, version)
	return err
}

// maxStoredError bounds what a server can make the gateway keep.
const maxStoredError = 500

// RecordFailure keeps why the latest mail did not go out, for the operator: the
// visitor is only told to try again.
func (s *Store) RecordFailure(ctx context.Context, tenantID string, version int64, cause error) error {
	if !s.usable() {
		return ErrUnavailable
	}
	failure := AsSendError(cause)
	text := failure.Reason
	if failure.Detail != "" {
		text += ": " + failure.Detail
	}
	// What a server answers may be any bytes; Postgres only takes UTF-8.
	runes := []rune(strings.ReplaceAll(strings.ToValidUTF8(text, ""), "\x00", ""))
	if len(runes) > maxStoredError {
		runes = runes[:maxStoredError]
	}
	text = string(runes)
	_, err := s.db.ExecContext(ctx, `UPDATE mail_settings SET last_error = ?, last_error_at = ? WHERE tenant_id = ? AND version = ?`,
		text, time.Now().UTC(), tenantID, version)
	return err
}
