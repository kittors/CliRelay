package identity

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// Who an account is and what it signs in with: its username, its display name
// and its password. Statuses, roles and deletion are in service_admin.go.

// UserProfileInput changes the names of an account. A nil field is left alone.
type UserProfileInput struct {
	Username    *string
	DisplayName *string
	Version     int64
}

// normalized returns the values to store, keeping what the input does not name.
func (in UserProfileInput) normalized(current User) (username, displayName string, err error) {
	username, displayName = current.Username, current.DisplayName
	if in.Username != nil {
		username = strings.TrimSpace(*in.Username)
		if !validIdentifier(NormalizeUsername(username), 128, true) {
			return "", "", fmt.Errorf("%w: invalid username", ErrValidation)
		}
	}
	if in.DisplayName != nil {
		displayName = strings.TrimSpace(*in.DisplayName)
		if displayName == "" || len(displayName) > 128 {
			return "", "", fmt.Errorf("%w: invalid display name", ErrValidation)
		}
	}
	return username, displayName, nil
}

// usernameConflict turns the duplicate-key error of users.username_normalized,
// which is unique across all tenants, into ErrUsernameTaken. It reads the
// message because the compat driver may surface either the pq or pgx error type.
func usernameConflict(err error) error {
	if err == nil {
		return nil
	}
	message := strings.ToLower(err.Error())
	duplicate := strings.Contains(message, "23505") || strings.Contains(message, "duplicate key")
	if duplicate && strings.Contains(message, "username") {
		return ErrUsernameTaken
	}
	return err
}

// UpdateUserProfile renames somebody else's account. Sessions stay valid: they
// belong to the account and not to its name.
func (s *Service) UpdateUserProfile(ctx context.Context, actor Principal, tenantID, userID string, input UserProfileInput) (User, error) {
	if !actor.Has("tenant.users.update") && !actor.Has("platform.users.manage") {
		return User{}, ErrPermissionDenied
	}
	if userID == actor.User.ID || userID == SystemUserID {
		return User{}, ErrProtectedResource
	}
	if err := ensureActorTenantScope(actor, tenantID); err != nil {
		return User{}, err
	}
	return s.updateProfile(ctx, actor, tenantID, userID, input, func(tx *sql.Tx) error {
		return ensureTargetUserResettable(ctx, tx, actor, tenantID, userID)
	})
}

// UpdateOwnProfile renames the account of the caller. Whoever holds only the
// session cannot take the account over by renaming it, so a new username needs
// the password as well.
func (s *Service) UpdateOwnProfile(ctx context.Context, principal Principal, currentPassword string, input UserProfileInput) (User, error) {
	if principal.Kind != "user_session" {
		return User{}, ErrPermissionDenied
	}
	return s.updateProfile(ctx, principal, principal.HomeTenant.ID, principal.User.ID, input, func(tx *sql.Tx) error {
		if input.Username == nil {
			return nil
		}
		var username, hash string
		if err := tx.QueryRowContext(ctx, `SELECT username, password_hash FROM users WHERE id = ? FOR UPDATE`, principal.User.ID).Scan(&username, &hash); err != nil {
			return err
		}
		if strings.TrimSpace(*input.Username) == username {
			return nil
		}
		if bcrypt.CompareHashAndPassword([]byte(hash), []byte(currentPassword)) != nil {
			return ErrInvalidCredentials
		}
		return nil
	})
}

func (s *Service) updateProfile(ctx context.Context, actor Principal, tenantID, userID string, input UserProfileInput, allowed func(*sql.Tx) error) (User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err = allowed(tx); err != nil {
		return User{}, err
	}
	var current User
	if err = tx.QueryRowContext(ctx, `SELECT username, display_name, version FROM users WHERE id = ? AND tenant_id = ? FOR UPDATE`, userID, tenantID).Scan(&current.Username, &current.DisplayName, &current.Version); err != nil {
		return User{}, err
	}
	if current.Version != input.Version {
		return User{}, ErrVersionConflict
	}
	username, displayName, err := input.normalized(current)
	if err != nil {
		return User{}, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE users SET username = ?, username_normalized = ?, display_name = ?, updated_at = now(), version = version + 1 WHERE id = ? AND tenant_id = ?`, username, NormalizeUsername(username), displayName, userID, tenantID); err != nil {
		return User{}, usernameConflict(err)
	}
	if err = tx.Commit(); err != nil {
		return User{}, err
	}
	changes := map[string]any{}
	if username != current.Username {
		changes["username"] = map[string]string{"from": current.Username, "to": username}
	}
	if displayName != current.DisplayName {
		changes["display_name"] = map[string]string{"from": current.DisplayName, "to": displayName}
	}
	s.RecordAudit(ctx, AuditEvent{TenantID: tenantID, ActorKind: actor.Kind, ActorUserID: actor.User.ID, ActorSessionID: actor.SessionID, Action: "user.profile.update", ResourceType: "user", ResourceID: userID, Result: "success", Changes: changes})
	return s.getUser(ctx, tenantID, userID)
}

func (s *Service) getUser(ctx context.Context, tenantID, userID string) (User, error) {
	users, err := s.ListUsers(ctx, tenantID)
	if err != nil {
		return User{}, err
	}
	for _, user := range users {
		if user.ID == userID {
			return user, nil
		}
	}
	return User{}, sql.ErrNoRows
}

// ResetPassword sets somebody else's password, to be changed at the next login.
func (s *Service) ResetPassword(ctx context.Context, actor Principal, tenantID, userID, password string) error {
	return s.setPassword(ctx, actor, tenantID, userID, password, true)
}

// SetPassword sets somebody else's password, or a generated one when password is
// empty, which it then returns. mustChange makes the owner choose their own at
// the next login.
func (s *Service) SetPassword(ctx context.Context, actor Principal, tenantID, userID, password string, mustChange bool) (string, error) {
	generated := ""
	if strings.TrimSpace(password) == "" {
		var err error
		if generated, err = randomPassword(); err != nil {
			return "", err
		}
		password = generated
	}
	if err := s.setPassword(ctx, actor, tenantID, userID, password, mustChange); err != nil {
		return "", err
	}
	return generated, nil
}

func (s *Service) setPassword(ctx context.Context, actor Principal, tenantID, userID, password string, mustChange bool) error {
	if !actor.Has("tenant.users.reset_password") && !actor.Has("platform.users.manage") {
		return ErrPermissionDenied
	}
	if userID == actor.User.ID || userID == SystemUserID {
		return ErrProtectedResource
	}
	if err := ensureActorTenantScope(actor, tenantID); err != nil {
		return err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = ensureTargetUserResettable(ctx, tx, actor, tenantID, userID); err != nil {
		return err
	}
	// The cooldown of a mistyped password belongs to the old password: leaving it
	// would lock the owner out of the one just handed to them. An administrative
	// lock is a status and stays.
	res, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = ?, must_change_password = ?, password_changed_at = now(), failed_login_count = 0, last_failed_login_at = NULL, lock_stage = 0, locked_until = NULL, updated_at = now(), version = version + 1 WHERE id = ? AND tenant_id = ?`, hash, mustChange, userID, tenantID)
	if err != nil {
		return err
	}
	if count, _ := res.RowsAffected(); count == 0 {
		return sql.ErrNoRows
	}
	if _, err = tx.ExecContext(ctx, `UPDATE user_sessions SET revoked_at = now(), revoke_reason = 'password_reset' WHERE user_id = ? AND revoked_at IS NULL`, userID); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.RecordAudit(ctx, AuditEvent{TenantID: tenantID, ActorKind: actor.Kind, ActorUserID: actor.User.ID, ActorSessionID: actor.SessionID, Action: "user.password.reset", ResourceType: "user", ResourceID: userID, Result: "success"})
	return nil
}

// TenantAdmins returns the administrators of every tenant by tenant id, oldest
// first: the one a tenant was created with comes first.
func (s *Service) TenantAdmins(ctx context.Context) (map[string][]User, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT u.id, u.tenant_id, u.username, u.display_name, u.status, u.must_change_password,
		       u.last_login_at, u.created_at, u.updated_at, u.version
		  FROM users u
		 WHERE EXISTS (
		   SELECT 1 FROM user_roles ur JOIN roles r ON r.id = ur.role_id
		    WHERE ur.user_id = u.id AND r.tenant_id = u.tenant_id AND r.system_protected = true
		      AND r.code IN ('tenant_admin', 'platform_super_admin'))
		 ORDER BY u.created_at, u.username_normalized`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]User{}
	for rows.Next() {
		var user User
		var last sql.NullTime
		if err = rows.Scan(&user.ID, &user.TenantID, &user.Username, &user.DisplayName, &user.Status, &user.MustChangePassword, &last, &user.CreatedAt, &user.UpdatedAt, &user.Version); err != nil {
			return nil, err
		}
		if last.Valid {
			user.LastLoginAt = &last.Time
		}
		out[user.TenantID] = append(out[user.TenantID], user)
	}
	return out, rows.Err()
}
