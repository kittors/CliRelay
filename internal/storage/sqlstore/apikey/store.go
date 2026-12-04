package apikey

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/configsync"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	log "github.com/sirupsen/logrus"
)

type APIKeyRow struct {
	TenantID                string                     `json:"tenant_id,omitempty"`
	ID                      string                     `json:"id,omitempty"`
	Key                     string                     `json:"key"`
	Name                    string                     `json:"name,omitempty"`
	Disabled                bool                       `json:"disabled,omitempty"`
	EndUserID               string                     `json:"end_user_id,omitempty"`
	IsDefault               bool                       `json:"is_default,omitempty"`
	PermissionProfileID     string                     `json:"permission-profile-id,omitempty"`
	DailyLimit              int                        `json:"daily-limit,omitempty"`
	TotalQuota              int                        `json:"total-quota,omitempty"`
	SpendingLimit           float64                    `json:"spending-limit,omitempty"`
	DailySpendingLimit      float64                    `json:"daily-spending-limit,omitempty"`
	PeriodSpendingLimits    quota.PeriodSpendingLimits `json:"period-spending-limits"`
	PeriodSpending          []quota.PeriodSpending     `json:"period-spending,omitempty"`
	LifetimeSpendingUsed    float64                    `json:"lifetime-spending-used"`
	DailySpendingUsed       float64                    `json:"daily-spending-used"`
	DailySpendingResetCount int                        `json:"daily-spending-reset-count,omitempty"`
	ConcurrencyLimit        int                        `json:"concurrency-limit,omitempty"`
	RPMLimit                int                        `json:"rpm-limit,omitempty"`
	TPMLimit                int                        `json:"tpm-limit,omitempty"`
	AllowedModels           []string                   `json:"allowed-models,omitempty"`
	AllowedChannels         []string                   `json:"allowed-channels,omitempty"`
	AllowedChannelGroups    []string                   `json:"allowed-channel-groups,omitempty"`
	SystemPrompt            string                     `json:"system-prompt,omitempty"`
	CreatedAt               string                     `json:"created-at,omitempty"`
	UpdatedAt               string                     `json:"updated_at,omitempty"`
	// AccessPolicy 是 access_policy 列：固定列之外的额度格子与按模型规则。
	// 不参与通用 Key 接口的 JSON（那里没有校验它的路径），只经 owner 作用域的
	// 账号 Key 接口读写；Upsert/UpdateByID 不改写它，ReplaceAll 保留原值。
	AccessPolicy quota.AccessPolicy `json:"-"`
}

type PermissionProfileSnapshot struct {
	ID                   string
	DailyLimit           int
	TotalQuota           int
	DailySpendingLimit   float64
	PeriodSpendingLimits quota.PeriodSpendingLimits
	ConcurrencyLimit     int
	RPMLimit             int
	TPMLimit             int
	AllowedModels        []string
	AllowedChannels      []string
	AllowedChannelGroups []string
	SystemPrompt         string
	AccessPolicy         quota.AccessPolicy
}

type Store struct {
	db       *sql.DB
	tenantID string
}

const systemTenantID = "00000000-0000-0000-0000-000000000001"

func NewStore(db *sql.DB) Store {
	return NewTenantStore(db, systemTenantID)
}

func NewTenantStore(db *sql.DB, tenantID string) Store {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = systemTenantID
	}
	return Store{db: db, tenantID: tenantID}
}

func (s Store) Available() bool {
	return s.db != nil
}

func (s Store) Count() int64 {
	if s.db == nil {
		return 0
	}

	var count int64
	if err := s.db.QueryRow("SELECT COUNT(*) FROM api_keys WHERE tenant_id = ?", s.tenantID).Scan(&count); err != nil {
		log.Warnf("sqlite/apikey: count api_keys: %v", err)
		return 0
	}
	return count
}

func (s Store) ListAll() []APIKeyRow {
	if s.db == nil {
		return nil
	}

	rows, err := s.db.Query(`SELECT tenant_id, key, name, disabled, id, daily_limit, total_quota,
		permission_profile_id, spending_limit, daily_spending_limit, five_hour_spending_limit, weekly_spending_limit, monthly_spending_limit, concurrency_limit, rpm_limit, tpm_limit,
		allowed_models, allowed_channels, allowed_channel_groups, system_prompt, created_at, updated_at,
		end_user_id, is_default, access_policy
		FROM api_keys ORDER BY tenant_id ASC, created_at ASC`)
	if err != nil {
		log.Errorf("sqlite/apikey: list all api_keys: %v", err)
		return nil
	}
	defer rows.Close()

	result := make([]APIKeyRow, 0)
	for rows.Next() {
		entry, ok := scanAPIKeyRowWithTenant(rows)
		if ok {
			result = append(result, *entry)
		}
	}
	if err := rows.Err(); err != nil {
		log.Warnf("sqlite/apikey: scan all api_keys rows: %v", err)
	}
	return result
}

func (s Store) List() []APIKeyRow {
	if s.db == nil {
		return nil
	}

	rows, err := s.db.Query(`SELECT key, name, disabled, id, daily_limit, total_quota,
		permission_profile_id, spending_limit, daily_spending_limit, five_hour_spending_limit, weekly_spending_limit, monthly_spending_limit, concurrency_limit, rpm_limit, tpm_limit,
		allowed_models, allowed_channels, allowed_channel_groups, system_prompt, created_at, updated_at,
		end_user_id, is_default, access_policy
		FROM api_keys WHERE tenant_id = ? ORDER BY created_at ASC`, s.tenantID)
	if err != nil {
		log.Errorf("sqlite/apikey: list api_keys: %v", err)
		return nil
	}
	defer rows.Close()

	items := scanAPIKeyRows(rows)
	for i := range items {
		items[i].TenantID = s.tenantID
	}
	return items
}

func (s Store) Get(key string) *APIKeyRow {
	if s.db == nil {
		return nil
	}

	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return nil
	}

	row := s.db.QueryRow(`SELECT key, name, disabled, id, daily_limit, total_quota,
		permission_profile_id, spending_limit, daily_spending_limit, five_hour_spending_limit, weekly_spending_limit, monthly_spending_limit, concurrency_limit, rpm_limit, tpm_limit,
		allowed_models, allowed_channels, allowed_channel_groups, system_prompt, created_at, updated_at,
		end_user_id, is_default, access_policy
		FROM api_keys WHERE tenant_id = ? AND key = ?`, s.tenantID, trimmed)
	entry, ok := scanAPIKeyRow(row)
	if !ok {
		return nil
	}
	entry.TenantID = s.tenantID
	return entry
}

// GetAnyTenant resolves a globally unique API key secret without assuming the
// system tenant. Public authentication starts from the presented secret, so
// tenant scope can only be applied after this lookup succeeds.
func (s Store) GetAnyTenant(key string) *APIKeyRow {
	if s.db == nil {
		return nil
	}

	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return nil
	}

	row := s.db.QueryRow(`SELECT tenant_id, key, name, disabled, id, daily_limit, total_quota,
		permission_profile_id, spending_limit, daily_spending_limit, five_hour_spending_limit, weekly_spending_limit, monthly_spending_limit, concurrency_limit, rpm_limit, tpm_limit,
		allowed_models, allowed_channels, allowed_channel_groups, system_prompt, created_at, updated_at,
		end_user_id, is_default, access_policy
		FROM api_keys WHERE key = ?`, trimmed)
	entry, ok := scanAPIKeyRowWithTenant(row)
	if !ok {
		return nil
	}
	return entry
}

func (s Store) GetByID(id string) *APIKeyRow {
	if s.db == nil {
		return nil
	}

	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return nil
	}

	row := s.db.QueryRow(`SELECT key, name, disabled, id, daily_limit, total_quota,
		permission_profile_id, spending_limit, daily_spending_limit, five_hour_spending_limit, weekly_spending_limit, monthly_spending_limit, concurrency_limit, rpm_limit, tpm_limit,
		allowed_models, allowed_channels, allowed_channel_groups, system_prompt, created_at, updated_at,
		end_user_id, is_default, access_policy
		FROM api_keys WHERE tenant_id = ? AND id = ?`, s.tenantID, trimmed)
	entry, ok := scanAPIKeyRow(row)
	if !ok {
		return nil
	}
	entry.TenantID = s.tenantID
	return entry
}

// GetByIDAnyTenant resolves a globally unique stable key id without assuming
// the system tenant.
func (s Store) GetByIDAnyTenant(id string) *APIKeyRow {
	if s.db == nil {
		return nil
	}

	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return nil
	}

	row := s.db.QueryRow(`SELECT tenant_id, key, name, disabled, id, daily_limit, total_quota,
		permission_profile_id, spending_limit, daily_spending_limit, five_hour_spending_limit, weekly_spending_limit, monthly_spending_limit, concurrency_limit, rpm_limit, tpm_limit,
		allowed_models, allowed_channels, allowed_channel_groups, system_prompt, created_at, updated_at,
		end_user_id, is_default, access_policy
		FROM api_keys WHERE id = ?`, trimmed)
	entry, ok := scanAPIKeyRowWithTenant(row)
	if !ok {
		return nil
	}
	return entry
}

func (s Store) Upsert(entry APIKeyRow) error {
	if s.db == nil {
		return fmt.Errorf("database not initialised")
	}

	entry = normalizeRow(entry)
	if entry.Key == "" {
		return fmt.Errorf("key is required")
	}
	if entry.ID == "" {
		if existing := s.Get(entry.Key); existing != nil && existing.ID != "" {
			entry.ID = existing.ID
		} else {
			entry.ID = uuid.NewString()
		}
	}
	// Preserve ownership if caller omitted end_user_id, then force account-level quota semantics.
	if strings.TrimSpace(entry.EndUserID) == "" {
		if existing := s.GetByID(entry.ID); existing != nil && existing.EndUserID != "" {
			entry.EndUserID = existing.EndUserID
		} else if existing := s.Get(entry.Key); existing != nil && existing.EndUserID != "" {
			entry.EndUserID = existing.EndUserID
		}
	}
	stripOwnedKeyAccountManagedFields(&entry)

	now := time.Now().UTC().Format(time.RFC3339)
	if entry.CreatedAt == "" {
		entry.CreatedAt = now
	}

	disabledInt := 0
	if entry.Disabled {
		disabledInt = 1
	}
	// Pass bool for is_default: Postgres column is BOOLEAN; SQLite accepts 0/1 via bool too.
	isDefault := entry.IsDefault
	var endUserID any
	if strings.TrimSpace(entry.EndUserID) != "" {
		endUserID = strings.TrimSpace(entry.EndUserID)
	}

	result, err := s.execKeyWrite(`INSERT INTO api_keys
		(tenant_id, key, id, name, disabled, permission_profile_id, daily_limit, total_quota, spending_limit, daily_spending_limit, five_hour_spending_limit, weekly_spending_limit, monthly_spending_limit,
		 concurrency_limit, rpm_limit, tpm_limit, allowed_models, allowed_channels, allowed_channel_groups, system_prompt, created_at, updated_at,
		 end_user_id, is_default)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET
			id=excluded.id,
			name=excluded.name, disabled=excluded.disabled,
			permission_profile_id=excluded.permission_profile_id,
			daily_limit=excluded.daily_limit, total_quota=excluded.total_quota,
			spending_limit=excluded.spending_limit, daily_spending_limit=excluded.daily_spending_limit,
			five_hour_spending_limit=excluded.five_hour_spending_limit, weekly_spending_limit=excluded.weekly_spending_limit, monthly_spending_limit=excluded.monthly_spending_limit,
			concurrency_limit=excluded.concurrency_limit,
			rpm_limit=excluded.rpm_limit, tpm_limit=excluded.tpm_limit,
			allowed_models=excluded.allowed_models, allowed_channels=excluded.allowed_channels,
			allowed_channel_groups=excluded.allowed_channel_groups,
			system_prompt=excluded.system_prompt,
			end_user_id=COALESCE(excluded.end_user_id, api_keys.end_user_id),
			is_default=CASE WHEN excluded.end_user_id IS NOT NULL THEN excluded.is_default ELSE api_keys.is_default END,
			updated_at=excluded.updated_at
		WHERE api_keys.tenant_id = excluded.tenant_id`,
		s.tenantID, entry.Key, entry.ID, entry.Name, disabledInt, entry.PermissionProfileID,
		entry.DailyLimit, entry.TotalQuota, entry.SpendingLimit, entry.DailySpendingLimit,
		entry.PeriodSpendingLimits.FiveHour, entry.PeriodSpendingLimits.Week, entry.PeriodSpendingLimits.Month, entry.ConcurrencyLimit, entry.RPMLimit, entry.TPMLimit,
		mustJSONStringList(entry.AllowedModels), mustJSONStringList(entry.AllowedChannels),
		mustJSONStringList(entry.AllowedChannelGroups), entry.SystemPrompt,
		entry.CreatedAt, now, endUserID, isDefault,
	)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return fmt.Errorf("api key already belongs to another tenant")
	}
	return nil
}

func (s Store) UpdateByID(entry APIKeyRow) error {
	if s.db == nil {
		return fmt.Errorf("database not initialised")
	}

	entry = normalizeRow(entry)
	if entry.ID == "" {
		return fmt.Errorf("id is required")
	}
	if entry.Key == "" {
		return fmt.Errorf("key is required")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var owner sql.NullString
	var createdAt string
	var wasDefault bool
	if err = tx.QueryRow(`
		SELECT end_user_id, created_at, COALESCE(is_default, false)
		FROM api_keys WHERE tenant_id = ? AND id = ?
	`, s.tenantID, entry.ID).Scan(&owner, &createdAt, &wasDefault); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}
	ownerID := ""
	if owner.Valid {
		ownerID = strings.TrimSpace(owner.String)
	}
	if ownerID != "" {
		if err = lockOwnedEndUser(tx, ownerID); err != nil {
			return err
		}
		if err = tx.QueryRow(`SELECT COALESCE(daily_spending_limit,0), COALESCE(five_hour_spending_limit,0), COALESCE(weekly_spending_limit,0), COALESCE(monthly_spending_limit,0) FROM api_keys WHERE tenant_id = ? AND id = ?`, s.tenantID, entry.ID).
			Scan(&entry.PeriodSpendingLimits.Day, &entry.PeriodSpendingLimits.FiveHour, &entry.PeriodSpendingLimits.Week, &entry.PeriodSpendingLimits.Month); err != nil {
			return err
		}
		entry.DailySpendingLimit = entry.PeriodSpendingLimits.Day
		entry.EndUserID = ownerID
		entry.IsDefault = wasDefault && !entry.Disabled
	} else {
		entry.EndUserID = ""
		entry.IsDefault = false
	}
	if entry.CreatedAt == "" {
		entry.CreatedAt = createdAt
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if entry.CreatedAt == "" {
		entry.CreatedAt = now
	}
	stripOwnedKeyAccountManagedFields(&entry)

	disabledInt := 0
	if entry.Disabled {
		disabledInt = 1
	}
	result, err := tx.Exec(`UPDATE api_keys SET
		key = ?, name = ?, disabled = ?, permission_profile_id = ?, daily_limit = ?, total_quota = ?,
		spending_limit = ?, daily_spending_limit = ?, five_hour_spending_limit = ?, weekly_spending_limit = ?, monthly_spending_limit = ?, concurrency_limit = ?, rpm_limit = ?, tpm_limit = ?,
		allowed_models = ?, allowed_channels = ?, allowed_channel_groups = ?, system_prompt = ?,
		created_at = ?, updated_at = ?, is_default = ?
		WHERE tenant_id = ? AND id = ?`,
		entry.Key, entry.Name, disabledInt, entry.PermissionProfileID, entry.DailyLimit, entry.TotalQuota,
		entry.SpendingLimit, entry.DailySpendingLimit, entry.PeriodSpendingLimits.FiveHour, entry.PeriodSpendingLimits.Week, entry.PeriodSpendingLimits.Month,
		entry.ConcurrencyLimit, entry.RPMLimit, entry.TPMLimit,
		mustJSONStringList(entry.AllowedModels), mustJSONStringList(entry.AllowedChannels),
		mustJSONStringList(entry.AllowedChannelGroups), entry.SystemPrompt,
		entry.CreatedAt, now, entry.IsDefault, s.tenantID, entry.ID,
	)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return nil
	}
	if ownerID != "" {
		if err = ensureOwnedActiveKeyAndDefault(tx, s.tenantID, ownerID, now); err != nil {
			return err
		}
	}
	return configsync.BumpAndCommit(context.Background(), tx, configsync.DomainAPIKeys, s.tenantID)
}

func (s Store) Delete(key string) error {
	return s.deleteOwnedGuarded("key = ?", key)
}

func (s Store) DeleteByID(id string) error {
	return s.deleteOwnedGuarded("id = ?", id)
}
