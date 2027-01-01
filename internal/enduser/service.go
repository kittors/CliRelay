package enduser

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	sqlapikey "github.com/router-for-me/CLIProxyAPI/v6/internal/storage/sqlstore/apikey"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	log "github.com/sirupsen/logrus"
)

var (
	ErrInvalidCredentials      = errors.New("invalid credentials")
	ErrAccountDisabled         = errors.New("account disabled")
	ErrAccountLocked           = errors.New("account locked")
	ErrMustChangePassword      = errors.New("must change password")
	ErrSessionExpired          = errors.New("session expired")
	ErrSessionRevoked          = errors.New("session revoked")
	ErrPermissionDenied        = errors.New("permission denied")
	ErrTenantScope             = errors.New("tenant scope forbidden")
	ErrTenantSuspended         = errors.New("tenant suspended")
	ErrTenantExpired           = errors.New("tenant expired")
	ErrValidation              = errors.New("validation failed")
	ErrDuplicateKeyName        = errors.New("duplicate key name")
	ErrLastKey                 = errors.New("cannot delete last api key")
	ErrDuplicateTemplateName   = errors.New("duplicate key template name")
	ErrTooManyTemplates        = errors.New("too many key templates")
	ErrTemplateChanged         = errors.New("key template was changed by somebody else")
	ErrNotFound                = errors.New("not found")
	ErrPeriodDayLegacyConflict = errors.New("period day legacy conflict")
	// ErrQuotaLegacyConflict：同一个额度格子在旧字段（daily-limit 等）与 quota-limits
	// 中给出了不同的值。
	ErrQuotaLegacyConflict = errors.New("quota limits legacy conflict")
)

const (
	defaultAccessTTL  = 12 * time.Hour
	defaultRefreshTTL = 30 * 24 * time.Hour
	loginFailStep     = 5
	accessPrefix      = "cpt_"
	refreshPrefix     = "cpr_usr_"
	// bcrypt hash of a never-used password for timing equalization
	dummyPasswordHash = "$2a$10$7EqJtq98hPqEX7fNZaFWoO5fKvR2qv4V5BfQWqHkVq3VP7N5x5V7e"
)

type Service struct {
	db *sql.DB
}

var (
	defaultMu      sync.RWMutex
	defaultService *Service
)

func SetDefault(s *Service) {
	defaultMu.Lock()
	defaultService = s
	defaultMu.Unlock()
}

func Default() *Service {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	return defaultService
}

func NewService(db *sql.DB) *Service {
	if db != nil {
		_ = usage.EnsureEndUserQuotaColumns(db)
		for _, column := range []string{"five_hour_spending_limit", "weekly_spending_limit", "monthly_spending_limit"} {
			if _, err := db.Exec("ALTER TABLE api_keys ADD COLUMN " + column + " REAL NOT NULL DEFAULT 0"); err != nil {
				message := strings.ToLower(err.Error())
				if !strings.Contains(message, "duplicate") && !strings.Contains(message, "no such table") {
					log.Warnf("enduser: migrate api_keys.%s: %v", column, err)
				}
			}
		}
	}
	return &Service{db: db}
}

func (s *Service) ensureTenantActive(ctx context.Context, tenantID string) error {
	var status, tenantType string
	var expires sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT status, type, expires_at FROM tenants WHERE id = ?`, tenantID).Scan(&status, &tenantType, &expires)
	if err != nil {
		return err
	}
	if status != "active" {
		return ErrTenantSuspended
	}
	if tenantType != "system" && expires.Valid && !expires.Time.After(time.Now()) {
		return ErrTenantExpired
	}
	return nil
}

func (s *Service) tenantTTL(ctx context.Context, tenantID string) (access, refresh time.Duration) {
	access, refresh = defaultAccessTTL, defaultRefreshTTL
	if s == nil || s.db == nil {
		return
	}
	return tenantTTLFrom(ctx, s.db, tenantID)
}

// tenantTTLFrom reads the tenant's session lifetimes through a connection or an
// open transaction.
func tenantTTLFrom(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, tenantID string) (access, refresh time.Duration) {
	access, refresh = defaultAccessTTL, defaultRefreshTTL
	var a, r sql.NullInt64
	_ = db.QueryRowContext(ctx, `SELECT access_token_ttl_seconds, refresh_token_ttl_seconds FROM tenants WHERE id = ?`, tenantID).Scan(&a, &r)
	if a.Valid && a.Int64 > 0 {
		access = time.Duration(a.Int64) * time.Second
	}
	if r.Valid && r.Int64 > 0 {
		refresh = time.Duration(r.Int64) * time.Second
	}
	return
}

const userSelect = `SELECT id, tenant_id, username, display_name, status, must_change_password,
	last_login_at, failed_login_count, lock_stage, locked_until, created_at, updated_at, version,
	COALESCE(permission_profile_id, ''), COALESCE(daily_limit, 0), COALESCE(total_quota, 0),
	COALESCE(spending_limit, 0), COALESCE(daily_spending_limit, 0),
	COALESCE(five_hour_spending_limit, 0), COALESCE(weekly_spending_limit, 0), COALESCE(monthly_spending_limit, 0),
	COALESCE(concurrency_limit, 0), COALESCE(rpm_limit, 0), COALESCE(tpm_limit, 0),
	COALESCE(allowed_models, '[]'), COALESCE(allowed_channels, '[]'), COALESCE(allowed_channel_groups, '[]'),
	COALESCE(system_prompt, ''), COALESCE(access_policy, '{}'), COALESCE(pricing, '{}'),
	COALESCE(bonus_requests, 0), COALESCE(bonus_tokens, 0)
	FROM end_users`

func scanUser(scanner interface{ Scan(dest ...any) error }) (User, error) {
	var u User
	var lastLogin, lockedUntil sql.NullTime
	var modelsJSON, channelsJSON, groupsJSON, policyJSON, pricingJSON string
	err := scanner.Scan(
		&u.ID, &u.TenantID, &u.Username, &u.DisplayName, &u.Status,
		&u.MustChangePassword, &lastLogin, &u.FailedLoginCount, &u.LockStage, &lockedUntil,
		&u.CreatedAt, &u.UpdatedAt, &u.Version,
		&u.PermissionProfileID, &u.DailyLimit, &u.TotalQuota, &u.SpendingLimit, &u.DailySpendingLimit,
		&u.PeriodSpendingLimits.FiveHour, &u.PeriodSpendingLimits.Week, &u.PeriodSpendingLimits.Month, &u.ConcurrencyLimit, &u.RPMLimit, &u.TPMLimit,
		&modelsJSON, &channelsJSON, &groupsJSON, &u.SystemPrompt, &policyJSON, &pricingJSON,
		&u.Bonus.Requests, &u.Bonus.Tokens,
	)
	if err != nil {
		return u, err
	}
	if lastLogin.Valid {
		t := lastLogin.Time
		u.LastLoginAt = &t
	}
	if lockedUntil.Valid {
		t := lockedUntil.Time
		u.LockedUntil = &t
	}
	u.PeriodSpendingLimits.Day = u.DailySpendingLimit
	u.AllowedModels = decodeJSONStringList(modelsJSON)
	u.AllowedChannels = decodeJSONStringList(channelsJSON)
	u.AllowedChannelGroups = decodeJSONStringList(groupsJSON)
	policy := decodeAccountPolicy(u.ID, policyJSON)
	if strings.TrimSpace(u.PermissionProfileID) == "" {
		// 绑着模板的账号在叠加模板时才加上（usage.EffectiveEndUserQuotaWithProfiles）。
		u.TotalQuota += int(u.Bonus.Requests)
		policy.Limits.Tokens.Lifetime += u.Bonus.Tokens
	}
	setUserAccessPolicy(&u, policy)
	u.Pricing = decodePricing("account", u.ID, pricingJSON)
	return u, nil
}

func ensureActorTenantScope(actor identity.Principal, tenantID string) error {
	if actor.PlatformAdmin || tenantID == actor.EffectiveTenant.ID {
		return nil
	}
	return ErrTenantScope
}

func requireUUID(id string) error {
	if _, err := uuid.Parse(strings.TrimSpace(id)); err != nil {
		return ErrNotFound
	}
	return nil
}

func decodeJSONStringList(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

func encodeJSONStringList(values []string) string {
	if len(values) == 0 {
		return "[]"
	}
	b, err := json.Marshal(values)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func clampNonNegInt(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

func clampNonNegFloat(v float64) float64 {
	if v < 0 {
		return 0
	}
	return v
}

func (s *Service) GetUser(ctx context.Context, tenantID, userID string) (User, error) {
	if err := requireUUID(tenantID); err != nil {
		return User{}, err
	}
	if err := requireUUID(userID); err != nil {
		return User{}, err
	}
	row := s.db.QueryRowContext(ctx, userSelect+` WHERE tenant_id = ? AND id = ?`, tenantID, userID)
	u, err := scanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}

func (s *Service) ListUsers(ctx context.Context, actor identity.Principal, tenantID string) ([]User, error) {
	if !actor.Has("end_users.read") && !actor.PlatformAdmin {
		return nil, ErrPermissionDenied
	}
	if err := ensureActorTenantScope(actor, tenantID); err != nil {
		return nil, err
	}
	if err := requireUUID(tenantID); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, userSelect+` WHERE tenant_id = ? ORDER BY created_at DESC`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]User, 0)
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	counts, err := s.apiKeyCountsByUser(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].APIKeyCount = counts[out[i].ID]
	}
	return out, nil
}

func (s *Service) apiKeyCountsByUser(ctx context.Context, tenantID string) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT end_user_id, COUNT(*) FROM api_keys
		WHERE tenant_id = ? AND end_user_id IS NOT NULL AND disabled = 0
		GROUP BY end_user_id
	`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]int)
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

func (s *Service) uniqueUsername(ctx context.Context, tx *sql.Tx, _ string, base string) (string, error) {
	return s.uniqueUsernameExcluding(ctx, tx, base, "")
}

func (s *Service) uniqueUsernameExcluding(ctx context.Context, tx *sql.Tx, base, excludeUserID string) (string, error) {
	// Global unique usernames (portal login is not tenant-scoped).
	base = NormalizeUsername(base)
	if base == "" {
		base = randomUserSlug()
	}
	candidate := base
	for i := 2; i < 1000; i++ {
		var n int
		var err error
		if excludeUserID != "" {
			err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM end_users WHERE username_normalized = ? AND id <> ?`, candidate, excludeUserID).Scan(&n)
		} else {
			err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM end_users WHERE username_normalized = ?`, candidate).Scan(&n)
		}
		if err != nil {
			return "", err
		}
		if n == 0 {
			return candidate, nil
		}
		candidate = fmt.Sprintf("%s%d", base, i)
	}
	return "", fmt.Errorf("%w: cannot allocate unique username", ErrValidation)
}

// CreateUserOption adjusts CreateUser.
type CreateUserOption func(*createUserOptions)

type createUserOptions struct {
	profileID string
}

// WithPermissionProfile binds the new account to a permission profile in the same
// transaction, so accounts can be provisioned from a template in one step.
func WithPermissionProfile(profileID string) CreateUserOption {
	return func(o *createUserOptions) { o.profileID = strings.TrimSpace(profileID) }
}

func (s *Service) CreateUser(ctx context.Context, actor identity.Principal, tenantID, username, displayName, password string, opts ...CreateUserOption) (CreateUserResult, error) {
	var result CreateUserResult
	var options createUserOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&options)
		}
	}
	if !actor.Has("end_users.write") && !actor.PlatformAdmin {
		return result, ErrPermissionDenied
	}
	if err := ensureActorTenantScope(actor, tenantID); err != nil {
		return result, err
	}
	if err := requireUUID(tenantID); err != nil {
		return result, err
	}
	displayName = strings.TrimSpace(displayName)
	if displayName == "" || len(displayName) > 128 {
		return result, fmt.Errorf("%w: display_name required", ErrValidation)
	}
	generated := ""
	if strings.TrimSpace(password) == "" {
		var err error
		generated, err = randomPassword()
		if err != nil {
			return result, err
		}
		password = generated
	}
	hash, err := HashPassword(password)
	if err != nil {
		return result, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback() }()

	base := strings.TrimSpace(username)
	if base == "" {
		base = UsernameFromDisplay(displayName)
	}
	uname, err := s.uniqueUsername(ctx, tx, tenantID, base)
	if err != nil {
		return result, err
	}
	userID := uuid.NewString()
	mustChange := true // admin-created portal users always change once
	if _, err = tx.ExecContext(ctx, `
		INSERT INTO end_users (id, tenant_id, username, username_normalized, display_name, password_hash, must_change_password)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, userID, tenantID, uname, NormalizeUsername(uname), displayName, hash, mustChange); err != nil {
		return result, err
	}
	if options.profileID != "" {
		profile, err := sqlapikey.LoadPermissionProfileTx(ctx, tx, tenantID, options.profileID)
		if err != nil {
			return result, err
		}
		if profile == nil {
			return result, fmt.Errorf("%w: permission profile %s not found", ErrValidation, options.profileID)
		}
		if _, err = tx.ExecContext(ctx, `UPDATE end_users SET permission_profile_id = ? WHERE id = ? AND tenant_id = ?`, options.profileID, userID, tenantID); err != nil {
			return result, err
		}
		if err = copyProfileToAccountTx(ctx, tx, tenantID, userID, *profile); err != nil {
			return result, err
		}
	}
	key, plain, err := s.insertDefaultKey(ctx, tx, tenantID, userID, displayName)
	if err != nil {
		return result, err
	}
	if err = commitKeyChange(ctx, tx, tenantID); err != nil {
		return result, err
	}
	u, err := s.GetUser(ctx, tenantID, userID)
	if err != nil {
		return result, err
	}
	key.Key = plain
	result = CreateUserResult{User: u, GeneratedPassword: generated, DefaultAPIKey: &key}
	return result, nil
}

func (s *Service) ResetPassword(ctx context.Context, actor identity.Principal, tenantID, userID, password string) (string, error) {
	if !actor.Has("end_users.write") && !actor.PlatformAdmin {
		return "", ErrPermissionDenied
	}
	if err := ensureActorTenantScope(actor, tenantID); err != nil {
		return "", err
	}
	if err := requireUUID(tenantID); err != nil {
		return "", err
	}
	if err := requireUUID(userID); err != nil {
		return "", err
	}
	generated := ""
	if strings.TrimSpace(password) == "" {
		var err error
		generated, err = randomPassword()
		if err != nil {
			return "", err
		}
		password = generated
	}
	hash, err := HashPassword(password)
	if err != nil {
		return "", err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `
		UPDATE end_users SET password_hash = ?, must_change_password = true, password_changed_at = CURRENT_TIMESTAMP,
			failed_login_count = 0, lock_stage = 0, locked_until = NULL,
			status = CASE WHEN status = 'locked' THEN 'active' ELSE status END,
			updated_at = CURRENT_TIMESTAMP, version = version + 1
		WHERE id = ? AND tenant_id = ?
	`, hash, userID, tenantID)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", ErrNotFound
	}
	if _, err = tx.ExecContext(ctx, `
		UPDATE end_user_sessions SET revoked_at = CURRENT_TIMESTAMP, revoke_reason = 'password_reset'
		WHERE end_user_id = ? AND revoked_at IS NULL
	`, userID); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return generated, nil
}

func (s *Service) DeleteUser(ctx context.Context, actor identity.Principal, tenantID, userID string) error {
	if !actor.Has("end_users.write") && !actor.PlatformAdmin {
		return ErrPermissionDenied
	}
	if err := ensureActorTenantScope(actor, tenantID); err != nil {
		return err
	}
	if err := requireUUID(tenantID); err != nil {
		return err
	}
	if err := requireUUID(userID); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Disable keys so API access ends with the account; then unbind (not resurrected by one-shot backfill).
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err = tx.ExecContext(ctx, `
		UPDATE api_keys SET disabled = 1, is_default = false, end_user_id = NULL, updated_at = ?
		WHERE tenant_id = ? AND end_user_id = ?
	`, now, tenantID, userID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `
		UPDATE end_user_sessions SET revoked_at = CURRENT_TIMESTAMP, revoke_reason = 'user_deleted'
		WHERE end_user_id = ? AND revoked_at IS NULL
	`, userID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `
		DELETE FROM end_user_daily_spending_resets WHERE tenant_id = ? AND end_user_id = ?
	`, tenantID, userID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `
		DELETE FROM end_user_daily_spending_reset_events WHERE tenant_id = ? AND end_user_id = ?
	`, tenantID, userID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM end_users WHERE id = ? AND tenant_id = ?`, userID, tenantID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return commitKeyChange(ctx, tx, tenantID)
}
