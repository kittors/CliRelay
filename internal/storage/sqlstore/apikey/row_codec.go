package apikey

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	log "github.com/sirupsen/logrus"
)

type scanner interface {
	Scan(dest ...any) error
}

func (r APIKeyRow) ToConfigEntry() config.APIKeyEntry {
	return config.APIKeyEntry{
		ID:                   r.ID,
		Key:                  r.Key,
		Name:                 r.Name,
		Disabled:             r.Disabled,
		PermissionProfileID:  r.PermissionProfileID,
		DailyLimit:           r.DailyLimit,
		TotalQuota:           r.TotalQuota,
		SpendingLimit:        r.SpendingLimit,
		DailySpendingLimit:   r.DailySpendingLimit,
		PeriodSpendingLimits: r.PeriodSpendingLimits,
		PeriodSpending:       r.PeriodSpending,
		LifetimeSpendingUsed: r.LifetimeSpendingUsed,
		ConcurrencyLimit:     r.ConcurrencyLimit,
		RPMLimit:             r.RPMLimit,
		TPMLimit:             r.TPMLimit,
		AllowedModels:        r.AllowedModels,
		AllowedChannels:      r.AllowedChannels,
		AllowedChannelGroups: r.AllowedChannelGroups,
		SystemPrompt:         r.SystemPrompt,
		CreatedAt:            r.CreatedAt,
		EndUserID:            r.EndUserID,
		IsDefault:            r.IsDefault,
		ProfileSpendingLimit: r.ProfileSpendingLimit,
		Pricing:              pricingOrNil(r.Pricing),
		ProfilePricing:       pricingOrNil(r.ProfilePricing),
	}
}

func pricingOrNil(pricing quota.Pricing) *quota.Pricing {
	if pricing.IsZero() {
		return nil
	}
	out := pricing.Clone()
	return &out
}

func APIKeyRowFromConfig(entry config.APIKeyEntry) APIKeyRow {
	return APIKeyRow{
		ID:                   entry.ID,
		Key:                  entry.Key,
		Name:                 entry.Name,
		Disabled:             entry.Disabled,
		PermissionProfileID:  entry.PermissionProfileID,
		DailyLimit:           entry.DailyLimit,
		TotalQuota:           entry.TotalQuota,
		SpendingLimit:        entry.SpendingLimit,
		DailySpendingLimit:   entry.DailySpendingLimit,
		PeriodSpendingLimits: entry.PeriodSpendingLimits,
		ConcurrencyLimit:     entry.ConcurrencyLimit,
		RPMLimit:             entry.RPMLimit,
		TPMLimit:             entry.TPMLimit,
		AllowedModels:        entry.AllowedModels,
		AllowedChannels:      entry.AllowedChannels,
		AllowedChannelGroups: entry.AllowedChannelGroups,
		SystemPrompt:         entry.SystemPrompt,
		CreatedAt:            entry.CreatedAt,
		EndUserID:            entry.EndUserID,
		IsDefault:            entry.IsDefault,
	}
}

func DefaultAPIKeyName(index int) string {
	if index < 0 {
		index = 0
	}
	return fmt.Sprintf("api-key-%d", index+1)
}

func normalizeRow(row APIKeyRow) APIKeyRow {
	row.ID = strings.TrimSpace(row.ID)
	row.Key = strings.TrimSpace(row.Key)
	row.Name = strings.TrimSpace(row.Name)
	row.EndUserID = strings.TrimSpace(row.EndUserID)
	row.PermissionProfileID = strings.TrimSpace(row.PermissionProfileID)
	row.SpendingLimit = normalizeWholeUSD(row.SpendingLimit)
	limits, err := quota.NormalizeLimits(row.PeriodSpendingLimits)
	if err != nil {
		limits = quota.PeriodSpendingLimits{}
	}
	day, err := quota.NormalizeWholeUSD(row.DailySpendingLimit)
	if err != nil {
		day = 0
	}
	if limits.Day > 0 && day == 0 {
		day = limits.Day
	}
	limits.Day = day
	row.DailySpendingLimit = day
	row.PeriodSpendingLimits = limits
	return row
}

func mustJSONStringList(values []string) string {
	if values == nil {
		return "[]"
	}
	data, err := json.Marshal(values)
	if err != nil {
		return "[]"
	}
	return string(data)
}

func scanAPIKeyRows(rows *sql.Rows) []APIKeyRow {
	result := make([]APIKeyRow, 0)
	for rows.Next() {
		entry, ok := scanAPIKeyRow(rows)
		if ok {
			result = append(result, *entry)
		}
	}
	if err := rows.Err(); err != nil {
		log.Warnf("sqlite/apikey: scan api_keys rows: %v", err)
	}
	return result
}

func scanAPIKeyRowWithTenant(row scanner) (*APIKeyRow, bool) {
	return scanAPIKeyRowColumns(row, true)
}

func scanAPIKeyRow(row scanner) (*APIKeyRow, bool) {
	return scanAPIKeyRowColumns(row, false)
}

// apiKeyRowColumns and apiKeyRowColumnsWithTenant define the canonical column
// order scanned by scanAPIKeyRowColumns so SELECT queries and scan targets
// remain locked together in one place.
const (
	apiKeyRowColumns = `key, name, disabled, id, daily_limit, total_quota,
		permission_profile_id, spending_limit, daily_spending_limit, five_hour_spending_limit, weekly_spending_limit, monthly_spending_limit, concurrency_limit, rpm_limit, tpm_limit,
		allowed_models, allowed_channels, allowed_channel_groups, system_prompt, created_at, updated_at,
		end_user_id, is_default, access_policy, COALESCE(pricing, '{}'),
		COALESCE(bonus_requests, 0), COALESCE(bonus_tokens, 0)`
	apiKeyRowColumnsWithTenant = `tenant_id, ` + apiKeyRowColumns
)

// scanAPIKeyRowColumns 扫描各 SELECT 共用的列序；withTenant 时第一列是 tenant_id。
func scanAPIKeyRowColumns(row scanner, withTenant bool) (*APIKeyRow, bool) {
	var entry APIKeyRow
	var disabledInt int
	var endUserID sql.NullString
	var isDefault any
	var modelsJSON, channelsJSON, channelGroupsJSON, policyJSON, pricingJSON string
	dest := make([]any, 0, 29)
	if withTenant {
		dest = append(dest, &entry.TenantID)
	}
	dest = append(dest,
		&entry.Key, &entry.Name, &disabledInt,
		&entry.ID,
		&entry.DailyLimit, &entry.TotalQuota, &entry.PermissionProfileID, &entry.SpendingLimit,
		&entry.DailySpendingLimit, &entry.PeriodSpendingLimits.FiveHour, &entry.PeriodSpendingLimits.Week, &entry.PeriodSpendingLimits.Month, &entry.ConcurrencyLimit, &entry.RPMLimit, &entry.TPMLimit,
		&modelsJSON, &channelsJSON, &channelGroupsJSON, &entry.SystemPrompt,
		&entry.CreatedAt, &entry.UpdatedAt, &endUserID, &isDefault, &policyJSON, &pricingJSON,
		&entry.Bonus.Requests, &entry.Bonus.Tokens,
	)
	if err := row.Scan(dest...); err != nil {
		if err != sql.ErrNoRows {
			log.Warnf("sqlite/apikey: scan api_keys row: %v", err)
		}
		return nil, false
	}
	if endUserID.Valid {
		entry.EndUserID = endUserID.String
	}
	entry.IsDefault = boolish(isDefault)
	entry.PeriodSpendingLimits.Day = entry.DailySpendingLimit
	decodeAPIKeyRow(&entry, disabledInt, modelsJSON, channelsJSON, channelGroupsJSON)
	policy, err := quota.DecodeAccessPolicy(policyJSON)
	if err != nil {
		// 写入路径一律先校验再序列化，读到坏数据只可能是手工改库。按空策略处理会
		// 静默放开额度，所以记一条错误日志；准入层对这类 Key 仍按固定列额度执行。
		log.WithError(err).Errorf("sqlite/apikey: api key %s has an unreadable access_policy", entry.ID)
	}
	entry.AccessPolicy = policy
	entry.Pricing = decodePricingColumn("api key", entry.ID, pricingJSON)
	return &entry, true
}

// decodePricingColumn 解析 pricing 列。坏数据只可能来自手工改库，按「没有设」处理并
// 记一条错误日志，请求照原价计费。
func decodePricingColumn(kind, id, raw string) quota.Pricing {
	pricing, err := quota.DecodePricing(raw)
	if err != nil {
		log.WithError(err).Errorf("sqlite/apikey: %s %s has an unreadable pricing column", kind, id)
	}
	return pricing
}

// boolish accepts Postgres bool and SQLite integer 0/1 for is_default.
func boolish(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case int64:
		return t != 0
	case int32:
		return t != 0
	case int:
		return t != 0
	case []byte:
		if len(t) == 1 {
			return t[0] != 0 && t[0] != '0'
		}
		return string(t) == "true" || string(t) == "t" || string(t) == "1"
	case string:
		return t == "true" || t == "t" || t == "1"
	default:
		return false
	}
}

func decodeAPIKeyRow(entry *APIKeyRow, disabledInt int, modelsJSON, channelsJSON, channelGroupsJSON string) {
	entry.Disabled = disabledInt != 0
	entry.TenantID = strings.TrimSpace(entry.TenantID)
	entry.EndUserID = strings.TrimSpace(entry.EndUserID)
	entry.PermissionProfileID = strings.TrimSpace(entry.PermissionProfileID)
	if modelsJSON != "" && modelsJSON != "[]" {
		_ = json.Unmarshal([]byte(modelsJSON), &entry.AllowedModels)
	}
	if channelsJSON != "" && channelsJSON != "[]" {
		_ = json.Unmarshal([]byte(channelsJSON), &entry.AllowedChannels)
	}
	if channelGroupsJSON != "" && channelGroupsJSON != "[]" {
		_ = json.Unmarshal([]byte(channelGroupsJSON), &entry.AllowedChannelGroups)
	}
}
