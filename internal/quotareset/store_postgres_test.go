package quotareset_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quotareset"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/testutil/postgrestest"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// TestPostgresFeedRoundTrip keeps the feed in the table the migration creates.
func TestPostgresFeedRoundTrip(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("CLIRELAY_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("CLIRELAY_POSTGRES_TEST_DSN is not set")
	}
	postgrestest.LockSharedRuntimeDB(t, dsn)
	usage.CloseDB()
	t.Cleanup(usage.CloseDB)
	if err := usage.InitPostgres(config.PostgresConfig{DSN: dsn, MaxOpenConns: 4, MaxIdleConns: 1}, config.RequestLogStorageConfig{}, time.UTC); err != nil {
		t.Fatalf("InitPostgres: %v", err)
	}
	ctx, store := context.Background(), quotareset.Store{DB: usage.RuntimeDB}
	forget := func() { _, _ = usage.RuntimeDB().Exec(`DELETE FROM quota_reset_feed`) }
	forget()
	t.Cleanup(forget)

	if _, ok, err := store.Load(ctx); ok || err != nil {
		t.Fatalf("before the first reading: %v, %v", ok, err)
	}
	checked := time.Now().UTC().Truncate(time.Second)
	for _, title := range []string{"first", "second"} {
		feed := quotareset.Feed{CheckedAt: checked, Page: quotareset.Page{Events: []quotareset.Event{{ID: "e", Title: quotareset.Text{EN: title}}}}}
		if err := store.Save(ctx, feed); err != nil {
			t.Fatal(err)
		}
		got, ok, err := store.Load(ctx)
		if err != nil || !ok || len(got.Events) != 1 || got.Events[0].Title.EN != title || !got.CheckedAt.Equal(checked) {
			t.Fatalf("feed = %+v, %v, %v", got, ok, err)
		}
	}
}
