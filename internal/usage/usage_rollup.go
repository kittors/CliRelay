package usage

import (
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/cluster"
	log "github.com/sirupsen/logrus"
)

// Serializes absolute rollup rebuild against live request_log writers so blue-green
// catch-up rebuilds cannot race mid-UPSERT.
var usageProjectionMu sync.RWMutex

// Earliest wall time when pending→done finalize is allowed (after blue-green drain).
// Zero means not scheduled / allow only explicit init pending rebuild.
var (
	rollupCatchupEarliestMu sync.Mutex
	rollupCatchupEarliest   time.Time
)

const (
	rollupBucketMinute         = "minute"
	rollupBucketQuotaMinuteUTC = "quota_minute_utc"
	rollupBucketHour           = "hour"
	rollupBucketDay            = "day"
	rollupBucketLifetime       = "lifetime"
	rollupLifetimeStart        = "1970-01-01"
	// minute: 24h, hour: 30d, day: 400d (covers 365d heatmap + buffer)
	rollupMinuteRetention = 24 * time.Hour
	rollupHourRetention   = 30 * 24 * time.Hour
	rollupDayRetention    = 400 * 24 * time.Hour
	usageRollupSchemaSQL  = `
CREATE TABLE IF NOT EXISTS usage_rollup_buckets (
  tenant_id               TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001',
  bucket_kind             TEXT NOT NULL,
  bucket_start            TEXT NOT NULL,
  api_key_id              TEXT NOT NULL DEFAULT '',
  end_user_id             TEXT NOT NULL DEFAULT '',
  auth_subject_id         TEXT NOT NULL DEFAULT '',
  model                   TEXT NOT NULL DEFAULT '',
  source                  TEXT NOT NULL DEFAULT '',
  channel_name            TEXT NOT NULL DEFAULT '',
  request_count           INTEGER NOT NULL DEFAULT 0,
  success_count           INTEGER NOT NULL DEFAULT 0,
  failure_count           INTEGER NOT NULL DEFAULT 0,
  streaming_count         INTEGER NOT NULL DEFAULT 0,
  input_tokens            INTEGER NOT NULL DEFAULT 0,
  output_tokens           INTEGER NOT NULL DEFAULT 0,
  reasoning_tokens        INTEGER NOT NULL DEFAULT 0,
  cached_tokens           INTEGER NOT NULL DEFAULT 0,
  effective_input_tokens  INTEGER NOT NULL DEFAULT 0,
  total_tokens            INTEGER NOT NULL DEFAULT 0,
  cost_total              REAL NOT NULL DEFAULT 0,
  billed_delta            REAL NOT NULL DEFAULT 0,
  owner_delta             REAL NOT NULL DEFAULT 0,
  latency_sum_ms          INTEGER NOT NULL DEFAULT 0,
  latency_count           INTEGER NOT NULL DEFAULT 0,
  first_token_sum_ms      INTEGER NOT NULL DEFAULT 0,
  first_token_count       INTEGER NOT NULL DEFAULT 0,
  cache_read_tokens       INTEGER NOT NULL DEFAULT 0,
  cache_write_tokens      INTEGER NOT NULL DEFAULT 0,
  cache_known_prompt_tokens INTEGER NOT NULL DEFAULT 0,
  generation_count        INTEGER NOT NULL DEFAULT 0,
  generation_output_tokens INTEGER NOT NULL DEFAULT 0,
  generation_sum_ms       INTEGER NOT NULL DEFAULT 0,
  generation_speed_sum    REAL NOT NULL DEFAULT 0,
  updated_at              DATETIME NOT NULL,
  PRIMARY KEY (
    tenant_id, bucket_kind, bucket_start,
    api_key_id, end_user_id, auth_subject_id,
    model, source, channel_name
  )
);
CREATE INDEX IF NOT EXISTS idx_usage_rollup_tenant_kind_start
  ON usage_rollup_buckets(tenant_id, bucket_kind, bucket_start);
CREATE INDEX IF NOT EXISTS idx_usage_rollup_tenant_key_day
  ON usage_rollup_buckets(tenant_id, bucket_kind, api_key_id, bucket_start);
CREATE INDEX IF NOT EXISTS idx_usage_rollup_tenant_user_day
  ON usage_rollup_buckets(tenant_id, bucket_kind, end_user_id, bucket_start);
CREATE INDEX IF NOT EXISTS idx_usage_rollup_tenant_subject_day
  ON usage_rollup_buckets(tenant_id, bucket_kind, auth_subject_id, bucket_start);
CREATE INDEX IF NOT EXISTS idx_usage_rollup_subject_kind_start
  ON usage_rollup_buckets(auth_subject_id, bucket_kind, bucket_start);
`
	// Bump marker when rebuild semantics change so upgrades re-run once.
	usageRollupBackfillMarker = "usage_rollup_buckets_v4"
	rollupMarkerPending       = "pending"
	rollupMarkerDone          = "done"
)

type rollupEvent struct {
	TenantID      string
	APIKeyID      string
	EndUserID     string
	AuthSubjectID string
	Model         string
	Source        string
	ChannelName   string
	Failed        bool
	Streaming     bool
	LatencyMs     int64
	FirstTokenMs  int64
	Tokens        TokenStats
	// Cache is the request's contribution to the cache columns. The live path
	// derives it from Tokens; a rebuild reads it back from request_logs, which
	// does not keep everything Tokens would need to recompute it.
	Cache cacheTotals
	Cost  float64
	// Rate is what the request was billed at; nil means 1. Cost stays the real
	// cost, see billed_cost.go.
	Rate *float64
	// OwnerRate is the key's own rate, nil when it has none.
	OwnerRate *float64
	At        time.Time
}

func (ev rollupEvent) billingRates() billingRates {
	rates := billingRates{account: 1, owner: ev.OwnerRate}
	if ev.Rate != nil {
		rates.account = *ev.Rate
	}
	return rates
}

func ensureUsageRollupTables(db *sql.DB) error {
	if db == nil {
		return nil
	}
	if _, err := db.Exec(usageRollupSchemaSQL); err != nil {
		return fmt.Errorf("usage: create usage_rollup_buckets: %w", err)
	}
	migrateUsageRollupCacheColumns(db)
	migrateUsageRollupGenerationColumns(db)
	migrateUsageRollupBilledColumn(db)
	return nil
}

func bootstrapUsageRollup(db *sql.DB, loc *time.Location) error {
	_ = loc
	// Schema only during InitDB/InitPostgres. Historical rebuild runs later via
	// RunUsageRollupBackfillAtInit after YAML key import + end-user backfill.
	return ensureUsageRollupTables(db)
}

// RunUsageRollupBackfillAtInit rebuilds usage_rollup_buckets from surviving request_logs.
// Must run after api_keys are imported and end_user_id ownership is populated.
// Leaves marker as "pending" so a post-drain catch-up can include old-slot rows
// before detail cleanup is allowed ("done").
func RunUsageRollupBackfillAtInit() error {
	usageWriteLease.RLock()
	defer usageWriteLease.RUnlock()
	return runUsageRollupBackfillAtInitDBLeased(getDB(), getUsageLocation(), rollupMarkerPending)
}

// ScheduleUsageRollupBlueGreenCatchup waits for old-slot drain, then absolute-rebuilds
// once more and marks done. Only runs while marker is not yet done — never wipes
// lifetime rollup after detail retention has already pruned request_logs.
// Retries until success so a single failed catch-up cannot leave cleanup gated forever.
func ScheduleUsageRollupBlueGreenCatchup() {
	// Maintenance must not finalize before this instant (drain + cutover lag).
	rollupCatchupEarliestMu.Lock()
	rollupCatchupEarliest = time.Now().Add(90 * time.Second)
	earliest := rollupCatchupEarliest
	rollupCatchupEarliestMu.Unlock()

	go func() {
		if d := time.Until(earliest); d > 0 {
			time.Sleep(d)
		}
		attempt := 0
		for {
			if usageRollupBackfillCompleted(getDB()) {
				return
			}
			if !cluster.Default().IsLeader() {
				// The leader runs the catch-up. Keep checking: leadership can
				// move here before the marker reaches done.
				time.Sleep(60 * time.Second)
				continue
			}
			attempt++
			if err := runCurrentUsageRollupCatchup(); err != nil {
				log.Errorf("usage: blue-green rollup catch-up attempt %d failed: %v", attempt, err)
				// Keep retrying; detail cleanup stays blocked while pending.
				time.Sleep(60 * time.Second)
				continue
			}
			log.Infof("usage: blue-green rollup catch-up marked done on attempt %d", attempt)
			return
		}
	}()
}

func usageRollupBackfillCompleted(db *sql.DB) bool {
	if db == nil {
		return false
	}
	return projectionMarkerValue(db, usageRollupBackfillMarker) == rollupMarkerDone
}

// maybeFinalizeUsageRollupCatchup is called from maintenance as a backup finalizer.
// It never runs before rollupCatchupEarliest (drain window) so it cannot race old slot.
func maybeFinalizeUsageRollupCatchup(db *sql.DB) {
	if db == nil || !cluster.Default().IsLeader() || usageRollupBackfillCompleted(db) {
		return
	}
	if projectionMarkerValue(db, usageRollupBackfillMarker) != rollupMarkerPending {
		return
	}
	rollupCatchupEarliestMu.Lock()
	earliest := rollupCatchupEarliest
	rollupCatchupEarliestMu.Unlock()
	if earliest.IsZero() || time.Now().Before(earliest) {
		return
	}
	if err := runUsageRollupBackfillAtInitDB(db, metadataForUsageDB(db).loc, rollupMarkerDone); err != nil {
		log.Warnf("usage: maintenance rollup catch-up: %v", err)
		return
	}
	log.Info("usage: maintenance rollup catch-up marked done")
}

// runUsageRollupBackfillAtInitDB absolute-rebuilds rollup from surviving request_logs.
// No-op when marker is already "done" (lifetime history may only live in rollup).
// finalMarker is "pending" (init) or "done" (post-drain catch-up).
func runUsageRollupBackfillAtInitDB(db *sql.DB, loc *time.Location, finalMarker string) error {
	usageWriteLease.RLock()
	defer usageWriteLease.RUnlock()
	return runUsageRollupBackfillAtInitDBLeased(db, loc, finalMarker)
}

func runUsageRollupBackfillAtInitDBLeased(db *sql.DB, loc *time.Location, finalMarker string) error {
	if db == nil {
		return nil
	}
	ensureUsageProjectionMarkerTable(db)
	if finalMarker != rollupMarkerPending && finalMarker != rollupMarkerDone {
		finalMarker = rollupMarkerPending
	}
	// Day keys come from the explicit store, never a concurrently reopened one.
	_ = loc

	// Exclusive rebuild: re-check marker under lock so concurrent finalizers cannot
	// double-DELETE after the first writer already marked done and cleanup ran.
	usageProjectionMu.Lock()
	defer usageProjectionMu.Unlock()

	current := projectionMarkerValue(db, usageRollupBackfillMarker)
	if current == rollupMarkerDone {
		return nil
	}
	// pending→pending rebuild is allowed (init retry); pending→done is catch-up.

	// Resolve end_user_id from api_keys after identity tables exist.
	// Map by api_key_id first, then raw secret for legacy empty-id rows.
	keyIDToEndUser := map[string]string{}
	secretToEndUser := map[string]string{}
	secretToKeyID := map[string]string{}
	// end_user_id is UUID on Postgres; cast to text so empty COALESCE works on both drivers.
	keyRows, err := db.Query(`SELECT id, key, COALESCE(CAST(end_user_id AS TEXT), '') FROM api_keys`)
	if err != nil {
		// api_keys missing is fatal for correct ownership; do not write marker.
		return fmt.Errorf("usage: rollup backfill query api_keys: %w", err)
	}
	for keyRows.Next() {
		var id, key, endUser string
		if err := keyRows.Scan(&id, &key, &endUser); err != nil {
			_ = keyRows.Close()
			return fmt.Errorf("usage: rollup backfill scan api_keys: %w", err)
		}
		id = strings.TrimSpace(id)
		key = strings.TrimSpace(key)
		endUser = strings.TrimSpace(endUser)
		if id != "" {
			keyIDToEndUser[id] = endUser
		}
		if key != "" {
			secretToEndUser[key] = endUser
			if id != "" {
				secretToKeyID[key] = id
			}
		}
	}
	if err := keyRows.Err(); err != nil {
		_ = keyRows.Close()
		return fmt.Errorf("usage: rollup backfill api_keys rows: %w", err)
	}
	_ = keyRows.Close()

	type backfillRow struct {
		ev rollupEvent
	}
	events := make([]backfillRow, 0)
	rows, err := db.Query(`
		SELECT tenant_id, COALESCE(api_key_id,''), COALESCE(auth_subject_id,''),
		       COALESCE(model,''), COALESCE(source,''), COALESCE(channel_name,''),
		       failed, streaming, latency_ms, first_token_ms,
		       input_tokens, output_tokens, reasoning_tokens, cached_tokens, total_tokens,
		       cost, billing_rate, owner_rate, timestamp, COALESCE(api_key,''),
		       cache_read_tokens, cache_write_tokens, prompt_tokens
		FROM request_logs
		ORDER BY timestamp ASC, id ASC
	`)
	if err != nil {
		// Do not mark done on read failure — next startup must retry.
		return fmt.Errorf("usage: rollup backfill query request_logs: %w", err)
	}
	for rows.Next() {
		var (
			tenantID, apiKeyID, authSubjectID, model, source, channel, ts, apiKey string
			failed, streaming                                                     int
			latencyMs, firstTokenMs                                               int64
			inTok, outTok, reasonTok, cachedTok, totalTok                         int64
			cost, rate                                                            float64
			ownerRate                                                             *float64
			cacheRead, cacheWrite, promptTok                                      sql.NullInt64
		)
		if err = rows.Scan(
			&tenantID, &apiKeyID, &authSubjectID, &model, &source, &channel,
			&failed, &streaming, &latencyMs, &firstTokenMs,
			&inTok, &outTok, &reasonTok, &cachedTok, &totalTok,
			&cost, &rate, &ownerRate, &ts, &apiKey,
			&cacheRead, &cacheWrite, &promptTok,
		); err != nil {
			_ = rows.Close()
			return fmt.Errorf("usage: rollup backfill scan: %w", err)
		}
		at, ok := parseStoredTimeString(ts)
		if !ok {
			continue
		}
		apiKeyID = strings.TrimSpace(apiKeyID)
		apiKey = strings.TrimSpace(apiKey)
		endUserID := ""
		if apiKeyID != "" {
			endUserID = keyIDToEndUser[apiKeyID]
		}
		if endUserID == "" && apiKey != "" {
			endUserID = secretToEndUser[apiKey]
		}
		if apiKeyID == "" && apiKey != "" {
			apiKeyID = secretToKeyID[apiKey]
		}
		events = append(events, backfillRow{ev: rollupEvent{
			TenantID:      tenantID,
			APIKeyID:      apiKeyID,
			EndUserID:     endUserID,
			AuthSubjectID: authSubjectID,
			Model:         model,
			Source:        source,
			ChannelName:   channel,
			Failed:        failed != 0,
			Streaming:     streaming != 0,
			LatencyMs:     latencyMs,
			FirstTokenMs:  firstTokenMs,
			Tokens: TokenStats{
				InputTokens: inTok, OutputTokens: outTok, ReasoningTokens: reasonTok,
				CachedTokens: cachedTok, TotalTokens: totalTok,
			},
			Cache:     cacheTotalsFromStoredRow(cacheRead, cacheWrite, promptTok),
			Cost:      cost,
			Rate:      &rate,
			OwnerRate: ownerRate,
			At:        at,
		}})
	}
	if err = rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	// Single transaction: wipe incomplete projection + rebuild + marker.
	// Prevents double-count if process dies between commit and marker write.
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("usage: rollup backfill begin: %w", err)
	}
	if proceed, errLock := lockUsageRollupRebuildTx(tx); errLock != nil || !proceed {
		_ = tx.Rollback()
		return errLock
	}
	if _, err = tx.Exec(`DELETE FROM usage_rollup_buckets`); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("usage: rollup backfill clear: %w", err)
	}
	bound := usageMetadataTx{usageWriteTx: tx, metadata: metadataForUsageDB(db)}
	for _, item := range events {
		if err = projectUsageRollupTx(bound, item.ev); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err = tx.Exec(`
		INSERT INTO usage_projection_markers (marker_key, marker_value, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(marker_key) DO UPDATE SET
			marker_value = excluded.marker_value,
			updated_at = excluded.updated_at
	`, usageRollupBackfillMarker, finalMarker, now); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("usage: rollup backfill marker: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("usage: rollup backfill commit: %w", err)
	}
	return nil
}

func rollupBucketStarts(at time.Time, loc *time.Location) map[string]string {
	if loc == nil {
		loc = time.Local
	}
	local := at.In(loc)
	return map[string]string{
		rollupBucketMinute:         local.Format("2006-01-02T15:04"),
		rollupBucketQuotaMinuteUTC: at.UTC().Format("2006-01-02T15:04"),
		rollupBucketHour:           local.Format("2006-01-02T15"),
		rollupBucketDay:            local.Format("2006-01-02"),
		rollupBucketLifetime:       rollupLifetimeStart,
	}
}

func projectUsageRollupTx(tx usageMetadataWriteTx, ev rollupEvent) error {
	if tx == nil {
		return nil
	}
	ev.TenantID = normalizeTenantID(ev.TenantID)
	ev.APIKeyID = strings.TrimSpace(ev.APIKeyID)
	ev.EndUserID = strings.TrimSpace(ev.EndUserID)
	ev.AuthSubjectID = strings.TrimSpace(ev.AuthSubjectID)
	ev.Model = strings.TrimSpace(ev.Model)
	ev.Source = strings.TrimSpace(ev.Source)
	ev.ChannelName = strings.TrimSpace(ev.ChannelName)
	if ev.At.IsZero() {
		ev.At = time.Now()
	}

	successInc, failureInc := int64(1), int64(0)
	if ev.Failed {
		successInc, failureInc = 0, 1
	}
	streamingInc := int64(0)
	if ev.Streaming {
		streamingInc = 1
	}
	// cached_tokens and effective_input_tokens only feed the cache rate of
	// builds older than the cache columns; they keep their meaning so that a
	// rollback to such a build reads what it expects.
	effectiveInput := effectiveInputTokenTotal(ev.Tokens.InputTokens, ev.Tokens.CachedTokens)
	latencyCount := int64(0)
	if ev.LatencyMs > 0 {
		latencyCount = 1
	}
	firstTokenCount := int64(0)
	if ev.FirstTokenMs > 0 {
		firstTokenCount = 1
	}
	// Live writes and the rebuild from request_logs both land here, so the
	// two agree on which requests are generation-speed samples.
	generation := requestGenerationTotals(ev.Failed, ev.Streaming, ev.LatencyMs, ev.FirstTokenMs, ev.Tokens.OutputTokens)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	// The transaction carries its store metadata, including during bootstrap.
	loc := tx.usageMetadata().loc
	if loc == nil {
		loc = time.Local
	}
	starts := rollupBucketStarts(ev.At, loc)
	rates := ev.billingRates()

	const upsertSQL = `
		INSERT INTO usage_rollup_buckets (
			tenant_id, bucket_kind, bucket_start,
			api_key_id, end_user_id, auth_subject_id,
			model, source, channel_name,
			request_count, success_count, failure_count, streaming_count,
			input_tokens, output_tokens, reasoning_tokens, cached_tokens,
			effective_input_tokens, total_tokens, cost_total, billed_delta, owner_delta,
			latency_sum_ms, latency_count, first_token_sum_ms, first_token_count,
			cache_read_tokens, cache_write_tokens, cache_known_prompt_tokens,
			generation_count, generation_output_tokens, generation_sum_ms, generation_speed_sum,
			updated_at
		) VALUES (
			?, ?, ?,
			?, ?, ?,
			?, ?, ?,
			1, ?, ?, ?,
			?, ?, ?, ?,
			?, ?, ?, ?, ?,
			?, ?, ?, ?,
			?, ?, ?,
			?, ?, ?, ?,
			?
		)
		ON CONFLICT(
			tenant_id, bucket_kind, bucket_start,
			api_key_id, end_user_id, auth_subject_id,
			model, source, channel_name
		) DO UPDATE SET
			request_count = usage_rollup_buckets.request_count + 1,
			success_count = usage_rollup_buckets.success_count + excluded.success_count,
			failure_count = usage_rollup_buckets.failure_count + excluded.failure_count,
			streaming_count = usage_rollup_buckets.streaming_count + excluded.streaming_count,
			input_tokens = usage_rollup_buckets.input_tokens + excluded.input_tokens,
			output_tokens = usage_rollup_buckets.output_tokens + excluded.output_tokens,
			reasoning_tokens = usage_rollup_buckets.reasoning_tokens + excluded.reasoning_tokens,
			cached_tokens = usage_rollup_buckets.cached_tokens + excluded.cached_tokens,
			effective_input_tokens = usage_rollup_buckets.effective_input_tokens + excluded.effective_input_tokens,
			total_tokens = usage_rollup_buckets.total_tokens + excluded.total_tokens,
			cost_total = usage_rollup_buckets.cost_total + excluded.cost_total,
			billed_delta = usage_rollup_buckets.billed_delta + excluded.billed_delta,
			owner_delta = usage_rollup_buckets.owner_delta + excluded.owner_delta,
			latency_sum_ms = usage_rollup_buckets.latency_sum_ms + excluded.latency_sum_ms,
			latency_count = usage_rollup_buckets.latency_count + excluded.latency_count,
			first_token_sum_ms = usage_rollup_buckets.first_token_sum_ms + excluded.first_token_sum_ms,
			first_token_count = usage_rollup_buckets.first_token_count + excluded.first_token_count,
			cache_read_tokens = usage_rollup_buckets.cache_read_tokens + excluded.cache_read_tokens,
			cache_write_tokens = usage_rollup_buckets.cache_write_tokens + excluded.cache_write_tokens,
			cache_known_prompt_tokens = usage_rollup_buckets.cache_known_prompt_tokens + excluded.cache_known_prompt_tokens,
			generation_count = usage_rollup_buckets.generation_count + excluded.generation_count,
			generation_output_tokens = usage_rollup_buckets.generation_output_tokens + excluded.generation_output_tokens,
			generation_sum_ms = usage_rollup_buckets.generation_sum_ms + excluded.generation_sum_ms,
			generation_speed_sum = usage_rollup_buckets.generation_speed_sum + excluded.generation_speed_sum,
			updated_at = excluded.updated_at
	`

	// Fixed order avoids Postgres deadlocks when concurrent writers UPSERT the same key.
	for _, kind := range []string{rollupBucketMinute, rollupBucketQuotaMinuteUTC, rollupBucketHour, rollupBucketDay, rollupBucketLifetime} {
		start := starts[kind]
		if _, err := tx.Exec(upsertSQL,
			ev.TenantID, kind, start,
			ev.APIKeyID, ev.EndUserID, ev.AuthSubjectID,
			ev.Model, ev.Source, ev.ChannelName,
			successInc, failureInc, streamingInc,
			ev.Tokens.InputTokens, ev.Tokens.OutputTokens, ev.Tokens.ReasoningTokens, ev.Tokens.CachedTokens,
			effectiveInput, ev.Tokens.TotalTokens, ev.Cost, billedDelta(ev.Cost, rates.account), ownerDelta(ev.Cost, rates),
			ev.LatencyMs, latencyCount, ev.FirstTokenMs, firstTokenCount,
			ev.Cache.ReadTokens, ev.Cache.WriteTokens, ev.Cache.KnownPromptTokens,
			generation.Count, generation.OutputTokens, generation.SumMs, generation.SpeedSum,
			now,
		); err != nil {
			return fmt.Errorf("usage: project rollup %s: %w", kind, err)
		}
	}
	return nil
}

func resolveEndUserIDForKey(apiKey string) string {
	row := GetAPIKey(strings.TrimSpace(apiKey))
	if row == nil {
		return ""
	}
	return strings.TrimSpace(row.EndUserID)
}

// commitLogWithProjections writes tenant rollup and shared subject buckets, then commits.
// Caller must already hold usageProjectionMu.RLock (see insertLogIdentity).
func commitLogWithProjections(tx usageMetadataWriteTx, ev rollupEvent) error {
	if err := projectLogWriteTx(tx, ev); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// projectLogWriteTx applies every projection of one request log write without
// committing, so the live writer can tell a failed projection (nothing
// committed) from a failed COMMIT (outcome unknown).
func projectLogWriteTx(tx usageMetadataWriteTx, ev rollupEvent) error {
	if err := projectUsageRollupTx(tx, ev); err != nil {
		return err
	}
	if ev.AuthSubjectID != "" {
		if err := projectAIAccountSubjectUsageTx(tx, ev.AuthSubjectID, ev.Failed, ev.Cost, ev.Tokens.TotalTokens, ev.At); err != nil {
			return fmt.Errorf("project shared auth subject usage: %w", err)
		}
	}
	// 5h 窗口锚点只在实时落账时推进，不放进 projectUsageRollupTx：后者也服务
	// 全量重建，重放历史事件会把锚点改写成过去的时刻。锚点是运行时状态，重建
	// 消费桶时不应被回退。
	return touchFiveHourWindowAnchorsTx(tx, ev)
}

// touchFiveHourWindowAnchorsTx 为本次消费涉及的 Key 与账号各自开窗。只有真正
// 扣到额度的请求才开窗：5h 是美元额度，让零成本或倍率为 0 的请求提前开窗会白白吃掉窗口。
// 两边的倍率可以不同，所以各看各的。
func touchFiveHourWindowAnchorsTx(tx usageWriteTx, ev rollupEvent) error {
	rates := ev.billingRates()
	at := ev.At
	if at.IsZero() {
		at = time.Now()
	}
	if ev.Cost*rates.key() > 0 {
		if err := touchFiveHourWindowAnchorTx(tx, ev.TenantID, periodResetSubjectAPIKey, ev.APIKeyID, at); err != nil {
			return err
		}
	}
	if ev.Cost*rates.account <= 0 {
		return nil
	}
	return touchFiveHourWindowAnchorTx(tx, ev.TenantID, periodResetSubjectEndUser, ev.EndUserID, at)
}

// cleanupExpiredUsageRollupBuckets prunes minute/hour/day buckets past retention.
// lifetime buckets are never deleted.
func cleanupExpiredUsageRollupBuckets(db *sql.DB) (int64, error) {
	if db == nil {
		return 0, nil
	}
	loc := metadataForUsageDB(db).loc
	if loc == nil {
		loc = time.Local
	}
	now := time.Now().In(loc)
	cuts := []struct {
		kind string
		from string
	}{
		{rollupBucketMinute, now.Add(-rollupMinuteRetention).Format("2006-01-02T15:04")},
		{rollupBucketQuotaMinuteUTC, time.Now().UTC().Add(-rollupMinuteRetention).Format("2006-01-02T15:04")},
		{rollupBucketHour, now.Add(-rollupHourRetention).Format("2006-01-02T15")},
		{rollupBucketDay, now.Add(-rollupDayRetention).Format("2006-01-02")},
	}
	var deleted int64
	for _, c := range cuts {
		res, err := db.Exec(`
			DELETE FROM usage_rollup_buckets
			WHERE bucket_kind = ? AND bucket_start < ?
		`, c.kind, c.from)
		if err != nil {
			return deleted, fmt.Errorf("usage: prune rollup %s: %w", c.kind, err)
		}
		n, _ := res.RowsAffected()
		deleted += n
	}
	return deleted, nil
}

func runCurrentUsageRollupCatchup() error {
	usageWriteLease.RLock()
	defer usageWriteLease.RUnlock()
	db := getDB()
	return runUsageRollupBackfillAtInitDBLeased(db, metadataForUsageDB(db).loc, rollupMarkerDone)
}
