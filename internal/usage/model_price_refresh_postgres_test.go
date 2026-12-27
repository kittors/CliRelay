package usage

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/storage/postgres"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/testutil/postgrestest"
)

// Production runs on PostgreSQL, where tenant ids are UUIDs and the columns come
// from a migration that also marks the prices operators set before it.
func TestPostgresModelPriceRefresh(t *testing.T) {
	dsn := os.Getenv("CLIRELAY_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("CLIRELAY_POSTGRES_TEST_DSN is not set")
	}
	postgrestest.LockSharedRuntimeDB(t, dsn)
	CloseDB()
	t.Cleanup(CloseDB)
	if err := InitPostgres(config.PostgresConfig{DSN: dsn, MaxOpenConns: 4, MaxIdleConns: 1}, config.RequestLogStorageConfig{}, time.UTC); err != nil {
		t.Fatalf("InitPostgres() error = %v", err)
	}
	stopRequestLogMaintenance()
	clean := func() {
		for _, statement := range []string{
			`DELETE FROM model_configs WHERE model_id LIKE 'pg-price-%'`,
			`DELETE FROM model_pricing WHERE model_id LIKE 'pg-price-%'`,
			`DELETE FROM pricing_resync_jobs`,
			`DELETE FROM model_openrouter_sync_state`,
		} {
			if _, err := getDB().Exec(statement); err != nil {
				t.Fatalf("%s: %v", statement, err)
			}
		}
		ResetOpenRouterModelListForTest()
	}
	clean()
	t.Cleanup(clean)

	put := func(row ModelConfigRow) {
		t.Helper()
		row.Enabled = true
		if err := UpsertModelConfigForTenant(systemTenantID, row); err != nil {
			t.Fatalf("%s: %v", row.ModelID, err)
		}
	}
	put(ModelConfigRow{ModelID: "pg-price-moves", PricingMode: "token", InputPricePerMillion: 2, OutputPricePerMillion: 10, Source: "openrouter"})
	put(ModelConfigRow{ModelID: "pg-price-by-operator", PricingMode: "token", InputPricePerMillion: 2, OutputPricePerMillion: 10, Source: "user"})
	put(ModelConfigRow{ModelID: "pg-price-library-edit", PricingMode: "token", InputPricePerMillion: 2, OutputPricePerMillion: 10, Source: "seed"})
	if _, err := EnqueuePricingResync(systemTenantID, []string{"pg-price-library-edit"}, PricingResyncFill, PricingResyncOriginManual); err != nil {
		t.Fatalf("manual job: %v", err)
	}
	// Run the migration again over these rows, as an upgrade meets them.
	for _, migration := range postgres.RuntimeMigrations() {
		if migration.Version != "202612270003_model_price_refresh" {
			continue
		}
		for _, statement := range strings.Split(migration.SQL, ";") {
			if strings.TrimSpace(statement) == "" {
				continue
			}
			if _, err := getDB().Exec(statement); err != nil {
				t.Fatalf("migration: %v", err)
			}
		}
	}
	t.Cleanup(SetOpenRouterModelFetcherForTest(func(context.Context) ([]OpenRouterRemoteModel, error) {
		return []OpenRouterRemoteModel{
			listing("openai/pg-price-moves", "0.0000015", "0.000008"),
			listing("openai/pg-price-by-operator", "0.0000015", "0.000008"),
			listing("openai/pg-price-library-edit", "0.0000015", "0.000008"),
		}, nil
	}))
	if err := runModelPriceRefresh(context.Background(), time.Now()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if got := catalogPrice(t, systemTenantID, "pg-price-moves"); got.Input != 1.5 || got.Output != 8 || got.CacheRead != 0.2 {
		t.Errorf("listed price not taken: %+v", got)
	}
	if billed, ok := GetModelPricingForTenant(resyncTenant, "pg-price-moves"); !ok || billed.InputPricePerMillion != 1.5 {
		t.Errorf("billed price = %+v (found %v)", billed, ok)
	}
	for _, id := range []string{"pg-price-by-operator", "pg-price-library-edit"} {
		if got := catalogPrice(t, systemTenantID, id); got.Input != 2 {
			t.Errorf("%s lost the operator's price: %+v", id, got)
		}
	}
	state := GetModelPriceRefreshStateForTenant(systemTenantID)
	if !state.Enabled || state.CheckedAt == "" || len(state.Changes) == 0 || state.Changes[0].ModelID != "pg-price-moves" {
		t.Errorf("state = %+v", state)
	}
	if err := SetModelPriceRefreshEnabledForTenant(systemTenantID, false); err != nil || GetModelPriceRefreshStateForTenant(systemTenantID).Enabled {
		t.Errorf("turning it off: %v", err)
	}
}
