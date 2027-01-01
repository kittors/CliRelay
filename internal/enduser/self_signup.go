package enduser

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	sqlapikey "github.com/router-for-me/CLIProxyAPI/v6/internal/storage/sqlstore/apikey"
)

// SelfSignup is an account its own user opens, with everything about it already
// decided and checked by internal/signup.
type SelfSignup struct {
	TenantID string
	// Email is the user name; EmailKey is what makes it one account per mailbox.
	Email         string
	EmailKey      string
	EmailVerified bool
	PasswordHash  string
	// ProfileID is the permission profile the account is bound to, "" for none.
	ProfileID string
	// CreditUSD is the account's own lifetime spending limit.
	CreditUSD float64
}

// EmailRegistered reports whether an account already uses this mailbox or has
// this address as its user name.
func (s *Service) EmailRegistered(ctx context.Context, email, emailKey string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM end_users
		WHERE username_normalized = ? OR (email_key <> '' AND email_key = ?)`, NormalizeUsername(email), emailKey).Scan(&n)
	return n > 0, err
}

// CreateSelfSignupTx opens the account and its first API key. taken reports that
// the address or its mailbox has one already: unlike CreateUser this never picks
// another user name, because the address is the name its owner will type.
//
// It refuses an account without any limit, whatever the caller checked before:
// 0 means unlimited here, and nobody vouched for a stranger with a mailbox.
func (s *Service) CreateSelfSignupTx(ctx context.Context, tx *sql.Tx, in SelfSignup) (userID string, taken bool, err error) {
	username := NormalizeUsername(in.Email)
	display := username
	if at := strings.IndexByte(username, '@'); at > 0 {
		display = username[:at]
	}
	now := time.Now().UTC()
	var verifiedAt any
	if in.EmailVerified {
		verifiedAt = now
	}
	userID = uuid.NewString()
	// ON CONFLICT covers the user name and the mailbox alike, and leaves the
	// transaction usable, which a unique violation would not on Postgres.
	res, err := tx.ExecContext(ctx, `
		INSERT INTO end_users (id, tenant_id, username, username_normalized, display_name, password_hash,
			must_change_password, email, email_key, email_verified_at, spending_limit, last_login_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT DO NOTHING
	`, userID, in.TenantID, username, username, display, in.PasswordHash, false, in.Email, in.EmailKey, verifiedAt, in.CreditUSD, now)
	if err != nil {
		return "", false, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return "", false, err
	} else if n == 0 {
		return "", true, nil
	}
	if in.ProfileID != "" {
		profile, err := sqlapikey.LoadPermissionProfileTx(ctx, tx, in.TenantID, in.ProfileID)
		if err != nil {
			return "", false, err
		}
		if profile == nil {
			return "", false, fmt.Errorf("%w: permission profile %s not found", ErrValidation, in.ProfileID)
		}
		if _, err = tx.ExecContext(ctx, `UPDATE end_users SET permission_profile_id = ? WHERE id = ? AND tenant_id = ?`, in.ProfileID, userID, in.TenantID); err != nil {
			return "", false, err
		}
		if err = copyProfileToAccountTx(ctx, tx, in.TenantID, userID, *profile); err != nil {
			return "", false, err
		}
	}
	account, err := effectiveAccountTx(ctx, tx, in.TenantID, userID, false)
	if err != nil {
		return "", false, err
	}
	if account.Matrix.IsZero() {
		return "", false, fmt.Errorf("%w: the account would have no limit at all", ErrValidation)
	}
	if _, _, err = s.insertDefaultKey(ctx, tx, in.TenantID, userID, "default"); err != nil {
		return "", false, err
	}
	return userID, false, nil
}

// ProfileLimits returns what a permission profile limits; found is false when
// the tenant has no such profile.
func (s *Service) ProfileLimits(ctx context.Context, tenantID, profileID string) (limits quota.Matrix, found bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return quota.Matrix{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	profile, err := sqlapikey.LoadPermissionProfileTx(ctx, tx, tenantID, profileID)
	if err != nil || profile == nil {
		return quota.Matrix{}, false, err
	}
	return sqlapikey.ProfileQuotaMatrix(*profile), true, nil
}

// session is a portal session with the tokens that open it.
type session struct {
	access, refresh       string
	accessExp, refreshExp time.Time
}

// insertSessionTx opens a portal session for an account.
func insertSessionTx(ctx context.Context, tx *sql.Tx, tenantID, userID, userAgent string, now time.Time, accessTTL, refreshTTL time.Duration) (session, error) {
	out := session{accessExp: now.Add(accessTTL), refreshExp: now.Add(refreshTTL)}
	var accessHash, refreshHash string
	var err error
	if out.access, accessHash, err = randomPrefixedToken(accessPrefix); err != nil {
		return session{}, err
	}
	if out.refresh, refreshHash, err = randomPrefixedToken(refreshPrefix); err != nil {
		return session{}, err
	}
	uaSum := sha256.Sum256([]byte(userAgent))
	_, err = tx.ExecContext(ctx, `
		INSERT INTO end_user_sessions (id, end_user_id, tenant_id, access_token_hash, refresh_token_hash, access_expires_at, refresh_expires_at, user_agent_hash)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, uuid.NewString(), userID, tenantID, accessHash, refreshHash, out.accessExp, out.refreshExp, hex.EncodeToString(uaSum[:]))
	return out, err
}

func (s session) result(user User) LoginResult {
	return LoginResult{
		AccessToken: s.access, RefreshToken: s.refresh, TokenType: "Bearer",
		ExpiresAt: s.accessExp, RefreshExpiresAt: s.refreshExp, User: user, MustChangePassword: user.MustChangePassword,
	}
}

// PendingSession is a session opened in a transaction that is not committed yet.
type PendingSession struct {
	opened           session
	tenantID, userID string
}

// OpenSessionTx signs a just created account in, in the transaction that
// creates it: an account whose owner could not get in would look like a failed
// sign-up, and trying again would say the address is taken.
func (s *Service) OpenSessionTx(ctx context.Context, tx *sql.Tx, tenantID, userID, userAgent string) (PendingSession, error) {
	// A new account has no TTL of its own, and reading the tenant's outside the
	// transaction would need a second connection.
	access, refresh := tenantTTLFrom(ctx, tx, tenantID)
	opened, err := insertSessionTx(ctx, tx, tenantID, userID, userAgent, time.Now().UTC(), access, refresh)
	return PendingSession{opened: opened, tenantID: tenantID, userID: userID}, err
}

// FinishSession returns the session once its transaction is committed.
func (s *Service) FinishSession(ctx context.Context, pending PendingSession) (LoginResult, error) {
	user, err := s.GetUser(ctx, pending.tenantID, pending.userID)
	if err != nil {
		return LoginResult{}, err
	}
	return pending.opened.result(user), nil
}
