package modelconfig

import (
	"database/sql"
	"fmt"

	log "github.com/sirupsen/logrus"
)

// lockOperatorPricesSQL marks the prices operators set before price_locked
// existed, so the price refresh does not replace them: priced rows an operator
// added, and models whose price was edited in the panel, which leaves a manual
// resync job. Library edits kept the source "seed", so the jobs are the only
// trace of them. PostgreSQL runs the same rule in its migration
// (internal/storage/postgres/model_price_refresh_migrations.go).
const lockOperatorPricesSQL = `UPDATE model_configs SET price_locked = 1
	 WHERE (input_price_per_million > 0 OR output_price_per_million > 0 OR price_per_call > 0)
	   AND source = 'user'`

const lockResyncedPricesSQL = `UPDATE model_configs SET price_locked = 1
	 WHERE EXISTS (
	   SELECT 1 FROM pricing_resync_jobs j
	    WHERE j.origin = 'manual' AND j.tenant_id = model_configs.tenant_id
	      AND instr(j.model_ids, '"' || model_configs.model_id || '"') > 0)`

func ensurePriceLockColumn(db *sql.DB) {
	if sqliteColumnExists(db, "model_configs", "price_locked") {
		return
	}
	if _, err := db.Exec("ALTER TABLE model_configs ADD COLUMN price_locked INTEGER NOT NULL DEFAULT 0"); err != nil {
		log.Warnf("sqlite/modelconfig: add model config column price_locked: %v", err)
		return
	}
	statements := []string{lockOperatorPricesSQL}
	if sqliteColumnExists(db, "model_configs", "tenant_id") && sqliteColumnExists(db, "pricing_resync_jobs", "model_ids") {
		statements = append(statements, lockResyncedPricesSQL)
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			log.Warnf("sqlite/modelconfig: keep operator prices: %v", err)
		}
	}
}

func ensurePriceRefreshStateColumns(db *sql.DB) {
	if !sqliteColumnExists(db, "model_openrouter_sync_state", "id") {
		return
	}
	for _, column := range []struct{ name, definition string }{
		{"price_refresh_enabled", "INTEGER NOT NULL DEFAULT 1"},
		{"price_checked_at", "TEXT NOT NULL DEFAULT ''"},
		{"price_error", "TEXT NOT NULL DEFAULT ''"},
		{"price_changes", "TEXT NOT NULL DEFAULT ''"},
	} {
		if sqliteColumnExists(db, "model_openrouter_sync_state", column.name) {
			continue
		}
		if _, err := db.Exec(fmt.Sprintf("ALTER TABLE model_openrouter_sync_state ADD COLUMN %s %s", column.name, column.definition)); err != nil {
			log.Warnf("sqlite/modelconfig: add openrouter sync column %s: %v", column.name, err)
		}
	}
}
