package usage

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	sqlapikey "github.com/router-for-me/CLIProxyAPI/v6/internal/storage/sqlstore/apikey"
	log "github.com/sirupsen/logrus"
)

// Compatibility bridge contract:
// - Owner: API key settings / config-access boundary.
// - Real implementation: internal/storage/sqlstore/apikey and internal/management/settings/apikey.
// - Allowed callers: legacy adapters still being migrated; new management/config-access code should use apikey service first.
// - Exit condition: remaining callers move to apikey service or sqlstore bridge; do not add new imports here.
type APIKeyRow = sqlapikey.APIKeyRow

func APIKeyRowFromConfig(entry config.APIKeyEntry) APIKeyRow {
	return sqlapikey.APIKeyRowFromConfig(entry)
}

func initAPIKeysTable(db *sql.DB) {
	sqlapikey.InitTable(db)
}

func apiKeyStore() sqlapikey.Store {
	return sqlapikey.NewStore(getDB())
}

func apiKeyStoreForTenant(tenantID string) sqlapikey.Store {
	return sqlapikey.NewTenantStore(getDB(), tenantID)
}

func defaultAPIKeyName(index int) string {
	return sqlapikey.DefaultAPIKeyName(index)
}

func backfillAPIKeyNames(db *sql.DB) {
	sqlapikey.BackfillNames(db)
}

// MigrateAPIKeysFromConfig moves API key entries from YAML config into the database.
// It only migrates if the api_keys table is empty AND the config has entries.
// The example keys published in config.example.yaml are never imported.
// After migration, it backs up config.yaml and re-saves it without the API key
// fields so the YAML file stays clean.
// Fail-closed: DB query/write errors return err so callers do not mark one-shot
// end-user backfill complete against an incomplete key set.
func MigrateAPIKeysFromConfig(cfg *config.Config, configFilePath string) (int, error) {
	db := getDB()
	if db == nil || cfg == nil {
		return 0, nil
	}

	stored, err := APIKeysStored(context.Background())
	if err != nil {
		return 0, err
	}
	if stored {
		dropYAMLAPIKeys(cfg, configFilePath)
		return 0, nil
	}

	seen := make(map[string]struct{})
	rows := make([]APIKeyRow, 0)
	skipped := make([]string, 0)
	now := time.Now().UTC().Format(time.RFC3339)

	for _, entry := range cfg.APIKeyEntries {
		trimmed := strings.TrimSpace(entry.Key)
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		if config.IsPlaceholderAPIKey(trimmed) {
			skipped = append(skipped, trimmed)
			continue
		}
		row := APIKeyRowFromConfig(entry)
		row.Key = trimmed
		row.Name = strings.TrimSpace(row.Name)
		if row.Name == "" {
			row.Name = sqlapikey.DefaultAPIKeyName(len(rows))
		}
		if row.CreatedAt == "" {
			row.CreatedAt = now
		}
		row.UpdatedAt = now
		rows = append(rows, row)
	}

	for _, key := range cfg.APIKeys {
		trimmed := strings.TrimSpace(key)
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		if config.IsPlaceholderAPIKey(trimmed) {
			skipped = append(skipped, trimmed)
			continue
		}
		rows = append(rows, APIKeyRow{
			Key:       trimmed,
			Name:      sqlapikey.DefaultAPIKeyName(len(rows)),
			CreatedAt: now,
			UpdatedAt: now,
		})
	}

	if len(skipped) > 0 {
		log.Warnf("usage: not importing %d API key(s) from config (%s): they are the example keys published in config.example.yaml and are rejected for client requests; create real keys on the API Keys page of the management panel", len(skipped), strings.Join(skipped, ", "))
	}

	if len(rows) == 0 {
		// Example keys alone stay in cfg and in the YAML. The access provider still
		// counts them as configured (and rejects them), so an instance that had only
		// those keeps demanding a key instead of falling through to
		// allow-unauthenticated.
		return 0, nil
	}

	if err := apiKeyStore().ReplaceAll(rows); err != nil {
		return 0, err
	}

	log.Infof("usage: migrated %d API keys from config to the database", len(rows))

	cfg.APIKeys = nil
	cfg.APIKeyEntries = nil

	if configFilePath != "" {
		if backupConfigForMigration(configFilePath, apiKeysMigrationBackupSuffix) {
			cleanAPIKeysFromYAML(configFilePath)
		}
	}

	return len(rows), nil
}

// APIKeysStored reports whether the database holds an API key of any tenant.
// From then on the database owns API keys and config.yaml's api-keys and
// api-key-entries are not read: startup drops them (MigrateAPIKeysFromConfig)
// and so does every reload (DropYAMLAPIKeysWhenStored), while a management
// config.yaml save that spells out keys is rejected.
func APIKeysStored(ctx context.Context) (bool, error) {
	return sqlapikey.AnyStored(ctx, getDB())
}

// WarnEnabledPlaceholderAPIKeys reports enabled database keys whose value is one of
// the example keys published in config.example.yaml, and returns how many there are.
// Instances set up from the old example imported them as ordinary keys, and they
// stopped authenticating once the example keys were rejected; this is the operator's
// notice. The rows are only reported, never deleted or disabled here: the operator
// decides when the clients still sending them have been moved to a real key.
func WarnEnabledPlaceholderAPIKeys() int {
	labels := make([]string, 0)
	for _, row := range ListAllAPIKeys() {
		key := strings.TrimSpace(row.Key)
		if row.Disabled || !config.IsPlaceholderAPIKey(key) {
			continue
		}
		label := key
		if name := strings.TrimSpace(row.Name); name != "" {
			label = fmt.Sprintf("%s (%s)", name, key)
		}
		if tenantID := normalizeTenantID(row.TenantID); tenantID != systemTenantID {
			label += " in tenant " + tenantID
		}
		labels = append(labels, label)
	}
	if len(labels) == 0 {
		return 0
	}
	log.Warnf("security warning: %d enabled API key(s) in the database use the example values published in config.example.yaml: %s. Every client request with them is rejected. Create replacement keys on the API Keys page of the management panel, switch clients to them, then delete these keys there.", len(labels), strings.Join(labels, ", "))
	return len(labels)
}

// EffectiveAPIKeyRow applies the currently linked permission profile to an API key row.
// If the profile is missing, the row's copied/custom settings remain the fallback.
func EffectiveAPIKeyRow(row APIKeyRow) APIKeyRow {
	return EffectiveAPIKeyRowForTenant(row.TenantID, row)
}

func EffectiveAPIKeyRowForTenant(tenantID string, row APIKeyRow) APIKeyRow {
	return EffectiveAPIKeyRowWithProfiles(row, ListAPIKeyPermissionProfilesForTenant(tenantID))
}

// EffectiveAPIKeyRowWithProfiles applies a preloaded permission profile snapshot.
func EffectiveAPIKeyRowWithProfiles(row APIKeyRow, profiles []APIKeyPermissionProfileRow) APIKeyRow {
	return sqlapikey.EffectiveAPIKeyRowWithProfiles(row, toPermissionProfileSnapshots(profiles))
}

// EffectiveAPIKeyRows applies the current permission profile snapshot to each row.
func EffectiveAPIKeyRows(rows []APIKeyRow) []APIKeyRow {
	return EffectiveAPIKeyRowsForTenant("", rows)
}

func EffectiveAPIKeyRowsForTenant(tenantID string, rows []APIKeyRow) []APIKeyRow {
	if len(rows) == 0 {
		return rows
	}
	return sqlapikey.EffectiveAPIKeyRowsWithProfiles(rows, toPermissionProfileSnapshots(ListAPIKeyPermissionProfilesForTenant(tenantID)))
}

// ListAPIKeys retrieves system-tenant API key entries for legacy callers.
func ListAPIKeys() []APIKeyRow {
	return apiKeyStore().List()
}

func ListAPIKeysForTenant(tenantID string) []APIKeyRow {
	return apiKeyStoreForTenant(tenantID).List()
}

func ListAllAPIKeys() []APIKeyRow {
	return apiKeyStore().ListAll()
}

// GetAPIKey retrieves a single API key entry by globally unique key string.
// The secret is the input used to discover tenant scope, so this lookup must
// not be pinned to the system tenant.
func GetAPIKey(key string) *APIKeyRow {
	return apiKeyStore().GetAnyTenant(key)
}

// GetAPIKeyByID retrieves a single API key entry by globally unique stable id.
func GetAPIKeyByID(id string) *APIKeyRow {
	return apiKeyStore().GetByIDAnyTenant(id)
}

// UpsertAPIKey inserts or updates an API key entry.
func UpsertAPIKey(entry APIKeyRow) error {
	return apiKeyStore().Upsert(entry)
}

// UpdateAPIKeyByID updates an API key entry by stable id.
func UpdateAPIKeyByID(entry APIKeyRow) error {
	return apiKeyStore().UpdateByID(entry)
}

// DeleteAPIKey removes an API key entry by key string.
func DeleteAPIKey(key string) error {
	return apiKeyStore().Delete(key)
}

// DeleteAPIKeyByID removes an API key entry by stable id.
func DeleteAPIKeyByID(id string) error {
	return apiKeyStore().DeleteByID(id)
}

// ReplaceAllAPIKeys atomically replaces all API keys with the given list.
func ReplaceAllAPIKeys(entries []APIKeyRow) error {
	return apiKeyStore().ReplaceAll(entries)
}

func GetAPIKeyForTenant(tenantID, key string) *APIKeyRow {
	return apiKeyStoreForTenant(tenantID).Get(key)
}

func GetAPIKeyByIDForTenant(tenantID, id string) *APIKeyRow {
	return apiKeyStoreForTenant(tenantID).GetByID(id)
}

func UpsertAPIKeyForTenant(tenantID string, entry APIKeyRow) error {
	entry.TenantID = tenantID
	return apiKeyStoreForTenant(tenantID).Upsert(entry)
}

func UpdateAPIKeyByIDForTenant(tenantID string, entry APIKeyRow) error {
	entry.TenantID = tenantID
	return apiKeyStoreForTenant(tenantID).UpdateByID(entry)
}

// SetAPIKeyPricingForTenant replaces one key's own billing rate and reports
// whether the key exists.
func SetAPIKeyPricingForTenant(ctx context.Context, tenantID, id string, pricing quota.Pricing) (bool, error) {
	return apiKeyStoreForTenant(tenantID).SetPricing(ctx, id, pricing)
}

func DeleteAPIKeyForTenant(tenantID, key string) error {
	return apiKeyStoreForTenant(tenantID).Delete(key)
}

func DeleteAPIKeyByIDForTenant(tenantID, id string) error {
	return apiKeyStoreForTenant(tenantID).DeleteByID(id)
}

func ReplaceAllAPIKeysForTenant(tenantID string, entries []APIKeyRow) error {
	return apiKeyStoreForTenant(tenantID).ReplaceAll(entries)
}

func toPermissionProfileSnapshots(profiles []APIKeyPermissionProfileRow) []sqlapikey.PermissionProfileSnapshot {
	if len(profiles) == 0 {
		return nil
	}

	snapshots := make([]sqlapikey.PermissionProfileSnapshot, 0, len(profiles))
	for _, profile := range profiles {
		snapshots = append(snapshots, sqlapikey.PermissionProfileSnapshot{
			ID:                   profile.ID,
			DailyLimit:           profile.DailyLimit,
			TotalQuota:           profile.TotalQuota,
			DailySpendingLimit:   profile.DailySpendingLimit,
			PeriodSpendingLimits: profile.PeriodSpendingLimits,
			ConcurrencyLimit:     profile.ConcurrencyLimit,
			RPMLimit:             profile.RPMLimit,
			TPMLimit:             profile.TPMLimit,
			AllowedModels:        append([]string(nil), profile.AllowedModels...),
			AllowedChannels:      append([]string(nil), profile.AllowedChannels...),
			AllowedChannelGroups: append([]string(nil), profile.AllowedChannelGroups...),
			SystemPrompt:         profile.SystemPrompt,
			AccessPolicy:         profile.AccessPolicy.Clone(),
			Pricing:              profile.Pricing.Clone(),
		})
	}
	return snapshots
}

// ResolveAPIKeyTenant returns the trusted tenant scope attached to an API key.
// Legacy rows are assigned to the built-in system tenant by the PostgreSQL migration.
func ResolveAPIKeyTenant(key string) string {
	db := getReadDB()
	if db == nil {
		return ""
	}
	var tenantID string
	if err := db.QueryRow(`SELECT tenant_id FROM api_keys WHERE key = ?`, strings.TrimSpace(key)).Scan(&tenantID); err != nil {
		return ""
	}
	return strings.TrimSpace(tenantID)
}
