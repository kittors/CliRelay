package usage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	log "github.com/sirupsen/logrus"
)

const openRouterModelSource = "openrouter"
const defaultOpenRouterModelSyncIntervalMinutes = 24 * 60
const minOpenRouterModelSyncIntervalMinutes = 60
const openRouterModelSyncRetry = 15 * time.Minute
const openRouterFetchTimeout = 30 * time.Second

var openRouterModelsURL = "https://openrouter.ai/api/v1/models?output_modalities=all"

var openRouterProxy atomic.Value // string

// SetOpenRouterProxyURL sets the global proxy the model list is fetched through.
func SetOpenRouterProxyURL(proxyURL string) {
	openRouterProxy.Store(strings.TrimSpace(proxyURL))
}

func openRouterProxyURL() string {
	proxyURL, _ := openRouterProxy.Load().(string)
	return proxyURL
}

type OpenRouterRemotePricing struct {
	Prompt          string `json:"prompt"`
	Completion      string `json:"completion"`
	InputCacheRead  string `json:"input_cache_read"`
	InputCacheWrite string `json:"input_cache_write"`
}

type OpenRouterRemoteArchitecture struct {
	Modality         string   `json:"modality"`
	InputModalities  []string `json:"input_modalities"`
	OutputModalities []string `json:"output_modalities"`
}

type OpenRouterRemoteTopProvider struct {
	ContextLength       int  `json:"context_length"`
	MaxCompletionTokens int  `json:"max_completion_tokens"`
	IsModerated         bool `json:"is_moderated"`
}

type OpenRouterRemoteReasoning struct {
	Mandatory        bool     `json:"mandatory"`
	DefaultEnabled   bool     `json:"default_enabled"`
	SupportedEfforts []string `json:"supported_efforts"`
	DefaultEffort    string   `json:"default_effort"`
	Exclude          bool     `json:"exclude"`
}

type OpenRouterRemoteModel struct {
	ID                  string                       `json:"id"`
	Name                string                       `json:"name"`
	Description         string                       `json:"description"`
	ContextLength       int                          `json:"context_length"`
	KnowledgeCutoff     string                       `json:"knowledge_cutoff"`
	SupportedParameters []string                     `json:"supported_parameters"`
	Architecture        OpenRouterRemoteArchitecture `json:"architecture"`
	Pricing             OpenRouterRemotePricing      `json:"pricing"`
	TopProvider         OpenRouterRemoteTopProvider  `json:"top_provider"`
	Reasoning           *OpenRouterRemoteReasoning   `json:"reasoning"`
}

type OpenRouterModelSyncResult struct {
	Seen    int `json:"seen"`
	Added   int `json:"added"`
	Updated int `json:"updated"`
	Skipped int `json:"skipped"`
}

type OpenRouterModelSyncState struct {
	Enabled         bool   `json:"enabled"`
	IntervalMinutes int    `json:"interval_minutes"`
	LastSyncAt      string `json:"last_sync_at"`
	LastSuccessAt   string `json:"last_success_at"`
	LastError       string `json:"last_error"`
	LastSeen        int    `json:"last_seen"`
	LastAdded       int    `json:"last_added"`
	LastUpdated     int    `json:"last_updated"`
	LastSkipped     int    `json:"last_skipped"`
	UpdatedAt       string `json:"updated_at"`
	Running         bool   `json:"running"`
	// PriceRefresh is filled in for the panel only.
	PriceRefresh *ModelPriceRefreshState `json:"price_refresh,omitempty"`
}

type openRouterModelsResponse struct {
	Data []OpenRouterRemoteModel `json:"data"`
}

type OpenRouterModelFetcher func(ctx context.Context) ([]OpenRouterRemoteModel, error)

var (
	openRouterModelFetcherMu sync.RWMutex
	openRouterModelFetcher   OpenRouterModelFetcher = fetchOpenRouterModels

	openRouterSyncRunning       sync.Map
	openRouterSyncSchedulerOnce sync.Once
)

func SetOpenRouterModelFetcherForTest(fetcher OpenRouterModelFetcher) func() {
	openRouterModelFetcherMu.Lock()
	previous := openRouterModelFetcher
	openRouterModelFetcher = fetcher
	openRouterModelFetcherMu.Unlock()
	return func() {
		openRouterModelFetcherMu.Lock()
		openRouterModelFetcher = previous
		openRouterModelFetcherMu.Unlock()
	}
}

func SyncOpenRouterModelList(ctx context.Context, models []OpenRouterRemoteModel) (OpenRouterModelSyncResult, error) {
	return SyncOpenRouterModelListForTenant(ctx, systemTenantID, models)
}

func SyncOpenRouterModelListForTenant(ctx context.Context, tenantID string, models []OpenRouterRemoteModel) (OpenRouterModelSyncResult, error) {
	tenantID = normalizeTenantID(tenantID)
	result := OpenRouterModelSyncResult{Seen: len(models)}
	for _, model := range models {
		if err := ctx.Err(); err != nil {
			return result, err
		}

		remoteModelID := strings.TrimSpace(model.ID)
		if remoteModelID == "" {
			result.Skipped++
			continue
		}
		owner := openRouterOwnerFromModelID(remoteModelID)
		modelID := openRouterLocalModelID(remoteModelID, owner)
		if modelID == "" {
			result.Skipped++
			continue
		}
		legacyModelIDs := openRouterLegacyLocalModelIDs(tenantID, remoteModelID, owner, modelID)
		if existing, exists, inherited := openRouterRowForTenant(tenantID, modelID); exists {
			before := existing
			openRouterApplyModelSync(&existing, model, owner)
			if err := openRouterUpsertIfChanged(tenantID, before, existing, inherited); err != nil {
				return result, fmt.Errorf("sync openrouter model pricing %s: %w", modelID, err)
			}
			if err := openRouterDeleteLegacyOpenRouterRows(tenantID, modelID, legacyModelIDs); err != nil {
				return result, err
			}
			if err := openRouterSyncExistingAliasRows(tenantID, modelID, model, owner, legacyModelIDs); err != nil {
				return result, err
			}
			if err := openRouterSyncExistingWrapperRows(tenantID, modelID, model); err != nil {
				return result, err
			}
			result.Updated++
			continue
		}
		migrated, err := openRouterMigrateLegacyOpenRouterRow(tenantID, modelID, owner, model, legacyModelIDs)
		if err != nil {
			return result, err
		}
		if migrated {
			if err := openRouterSyncExistingAliasRows(tenantID, modelID, model, owner, legacyModelIDs); err != nil {
				return result, err
			}
			if err := openRouterSyncExistingWrapperRows(tenantID, modelID, model); err != nil {
				return result, err
			}
			result.Updated++
			continue
		}

		row := ModelConfigRow{
			ModelID:     modelID,
			OwnedBy:     owner,
			Description: openRouterModelDescription(model),
			Enabled:     true,
			Source:      openRouterModelSource,
		}
		// Populate pricing, modalities, and OpenRouter metadata through the shared update path.
		openRouterApplyModelSyncValues(&row, model)
		if err := UpsertModelConfigForTenant(tenantID, row); err != nil {
			return result, fmt.Errorf("sync openrouter model %s: %w", modelID, err)
		}
		if err := openRouterSyncExistingAliasRows(tenantID, modelID, model, owner, legacyModelIDs); err != nil {
			return result, err
		}
		if err := openRouterSyncExistingWrapperRows(tenantID, modelID, model); err != nil {
			return result, err
		}
		result.Added++
	}
	if err := openRouterMergeVariantGroups(tenantID, models); err != nil {
		return result, err
	}
	return result, nil
}

func GetOpenRouterModelSyncState() OpenRouterModelSyncState {
	return GetOpenRouterModelSyncStateForTenant(systemTenantID)
}

func GetOpenRouterModelSyncStateForTenant(tenantID string) OpenRouterModelSyncState {
	tenantID = normalizeTenantID(tenantID)
	db := getDB()
	state := OpenRouterModelSyncState{
		IntervalMinutes: defaultOpenRouterModelSyncIntervalMinutes,
		Running:         openRouterModelSyncRunning(tenantID),
	}
	if db == nil {
		return state
	}
	ensureOpenRouterModelSyncStateRowForTenant(tenantID)
	var enabled int
	if err := db.QueryRow(
		`SELECT enabled, interval_minutes, last_sync_at, last_success_at, last_error, last_seen, last_added, last_updated, last_skipped, updated_at
		 FROM model_openrouter_sync_state WHERE tenant_id = ? AND id = 1`,
		tenantID,
	).Scan(
		&enabled,
		&state.IntervalMinutes,
		&state.LastSyncAt,
		&state.LastSuccessAt,
		&state.LastError,
		&state.LastSeen,
		&state.LastAdded,
		&state.LastUpdated,
		&state.LastSkipped,
		&state.UpdatedAt,
	); err != nil {
		return state
	}
	state.Enabled = intToBool(enabled)
	state.IntervalMinutes = normalizeOpenRouterModelSyncInterval(state.IntervalMinutes)
	state.Running = openRouterModelSyncRunning(tenantID)
	return state
}

func UpdateOpenRouterModelSyncSettings(enabled bool, intervalMinutes int) (OpenRouterModelSyncState, error) {
	return UpdateOpenRouterModelSyncSettingsForTenant(systemTenantID, enabled, intervalMinutes)
}

func UpdateOpenRouterModelSyncSettingsForTenant(tenantID string, enabled bool, intervalMinutes int) (OpenRouterModelSyncState, error) {
	tenantID = normalizeTenantID(tenantID)
	db := getDB()
	if db == nil {
		return OpenRouterModelSyncState{}, fmt.Errorf("usage: database not initialised")
	}
	ensureOpenRouterModelSyncStateRowForTenant(tenantID)
	_, err := db.Exec(
		`UPDATE model_openrouter_sync_state
		 SET enabled = ?, interval_minutes = ?, updated_at = ?
		 WHERE tenant_id = ? AND id = 1`,
		boolToInt(enabled),
		normalizeOpenRouterModelSyncInterval(intervalMinutes),
		nowRFC3339(),
		tenantID,
	)
	if err != nil {
		return OpenRouterModelSyncState{}, fmt.Errorf("usage: update openrouter sync settings: %w", err)
	}
	return GetOpenRouterModelSyncStateForTenant(tenantID), nil
}

func RunOpenRouterModelSync(ctx context.Context) (OpenRouterModelSyncResult, OpenRouterModelSyncState, error) {
	return RunOpenRouterModelSyncForTenant(ctx, systemTenantID)
}

func RunOpenRouterModelSyncForTenant(ctx context.Context, tenantID string) (OpenRouterModelSyncResult, OpenRouterModelSyncState, error) {
	tenantID = normalizeTenantID(tenantID)
	if ctx == nil {
		ctx = context.Background()
	}
	if _, loaded := openRouterSyncRunning.LoadOrStore(tenantID, struct{}{}); loaded {
		state := GetOpenRouterModelSyncStateForTenant(tenantID)
		return OpenRouterModelSyncResult{}, state, fmt.Errorf("usage: openrouter model sync already running")
	}
	defer openRouterSyncRunning.Delete(tenantID)

	openRouterModelFetcherMu.RLock()
	fetcher := openRouterModelFetcher
	openRouterModelFetcherMu.RUnlock()
	if fetcher == nil {
		fetcher = fetchOpenRouterModels
	}

	models, err := fetcher(ctx)
	if err != nil {
		state := recordOpenRouterModelSyncResultForTenant(tenantID, OpenRouterModelSyncResult{}, err)
		return OpenRouterModelSyncResult{}, state, err
	}
	result, err := SyncOpenRouterModelListForTenant(ctx, tenantID, models)
	state := recordOpenRouterModelSyncResultForTenant(tenantID, result, err)
	return result, state, err
}

func StartOpenRouterModelSyncScheduler(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	openRouterSyncSchedulerOnce.Do(func() {
		go runOpenRouterModelSyncScheduler(ctx)
	})
}

func runOpenRouterModelSyncScheduler(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	runIfDue := func() { runDueOpenRouterModelSyncs(ctx) }

	runIfDue()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runIfDue()
		}
	}
}

func openRouterModelSyncRunning(tenantID string) bool {
	_, running := openRouterSyncRunning.Load(normalizeTenantID(tenantID))
	return running
}

func enabledOpenRouterSyncTenantIDs() []string {
	db := getDB()
	if db == nil {
		return nil
	}
	ensureOpenRouterModelSyncStateRowForTenant(systemTenantID)
	rows, err := db.Query(`SELECT tenant_id FROM model_openrouter_sync_state WHERE enabled = 1 ORDER BY tenant_id`)
	if err != nil {
		log.Warnf("usage: list enabled openrouter model sync tenants: %v", err)
		return nil
	}
	defer rows.Close()
	var tenantIDs []string
	for rows.Next() {
		var tenantID string
		if rows.Scan(&tenantID) == nil {
			tenantIDs = append(tenantIDs, normalizeTenantID(tenantID))
		}
	}
	return tenantIDs
}

func fetchOpenRouterModels(ctx context.Context) ([]OpenRouterRemoteModel, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// Upstream traffic uses the global proxy, and where OpenRouter is only
	// reachable that way a direct request never succeeds. A broken proxy must not
	// stop the prices either, so the direct route stays as the second try.
	if proxyURL := openRouterProxyURL(); proxyURL != "" {
		client := util.SetProxy(&config.SDKConfig{ProxyURL: proxyURL}, &http.Client{Timeout: openRouterFetchTimeout})
		models, err := requestOpenRouterModels(ctx, client)
		if err == nil || ctx.Err() != nil {
			return models, err
		}
		log.Warnf("usage: fetch OpenRouter models through the global proxy: %v; trying directly", err)
	}
	return requestOpenRouterModels(ctx, &http.Client{Timeout: openRouterFetchTimeout})
}

func requestOpenRouterModels(ctx context.Context, client *http.Client) ([]OpenRouterRemoteModel, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, openRouterModelsURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "CliRelay OpenRouter model sync")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("openrouter models request failed: %s", resp.Status)
	}

	var payload openRouterModelsResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	return payload.Data, nil
}

func ensureOpenRouterModelSyncStateRowForTenant(tenantID string) {
	db := getDB()
	if db == nil {
		return
	}
	ensureOpenRouterModelSyncStateSchema(db)
	_, _ = db.Exec(
		`INSERT OR IGNORE INTO model_openrouter_sync_state
		 (tenant_id, id, enabled, interval_minutes, last_sync_at, last_success_at, last_error, last_seen, last_added, last_updated, last_skipped, updated_at)
		 VALUES (?, 1, 0, ?, '', '', '', 0, 0, 0, 0, ?)`,
		tenantID,
		defaultOpenRouterModelSyncIntervalMinutes,
		nowRFC3339(),
	)
}

func ensureOpenRouterModelSyncStateSchema(db *sql.DB) {
	if db == nil || sqliteColumnExists(db, "model_openrouter_sync_state", "last_updated") {
		return
	}
	if _, err := db.Exec("ALTER TABLE model_openrouter_sync_state ADD COLUMN last_updated INTEGER NOT NULL DEFAULT 0"); err != nil {
		log.Warnf("usage: add openrouter sync last_updated column: %v", err)
	}
}

func sqliteColumnExists(db *sql.DB, tableName, columnName string) bool {
	rows, err := db.Query("PRAGMA table_info(" + tableName + ")")
	if err != nil {
		return false
	}
	defer rows.Close()

	for rows.Next() {
		var cid int
		var name string
		var columnType string
		var notNull int
		var defaultValue sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			continue
		}
		if name == columnName {
			return true
		}
	}
	return false
}

func recordOpenRouterModelSyncResultForTenant(tenantID string, result OpenRouterModelSyncResult, syncErr error) OpenRouterModelSyncState {
	tenantID = normalizeTenantID(tenantID)
	db := getDB()
	if db == nil {
		return GetOpenRouterModelSyncStateForTenant(tenantID)
	}
	ensureOpenRouterModelSyncStateRowForTenant(tenantID)
	now := nowRFC3339()
	state := GetOpenRouterModelSyncStateForTenant(tenantID)
	lastSuccessAt := state.LastSuccessAt
	lastError := ""
	if syncErr != nil {
		lastError = syncErr.Error()
	} else {
		lastSuccessAt = now
	}
	_, _ = db.Exec(
		`UPDATE model_openrouter_sync_state
		 SET last_sync_at = ?, last_success_at = ?, last_error = ?, last_seen = ?, last_added = ?, last_updated = ?, last_skipped = ?, updated_at = ?
		 WHERE tenant_id = ? AND id = 1`,
		now,
		lastSuccessAt,
		lastError,
		result.Seen,
		result.Added,
		result.Updated,
		result.Skipped,
		now,
		tenantID,
	)
	return GetOpenRouterModelSyncStateForTenant(tenantID)
}

func normalizeOpenRouterModelSyncInterval(minutes int) int {
	if minutes <= 0 {
		return defaultOpenRouterModelSyncIntervalMinutes
	}
	if minutes < minOpenRouterModelSyncIntervalMinutes {
		return minOpenRouterModelSyncIntervalMinutes
	}
	return minutes
}

func isOpenRouterModelSyncDue(state OpenRouterModelSyncState, now time.Time) bool {
	if state.LastSyncAt == "" {
		return true
	}
	lastSync, err := time.Parse(time.RFC3339, state.LastSyncAt)
	if err != nil {
		return true
	}
	interval := time.Duration(normalizeOpenRouterModelSyncInterval(state.IntervalMinutes)) * time.Minute
	if state.LastError != "" {
		// One failed run used to cost the whole interval, a day by default.
		interval = min(interval, openRouterModelSyncRetry)
	}
	return now.Sub(lastSync) >= interval
}
