package modelconfig

import (
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/storage/postgres/compatdriver"
)

func openPostgresTestSchema(t *testing.T, dsn, schema string) *sql.DB {
	t.Helper()
	admin, err := sql.Open(compatdriver.DriverName, dsn)
	if err != nil {
		t.Fatalf("open postgres admin: %v", err)
	}
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		_ = admin.Close()
		t.Fatalf("create schema %s: %v", schema, err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(`DROP SCHEMA IF EXISTS ` + schema + ` CASCADE`)
		_ = admin.Close()
	})

	scopedDSN := appendPostgresSearchPath(dsn, schema)
	db, err := sql.Open(compatdriver.DriverName, scopedDSN)
	if err != nil {
		t.Fatalf("open postgres schema %s: %v", schema, err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(2)

	if _, err := db.Exec(`
		CREATE TABLE tenants (
		  id UUID PRIMARY KEY
		);
		CREATE TABLE model_pricing (
		  tenant_id                     UUID NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001' REFERENCES tenants(id),
		  model_id                      TEXT NOT NULL,
		  input_price_per_million       DOUBLE PRECISION NOT NULL DEFAULT 0,
		  output_price_per_million      DOUBLE PRECISION NOT NULL DEFAULT 0,
		  cached_price_per_million      DOUBLE PRECISION NOT NULL DEFAULT 0,
		  cache_read_price_per_million  DOUBLE PRECISION NOT NULL DEFAULT 0,
		  cache_write_price_per_million DOUBLE PRECISION NOT NULL DEFAULT 0,
		  updated_at                    TIMESTAMPTZ NOT NULL,
		  PRIMARY KEY (tenant_id, model_id)
		);
		CREATE TABLE model_configs (
		  tenant_id                     UUID NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001' REFERENCES tenants(id),
		  model_id                      TEXT NOT NULL,
		  owned_by                      TEXT NOT NULL DEFAULT '',
		  display_name                  TEXT NOT NULL DEFAULT '',
		  description                   TEXT NOT NULL DEFAULT '',
		  enabled                       INTEGER NOT NULL DEFAULT 1,
		  input_modalities              TEXT NOT NULL DEFAULT '',
		  output_modalities             TEXT NOT NULL DEFAULT '',
		  context_length                INTEGER NOT NULL DEFAULT 0,
		  max_completion_tokens         INTEGER NOT NULL DEFAULT 0,
		  supported_parameters          TEXT NOT NULL DEFAULT '',
		  reasoning                     TEXT NOT NULL DEFAULT '',
		  knowledge_cutoff              TEXT NOT NULL DEFAULT '',
		  pricing_mode                  TEXT NOT NULL DEFAULT 'token',
		  input_price_per_million       DOUBLE PRECISION NOT NULL DEFAULT 0,
		  output_price_per_million      DOUBLE PRECISION NOT NULL DEFAULT 0,
		  cached_price_per_million      DOUBLE PRECISION NOT NULL DEFAULT 0,
		  cache_read_price_per_million  DOUBLE PRECISION NOT NULL DEFAULT 0,
		  cache_write_price_per_million DOUBLE PRECISION NOT NULL DEFAULT 0,
		  price_per_call                DOUBLE PRECISION NOT NULL DEFAULT 0,
		  source                        TEXT NOT NULL DEFAULT 'user',
		  updated_at                    TIMESTAMPTZ NOT NULL,
		  PRIMARY KEY (tenant_id, model_id)
		);
		CREATE TABLE model_owner_presets (
		  tenant_id   UUID NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001' REFERENCES tenants(id),
		  value       TEXT NOT NULL,
		  label       TEXT NOT NULL DEFAULT '',
		  description TEXT NOT NULL DEFAULT '',
		  enabled     INTEGER NOT NULL DEFAULT 1,
		  updated_at  TIMESTAMPTZ NOT NULL,
		  PRIMARY KEY (tenant_id, value)
		);
	`); err != nil {
		t.Fatalf("init postgres schema %s: %v", schema, err)
	}
	for _, tid := range []string{
		systemTenantID,
		"11111111-1111-1111-1111-111111111101",
		"22222222-2222-2222-2222-222222222202",
		"33333333-3333-3333-3333-333333333303",
		"44444444-4444-4444-4444-444444444404",
	} {
		if _, err := db.Exec(`INSERT INTO tenants (id) VALUES (?)`, tid); err != nil {
			t.Fatalf("seed tenant %s: %v", tid, err)
		}
	}
	return db
}

func appendPostgresSearchPath(dsn, schema string) string {
	if strings.Contains(dsn, "://") {
		sep := "?"
		if strings.Contains(dsn, "?") {
			sep = "&"
		}
		return dsn + sep + "search_path=" + schema
	}
	return dsn + " search_path=" + schema
}

func TestSeedAndRepairMatchesLegacyPostgres(t *testing.T) {
	dsn := os.Getenv("CLIRELAY_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("CLIRELAY_POSTGRES_TEST_DSN is not set")
	}

	suffix := time.Now().UnixNano()
	legacyDB := openPostgresTestSchema(t, dsn, fmt.Sprintf("mc_seed_legacy_%d", suffix))
	newDB := openPostgresTestSchema(t, dsn, fmt.Sprintf("mc_seed_new_%d", suffix))

	seedDifferentialFixture(t, legacyDB)
	seedDifferentialFixture(t, newDB)

	// Add a mixed-case model row to verify PostgreSQL case-sensitive LIKE parity.
	for _, db := range []*sql.DB{legacyDB, newDB} {
		if _, err := db.Exec(`INSERT INTO model_configs (tenant_id, model_id, owned_by, enabled, source, updated_at)
			VALUES ('44444444-4444-4444-4444-444444444404', 'GPT-Image-99', 'custom', 1, 'user', '2026-01-01T00:00:00Z')`); err != nil {
			t.Fatalf("seed mixed-case row: %v", err)
		}
		// Seed extra rows so multi-row inserts and window dedup are exercised on PG.
		for i := 0; i < 120; i++ {
			tid := systemTenantID
			if i%2 == 1 {
				tid = "11111111-1111-1111-1111-111111111101"
			}
			if _, err := db.Exec(`INSERT INTO model_pricing (tenant_id, model_id, input_price_per_million, output_price_per_million, cached_price_per_million, updated_at)
				VALUES (?, ?, ?, ?, ?, '2026-01-01T00:00:00Z')`,
				tid, fmt.Sprintf("pg-bulk-%03d", i), float64(i)+0.5, float64(i)+1.5, 0.1,
			); err != nil {
				t.Fatalf("seed bulk pricing %d: %v", i, err)
			}
		}
	}

	legacySeedAndRepairModelConfigRows(legacyDB)
	seedAndRepairModelConfigRows(newDB)

	wantCfg, wantPre := dumpModelConfigsAndPresets(t, legacyDB, true)
	gotCfg, gotPre := dumpModelConfigsAndPresets(t, newDB, true)
	if !reflect.DeepEqual(gotCfg, wantCfg) {
		diffConfigs(t, wantCfg, gotCfg)
	}
	if !reflect.DeepEqual(gotPre, wantPre) {
		t.Fatalf("owner presets mismatch:\nwant (%d): %+v\ngot  (%d): %+v", len(wantPre), wantPre, len(gotPre), gotPre)
	}

	// Simulate pricing table change and restart.
	for _, db := range []*sql.DB{legacyDB, newDB} {
		if _, err := db.Exec(`UPDATE model_pricing SET input_price_per_million = 11.25, output_price_per_million = 33.75 WHERE tenant_id = ? AND model_id = 'gpt-5.5'`, systemTenantID); err != nil {
			t.Fatalf("update pricing: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO model_pricing (tenant_id, model_id, input_price_per_million, output_price_per_million, cached_price_per_million, updated_at)
			VALUES (?, 'new-after-restart', 2.0, 4.0, 0.2, '2026-01-02T00:00:00Z')`, systemTenantID); err != nil {
			t.Fatalf("insert pricing: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO model_pricing (tenant_id, model_id, input_price_per_million, output_price_per_million, cached_price_per_million, updated_at)
			VALUES ('11111111-1111-1111-1111-111111111101', 'legacy-sys-only', 999, 999, 999, '2026-01-02T00:00:00Z')`); err != nil {
			t.Fatalf("insert tenant pricing: %v", err)
		}
	}

	legacySeedAndRepairModelConfigRows(legacyDB)
	seedAndRepairModelConfigRows(newDB)

	wantCfg, wantPre = dumpModelConfigsAndPresets(t, legacyDB, true)
	gotCfg, gotPre = dumpModelConfigsAndPresets(t, newDB, true)
	if !reflect.DeepEqual(gotCfg, wantCfg) {
		diffConfigs(t, wantCfg, gotCfg)
	}
	if !reflect.DeepEqual(gotPre, wantPre) {
		t.Fatalf("owner presets after restart mismatch:\nwant: %+v\ngot:  %+v", wantPre, gotPre)
	}

	// Idempotent restart: repeating leaves rows unchanged.
	seedAndRepairModelConfigRows(newDB)
	gotCfg2, gotPre2 := dumpModelConfigsAndPresets(t, newDB, true)
	if !reflect.DeepEqual(gotCfg2, gotCfg) {
		diffConfigs(t, gotCfg, gotCfg2)
	}
	if !reflect.DeepEqual(gotPre2, gotPre) {
		t.Fatalf("owner presets after second restart changed:\nwant: %+v\ngot:  %+v", gotPre, gotPre2)
	}
}
