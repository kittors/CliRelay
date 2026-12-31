package enduser

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	sqlapikey "github.com/router-for-me/CLIProxyAPI/v6/internal/storage/sqlstore/apikey"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	log "github.com/sirupsen/logrus"
)

const keyAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

func GenerateAPIKey() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("sk-")
	for _, v := range raw {
		b.WriteByte(keyAlphabet[int(v)%len(keyAlphabet)])
	}
	return b.String(), nil
}

func MaskAPIKey(key string) string {
	key = strings.TrimSpace(key)
	if len(key) <= 10 {
		return key
	}
	return key[:5] + strings.Repeat("•", 16) + key[len(key)-3:]
}

func generateUniqueAPIKeyTx(ctx context.Context, tx *sql.Tx) (string, error) {
	for attempt := 0; attempt < 8; attempt++ {
		plain, err := GenerateAPIKey()
		if err != nil {
			return "", err
		}
		var exists int
		if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_keys WHERE key = ?`, plain).Scan(&exists); err != nil {
			return "", err
		}
		if exists == 0 {
			return plain, nil
		}
	}
	return "", fmt.Errorf("failed to generate unique api key")
}

func (s *Service) insertDefaultKey(ctx context.Context, tx *sql.Tx, tenantID, endUserID, name string) (APIKey, string, error) {
	plain, err := generateUniqueAPIKeyTx(ctx, tx)
	if err != nil {
		return APIKey{}, "", err
	}
	id := uuid.NewString()
	now := time.Now().UTC().Format(time.RFC3339)
	if name == "" {
		name = "default"
	}
	if _, err = tx.ExecContext(ctx, `
		INSERT INTO api_keys (key, id, name, disabled, end_user_id, is_default, tenant_id, created_at, updated_at,
			permission_profile_id, daily_limit, total_quota, spending_limit, daily_spending_limit, five_hour_spending_limit, weekly_spending_limit, monthly_spending_limit,
			concurrency_limit, rpm_limit, tpm_limit, allowed_models, allowed_channels, allowed_channel_groups, system_prompt)
		VALUES (?, ?, ?, 0, ?, true, ?, ?, ?,
			'', 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, '[]', '[]', '[]', '')
	`, plain, id, name, endUserID, tenantID, now, now); err != nil {
		return APIKey{}, "", err
	}
	return APIKey{
		ID: id, TenantID: tenantID, EndUserID: endUserID, Key: plain, KeyMasked: MaskAPIKey(plain),
		Name: name, IsDefault: true, CreatedAt: now, UpdatedAt: now,
	}, plain, nil
}

// ResolveOwnedKeySecret returns the plaintext key for a key owned by this end user.
// Used by the portal to drive usage lookup without re-pasting after login.
func (s *Service) ResolveOwnedKeySecret(ctx context.Context, tenantID, endUserID, keyID string) (string, error) {
	var secret string
	err := s.db.QueryRowContext(ctx, `
		SELECT key FROM api_keys
		WHERE tenant_id = ? AND end_user_id = ? AND id = ? AND disabled = 0
	`, tenantID, endUserID, keyID).Scan(&secret)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return secret, nil
}

func (s *Service) ListKeys(ctx context.Context, tenantID, endUserID string) ([]APIKey, error) {
	if err := requireUUID(tenantID); err != nil {
		return nil, err
	}
	if err := requireUUID(endUserID); err != nil {
		return nil, err
	}
	// 暂停的 Key（disabled 但密钥完好）也列出来，管理员才能在列表里恢复它；已删除的
	// Key 密钥被作废成 sk-deleted-…，不再出现。门户只展示启用的 Key（见 handler）。
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, tenant_id, end_user_id, key, name, disabled, COALESCE(is_default, false),
			COALESCE(created_at, ''), COALESCE(updated_at, ''),
			COALESCE(daily_spending_limit, 0), COALESCE(five_hour_spending_limit, 0), COALESCE(weekly_spending_limit, 0), COALESCE(monthly_spending_limit, 0),
			COALESCE(access_policy, '{}'), COALESCE(pricing, '{}')
		FROM api_keys WHERE tenant_id = ? AND end_user_id = ? AND key NOT LIKE 'sk-deleted-%'
		ORDER BY disabled ASC, is_default DESC, created_at ASC
	`, tenantID, endUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]APIKey, 0)
	ids := make([]string, 0)
	for rows.Next() {
		var k APIKey
		var ownerID sql.NullString
		var disabledInt int
		var isDefault bool
		var policyJSON, pricingJSON string
		if err := rows.Scan(&k.ID, &k.TenantID, &ownerID, &k.Key, &k.Name, &disabledInt, &isDefault, &k.CreatedAt, &k.UpdatedAt, &k.DailySpendingLimit, &k.PeriodSpendingLimits.FiveHour, &k.PeriodSpendingLimits.Week, &k.PeriodSpendingLimits.Month, &policyJSON, &pricingJSON); err != nil {
			return nil, err
		}
		if ownerID.Valid {
			k.EndUserID = ownerID.String
		}
		k.Disabled = disabledInt != 0
		k.PeriodSpendingLimits.Day = k.DailySpendingLimit
		k.IsDefault = isDefault
		k.KeyMasked = MaskAPIKey(k.Key)
		k.Key = "" // never list full secret
		policy := decodeAccountPolicy(k.ID, policyJSON)
		k.QuotaLimits = sqlapikey.OwnedKeyQuotaMatrix(k.PeriodSpendingLimits, policy)
		k.ModelRules = nonNilRules(policy.ModelRules)
		k.Pricing = decodePricing("api key", k.ID, pricingJSON)
		out = append(out, k)
		ids = append(ids, k.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	followed, err := s.followedTemplates(ctx, tenantID, endUserID)
	if err != nil {
		return nil, err
	}
	ownerRates, err := s.ownerPricings(ctx, endUserID)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].TemplateID, out[i].TemplateName = followed[out[i].ID].ID, followed[out[i].ID].Name
		out[i].OwnerPricing = ownerRates[out[i].ID]
	}
	if usage.RuntimeDB() == nil {
		return out, nil
	}
	snapshots, err := usage.QueryAPIKeyQuotaUsageSnapshotsAt(tenantID, ids, time.Now())
	if err != nil {
		return nil, err
	}
	resetCounts, err := usage.ListDailySpendingResetEventCounts(tenantID, ids)
	if err != nil {
		return nil, err
	}
	realSpending, err := usage.QueryRealSpendingByAPIKeyIDsForTenant(tenantID, ids)
	if err != nil {
		return nil, err
	}
	accountSpending, err := usage.QueryAccountSpendingByAPIKeyIDsForTenant(tenantID, ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		snapshot := snapshots[out[i].ID]
		used := snapshot.PeriodSpending()
		out[i].DailySpendingUsed = used.Day
		out[i].LifetimeSpendingUsed = used.Lifetime
		if real, ok := realSpending[out[i].ID]; ok {
			out[i].RealSpending = &real
		}
		if charged, ok := accountSpending[out[i].ID]; ok {
			out[i].AccountSpending = &charged
		}
		out[i].PeriodSpending = quota.BuildPeriodSpending(out[i].PeriodSpendingLimits, used)
		view := keyUsageView(out[i].ID, snapshot, out[i].ModelRules)
		out[i].QuotaUsage = &view
		out[i].DailySpendingResetCount = resetCounts[out[i].ID]
	}
	return out, nil
}

func (s *Service) CreateKey(ctx context.Context, tenantID, endUserID, name string) (CreateKeyResult, error) {
	return s.CreateKeyWithPeriodLimits(ctx, tenantID, endUserID, name, nil)
}

func (s *Service) SetDefaultKey(ctx context.Context, tenantID, endUserID, keyID string) error {
	if err := requireUUID(tenantID); err != nil {
		return err
	}
	if err := requireUUID(endUserID); err != nil {
		return err
	}
	if err := requireUUID(keyID); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var n int
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_keys WHERE tenant_id = ? AND end_user_id = ? AND id = ? AND disabled = 0`, tenantID, endUserID, keyID).Scan(&n); err != nil || n == 0 {
		return ErrNotFound
	}
	if _, err = tx.ExecContext(ctx, `UPDATE api_keys SET is_default = false, updated_at = ? WHERE tenant_id = ? AND end_user_id = ?`, time.Now().UTC().Format(time.RFC3339), tenantID, endUserID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE api_keys SET is_default = true, updated_at = ? WHERE tenant_id = ? AND end_user_id = ? AND id = ?`, time.Now().UTC().Format(time.RFC3339), tenantID, endUserID, keyID); err != nil {
		return err
	}
	return commitKeyChange(ctx, tx, tenantID)
}

func (s *Service) UpdateKeyName(ctx context.Context, tenantID, endUserID, keyID, name string) error {
	return s.UpdateKey(ctx, tenantID, endUserID, keyID, &name, nil)
}

// ensureUniqueKeyName rejects case-insensitive name collisions within one end user.
// Paused keys count: they stay in the list and can be resumed, so a new key with
// the same name would leave two indistinguishable rows.
// excludeKeyID is empty on create; on rename pass the current key id so it can keep its name.
func ensureUniqueKeyName(ctx context.Context, q queryRower, tenantID, endUserID, name, excludeKeyID string) error {
	var exists int
	var err error
	if excludeKeyID == "" {
		err = q.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM api_keys
			WHERE tenant_id = ? AND end_user_id = ? AND key NOT LIKE 'sk-deleted-%' AND LOWER(name) = LOWER(?)
		`, tenantID, endUserID, name).Scan(&exists)
	} else {
		err = q.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM api_keys
			WHERE tenant_id = ? AND end_user_id = ? AND key NOT LIKE 'sk-deleted-%' AND LOWER(name) = LOWER(?) AND id != ?
		`, tenantID, endUserID, name, excludeKeyID).Scan(&exists)
	}
	if err != nil {
		return err
	}
	if exists > 0 {
		return fmt.Errorf("%w: key name %q already exists", ErrDuplicateKeyName, name)
	}
	return nil
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Service) RotateKey(ctx context.Context, tenantID, endUserID, keyID string) (CreateKeyResult, error) {
	var result CreateKeyResult
	if err := requireUUID(tenantID); err != nil {
		return result, err
	}
	if err := requireUUID(endUserID); err != nil {
		return result, err
	}
	if err := requireUUID(keyID); err != nil {
		return result, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback() }()
	var oldSecret string
	if err = tx.QueryRowContext(ctx, `SELECT key FROM api_keys WHERE tenant_id = ? AND end_user_id = ? AND id = ? AND disabled = 0`, tenantID, endUserID, keyID).Scan(&oldSecret); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return result, ErrNotFound
		}
		return result, err
	}
	plain, err := generateUniqueAPIKeyTx(ctx, tx)
	if err != nil {
		return result, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err = tx.ExecContext(ctx, `UPDATE api_keys SET key = ?, updated_at = ? WHERE tenant_id = ? AND end_user_id = ? AND id = ?`, plain, now, tenantID, endUserID, keyID); err != nil {
		return result, err
	}
	if err = commitKeyChange(ctx, tx, tenantID); err != nil {
		return result, err
	}
	if _, backfillErr := usage.BackfillLegacyRequestLogsAPIKeyIDForTenant(context.Background(), tenantID, keyID, oldSecret); backfillErr != nil {
		log.WithError(backfillErr).Warnf("enduser: legacy request log backfill failed after rotating key id %s in tenant %s", keyID, tenantID)
	}
	result.PlaintextKey = plain
	result.APIKey = APIKey{ID: keyID, TenantID: tenantID, EndUserID: endUserID, KeyMasked: MaskAPIKey(plain), UpdatedAt: now}
	return result, nil
}

func (s *Service) DeleteKey(ctx context.Context, tenantID, endUserID, keyID string) error {
	if err := requireUUID(tenantID); err != nil {
		return err
	}
	if err := requireUUID(endUserID); err != nil {
		return err
	}
	if err := requireUUID(keyID); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Lock end user row so concurrent deletes cannot drop below one key.
	// SQLite may not support FOR UPDATE; fall back without the lock clause.
	var lockID string
	if err = tx.QueryRowContext(ctx, `SELECT id FROM end_users WHERE id = ? AND tenant_id = ? FOR UPDATE`, endUserID, tenantID).Scan(&lockID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err2 := tx.QueryRowContext(ctx, `SELECT id FROM end_users WHERE id = ? AND tenant_id = ?`, endUserID, tenantID).Scan(&lockID); err2 != nil {
			if errors.Is(err2, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err2
		}
	}
	var isDefault bool
	var disabledInt int
	var currentKey string
	err = tx.QueryRowContext(ctx, `
		SELECT COALESCE(is_default, false), disabled, key
		FROM api_keys WHERE tenant_id = ? AND end_user_id = ? AND id = ?
	`, tenantID, endUserID, keyID).Scan(&isDefault, &disabledInt, &currentKey)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	// Soft-delete keeps the row (stable id → request_logs ownership) but
	// permanently invalidates the secret so the deleted key can never auth
	// again, including via accidental re-enable in management UI.
	needTombstone := !strings.HasPrefix(strings.TrimSpace(currentKey), "sk-deleted-")
	if disabledInt != 0 {
		// Already soft-deleted/disabled: only ensure secret is tombstoned.
		if needTombstone {
			tombstone, genErr := GenerateAPIKey()
			if genErr != nil {
				return genErr
			}
			tombstone = "sk-deleted-" + strings.TrimPrefix(tombstone, "sk-")
			if _, err = tx.ExecContext(ctx, `
				UPDATE api_keys SET key = ?, is_default = false, updated_at = ?
				WHERE tenant_id = ? AND end_user_id = ? AND id = ?
			`, tombstone, now, tenantID, endUserID, keyID); err != nil {
				return err
			}
		}
		return commitKeyChange(ctx, tx, tenantID)
	}
	var count int
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_keys WHERE tenant_id = ? AND end_user_id = ? AND disabled = 0`, tenantID, endUserID).Scan(&count); err != nil {
		return err
	}
	if count <= 1 {
		return ErrLastKey
	}
	tombstone, genErr := GenerateAPIKey()
	if genErr != nil {
		return genErr
	}
	// Prefix makes tombstones obvious in DB; still unique via random suffix.
	tombstone = "sk-deleted-" + strings.TrimPrefix(tombstone, "sk-")
	if _, err = tx.ExecContext(ctx, `
		UPDATE api_keys SET key = ?, disabled = 1, is_default = false, updated_at = ?
		WHERE tenant_id = ? AND end_user_id = ? AND id = ? AND disabled = 0
	`, tombstone, now, tenantID, endUserID, keyID); err != nil {
		return err
	}
	if isDefault {
		// promote oldest remaining
		if _, err = tx.ExecContext(ctx, `
			UPDATE api_keys SET is_default = true, updated_at = ?
			WHERE id = (
				SELECT id FROM api_keys WHERE tenant_id = ? AND end_user_id = ? AND disabled = 0 ORDER BY created_at ASC LIMIT 1
			)
		`, now, tenantID, endUserID); err != nil {
			return err
		}
	}
	return commitKeyChange(ctx, tx, tenantID)
}
