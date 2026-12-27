package modelconfig

import (
	"testing"
)

// Databases from before the price refresh hold prices operators typed in, which
// it must not replace.
func TestUpgradeKeepsPricesOperatorsSet(t *testing.T) {
	db := newSeededTestDB(t)
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := db.Exec(statement, args...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	insert := func(id, source string, input float64) {
		t.Helper()
		exec(`INSERT INTO model_configs (tenant_id, model_id, enabled, pricing_mode, input_price_per_million, source, updated_at)
			 VALUES (?, ?, 1, 'token', ?, ?, '')`, systemTenant, id, input, source)
	}
	insert("added-by-operator", "user", 2)
	insert("added-without-price", "user", 0)
	insert("edited-in-library", "seed", 3)
	insert("edited-in-library-mini", "seed", 3)
	insert("synced", "openrouter", 4)
	exec(`CREATE TABLE IF NOT EXISTS pricing_resync_jobs (id INTEGER PRIMARY KEY, tenant_id TEXT, model_ids TEXT, origin TEXT)`)
	exec(`INSERT INTO pricing_resync_jobs (tenant_id, model_ids, origin) VALUES (?, '["edited-in-library"]', 'manual'), (?, '["synced"]', 'auto')`,
		systemTenant, systemTenant)
	exec(`ALTER TABLE model_configs DROP COLUMN price_locked`)
	exec(`ALTER TABLE model_openrouter_sync_state DROP COLUMN price_refresh_enabled`)

	InitTables(db)
	locked := func(id string) bool {
		t.Helper()
		var value int
		if err := db.QueryRow(`SELECT price_locked FROM model_configs WHERE tenant_id = ? AND model_id = ?`, systemTenant, id).Scan(&value); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		return value == 1
	}
	for id, want := range map[string]bool{
		"added-by-operator": true, "added-without-price": false, "edited-in-library": true,
		"edited-in-library-mini": false, "synced": false,
	} {
		if got := locked(id); got != want {
			t.Errorf("%s locked = %v, want %v", id, got, want)
		}
	}
	// Only the upgrade marks rows: a price handed back to the refresh stays so.
	exec(`UPDATE model_configs SET price_locked = 0 WHERE model_id = 'added-by-operator'`)
	InitTables(db)
	if locked("added-by-operator") {
		t.Error("a restart locked the price again")
	}
	var off int
	if err := db.QueryRow(`SELECT COUNT(*) FROM model_openrouter_sync_state WHERE price_refresh_enabled = 0`).Scan(&off); err != nil || off != 0 {
		t.Errorf("tenants with the refresh off after the upgrade = %d: %v", off, err)
	}
}
