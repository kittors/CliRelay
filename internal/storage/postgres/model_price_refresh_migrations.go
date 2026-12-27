package postgres

// modelPriceRefreshSQL backs the automatic price refresh (see
// internal/usage/model_price_refresh.go): whether an operator set a model's
// price, which the refresh then leaves alone, and per tenant whether the refresh
// runs, when it last looked, its last error and the prices it changed.
//
// Prices operators set before this column existed are marked from what is left
// of the edit: rows they added (source "user"), and models whose price was
// edited in the panel, which queued a manual resync job. A library edit kept
// the source "seed", so the job is its only trace.
const modelPriceRefreshSQL = `
ALTER TABLE model_configs ADD COLUMN IF NOT EXISTS price_locked INTEGER NOT NULL DEFAULT 0;

ALTER TABLE model_openrouter_sync_state ADD COLUMN IF NOT EXISTS price_refresh_enabled INTEGER NOT NULL DEFAULT 1;
ALTER TABLE model_openrouter_sync_state ADD COLUMN IF NOT EXISTS price_checked_at TEXT NOT NULL DEFAULT '';
ALTER TABLE model_openrouter_sync_state ADD COLUMN IF NOT EXISTS price_error TEXT NOT NULL DEFAULT '';
ALTER TABLE model_openrouter_sync_state ADD COLUMN IF NOT EXISTS price_changes TEXT NOT NULL DEFAULT '';

UPDATE model_configs SET price_locked = 1
 WHERE source = 'user'
   AND (input_price_per_million > 0 OR output_price_per_million > 0 OR price_per_call > 0);

UPDATE model_configs mc SET price_locked = 1
 WHERE EXISTS (
   SELECT 1 FROM pricing_resync_jobs j
    WHERE j.origin = 'manual' AND j.tenant_id = mc.tenant_id
      AND strpos(j.model_ids, '"' || mc.model_id || '"') > 0);
`
