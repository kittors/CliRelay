package usage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/cluster"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/configsync"
	log "github.com/sirupsen/logrus"
)

// modelPriceWriteBatch bounds one transaction, so an operator saving a model
// meanwhile does not wait for a whole catalog.
const modelPriceWriteBatch = 100

type modelPriceUpdate struct {
	before, after ModelConfigRow
}

// writeModelPrices replaces only the price columns, and only while the row still
// has the price that was read and no operator has set one since: an edit saved
// during the run wins. It returns the updates that were written.
func writeModelPrices(ctx context.Context, tenantID string, updates []modelPriceUpdate, now time.Time) ([]modelPriceUpdate, error) {
	db := getDB()
	if db == nil {
		return nil, fmt.Errorf("usage: database not initialised")
	}
	applied := make([]modelPriceUpdate, 0, len(updates))
	for start := 0; start < len(updates); start += modelPriceWriteBatch {
		batch := updates[start:min(start+modelPriceWriteBatch, len(updates))]
		written := make([]modelPriceUpdate, 0, len(batch))
		err := configsync.WithTx(ctx, db, func(tx *sql.Tx) error {
			for _, update := range batch {
				ok, err := writeModelPrice(ctx, tx, tenantID, update, now.UTC().Format(time.RFC3339))
				if err != nil {
					return fmt.Errorf("usage: refresh price of %s: %w", update.after.ModelID, err)
				}
				if ok {
					written = append(written, update)
				}
			}
			return nil
		}, []cluster.ConfigEvent{
			configsync.Event(configsync.DomainModelConfigs, tenantID),
			configsync.Event(configsync.DomainPricing, tenantID),
		}...)
		if err != nil {
			return applied, err
		}
		applied = append(applied, written...)
	}
	return applied, nil
}

func writeModelPrice(ctx context.Context, tx *sql.Tx, tenantID string, update modelPriceUpdate, now string) (bool, error) {
	before, after := update.before, update.after
	result, err := tx.ExecContext(ctx, `UPDATE model_configs
		 SET input_price_per_million = ?, output_price_per_million = ?, cached_price_per_million = ?,
		     cache_read_price_per_million = ?, cache_write_price_per_million = ?, updated_at = ?
		 WHERE tenant_id = ? AND model_id = ? AND price_locked = 0 AND pricing_mode = 'token'
		   AND input_price_per_million = ? AND output_price_per_million = ?`,
		after.InputPricePerMillion, after.OutputPricePerMillion, after.CachedPricePerMillion,
		after.CacheReadPricePerMillion, after.CacheWritePricePerMillion, now,
		tenantID, after.ModelID, before.InputPricePerMillion, before.OutputPricePerMillion)
	if err != nil {
		return false, err
	}
	if changed, err := result.RowsAffected(); err != nil || changed == 0 {
		return false, err
	}
	// The legacy price table mirrors token prices and is merged back into the
	// catalog at startup, so it has to move along.
	_, err = tx.ExecContext(ctx, `INSERT INTO model_pricing
		 (tenant_id, model_id, input_price_per_million, output_price_per_million, cached_price_per_million, cache_read_price_per_million, cache_write_price_per_million, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(tenant_id, model_id) DO UPDATE SET
		   input_price_per_million = excluded.input_price_per_million,
		   output_price_per_million = excluded.output_price_per_million,
		   cached_price_per_million = excluded.cached_price_per_million,
		   cache_read_price_per_million = excluded.cache_read_price_per_million,
		   cache_write_price_per_million = excluded.cache_write_price_per_million,
		   updated_at = excluded.updated_at`,
		tenantID, after.ModelID, after.InputPricePerMillion, after.OutputPricePerMillion, after.CachedPricePerMillion,
		after.CacheReadPricePerMillion, after.CacheWritePricePerMillion, now)
	return err == nil, err
}

// LockModelPricesForTenant marks prices as set by an operator.
func LockModelPricesForTenant(tenantID string, modelIDs []string) error {
	db := getDB()
	if db == nil || len(modelIDs) == 0 {
		return nil
	}
	tenantID = normalizeTenantID(tenantID)
	args := []any{tenantID}
	for _, id := range modelIDs {
		args = append(args, strings.TrimSpace(id))
	}
	_, err := configsync.Exec(context.Background(), db, []cluster.ConfigEvent{configsync.Event(configsync.DomainModelConfigs, tenantID)},
		`UPDATE model_configs SET price_locked = 1 WHERE tenant_id = ? AND model_id IN (`+
			strings.TrimSuffix(strings.Repeat("?, ", len(modelIDs)), ", ")+`)`, args...)
	if err != nil {
		return fmt.Errorf("usage: lock model prices: %w", err)
	}
	return nil
}

// ModelPriceRefreshState is what the panel shows of the refresh.
type ModelPriceRefreshState struct {
	Enabled         bool               `json:"enabled"`
	IntervalMinutes int                `json:"interval_minutes"`
	CheckedAt       string             `json:"checked_at"`
	Error           string             `json:"error"`
	Changes         []ModelPriceChange `json:"changes"`
}

func storedModelPriceRefresh(tenantID string) (enabled bool, checkedAt, lastError string, changes []ModelPriceChange) {
	db := getDB()
	if db == nil {
		return true, "", "", nil
	}
	var on int
	var encoded string
	err := db.QueryRow(`SELECT price_refresh_enabled, price_checked_at, price_error, price_changes
		 FROM model_openrouter_sync_state WHERE tenant_id = ? AND id = 1`, normalizeTenantID(tenantID)).
		Scan(&on, &checkedAt, &lastError, &encoded)
	if err != nil {
		return true, "", "", nil
	}
	if encoded != "" {
		if err := json.Unmarshal([]byte(encoded), &changes); err != nil {
			log.Warnf("usage: read model price changes: %v", err)
		}
	}
	return intToBool(on), checkedAt, lastError, changes
}

// GetModelPriceRefreshStateForTenant returns the tenant's refresh state. A
// tenant bills models it has no row for at the system catalog's price, so the
// system catalog's changes of those models are its changes too.
func GetModelPriceRefreshStateForTenant(tenantID string) ModelPriceRefreshState {
	tenantID = normalizeTenantID(tenantID)
	enabled, checkedAt, lastError, changes := storedModelPriceRefresh(tenantID)
	if !isSystemTenant(tenantID) {
		_, systemCheckedAt, _, inherited := storedModelPriceRefresh(systemTenantID)
		if checkedAt == "" {
			checkedAt = systemCheckedAt
		}
		if len(inherited) > 0 {
			own := map[string]struct{}{}
			for _, row := range modelConfigStoreForTenant(tenantID).ListModelConfigs() {
				own[row.ModelID] = struct{}{}
			}
			for _, change := range inherited {
				if _, ok := own[change.ModelID]; !ok {
					changes = append(changes, change)
				}
			}
			sortModelPriceChanges(changes)
		}
	}
	if changes == nil {
		changes = []ModelPriceChange{}
	}
	return ModelPriceRefreshState{
		Enabled:         enabled,
		IntervalMinutes: int(modelPriceRefreshInterval / time.Minute),
		CheckedAt:       checkedAt,
		Error:           lastError,
		Changes:         changes,
	}
}

// SetModelPriceRefreshEnabledForTenant turns the tenant's refresh on or off.
func SetModelPriceRefreshEnabledForTenant(tenantID string, enabled bool) error {
	tenantID = normalizeTenantID(tenantID)
	db := getDB()
	if db == nil {
		return fmt.Errorf("usage: database not initialised")
	}
	ensureOpenRouterModelSyncStateRowForTenant(tenantID)
	if _, err := db.Exec(`UPDATE model_openrouter_sync_state SET price_refresh_enabled = ?, updated_at = ?
		 WHERE tenant_id = ? AND id = 1`, boolToInt(enabled), nowRFC3339(), tenantID); err != nil {
		return fmt.Errorf("usage: update model price refresh setting: %w", err)
	}
	return nil
}

// modelPriceRefreshTenants lists the tenants to refresh: the system catalog and
// every tenant with rows of its own, minus those that turned it off.
func modelPriceRefreshTenants() ([]string, error) {
	db := getDB()
	if db == nil {
		return nil, nil
	}
	catalogs, err := catalogTenantIDs()
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT tenant_id FROM model_openrouter_sync_state WHERE price_refresh_enabled = 0`)
	if err != nil {
		return nil, fmt.Errorf("usage: list tenants without price refresh: %w", err)
	}
	skip := map[string]struct{}{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		skip[normalizeTenantID(id)] = struct{}{}
	}
	if err := closeRows(rows); err != nil {
		return nil, err
	}
	tenants := make([]string, 0, len(catalogs)+1)
	for _, id := range append([]string{systemTenantID}, catalogs...) {
		if _, ok := skip[id]; ok {
			continue
		}
		skip[id] = struct{}{}
		tenants = append(tenants, id)
	}
	return tenants, nil
}

// recordModelPriceRefresh stores the outcome of one check. A failed check keeps
// the time of the last good one.
func recordModelPriceRefresh(tenantID string, changes []ModelPriceChange, refreshErr error, now time.Time) {
	tenantID = normalizeTenantID(tenantID)
	db := getDB()
	if db == nil {
		return
	}
	ensureOpenRouterModelSyncStateRowForTenant(tenantID)
	_, checkedAt, _, kept := storedModelPriceRefresh(tenantID)
	message := ""
	if refreshErr != nil {
		message = refreshErr.Error()
	} else {
		checkedAt = now.UTC().Format(time.RFC3339)
	}
	kept = append(append([]ModelPriceChange{}, changes...), kept...)
	if len(kept) > modelPriceChangesKept {
		kept = kept[:modelPriceChangesKept]
	}
	encoded, err := json.Marshal(kept)
	if err != nil {
		log.Warnf("usage: store model price changes: %v", err)
		return
	}
	if _, err := db.Exec(`UPDATE model_openrouter_sync_state SET price_checked_at = ?, price_error = ?, price_changes = ?
		 WHERE tenant_id = ? AND id = 1`, checkedAt, message, string(encoded), tenantID); err != nil {
		log.Warnf("usage: store model price refresh state: %v", err)
	}
}
