package tutorial_test

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/testutil/postgrestest"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/tutorial"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// TestPostgresStore walks tutorials and their pictures through the tables the
// migration creates.
func TestPostgresStore(t *testing.T) {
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
	ctx, store := t.Context(), tutorial.Store{DB: usage.RuntimeDB}
	const tenant, other = "00000000-0000-0000-0000-000000000001", "00000000-0000-0000-0000-0000000000ff"
	forget := func() {
		_, _ = usage.RuntimeDB().Exec(`DELETE FROM tutorials WHERE tenant_id = ?`, tenant)
		_, _ = usage.RuntimeDB().Exec(`DELETE FROM tutorial_images WHERE tenant_id = ?`, tenant)
	}
	forget()
	t.Cleanup(forget)

	now := time.Now()
	png := append([]byte("\x89PNG\x0D\x0A\x1A\x0A"), bytes.Repeat([]byte{0, 255, 39}, 5000)...)
	shown, err := store.AddImage(ctx, tenant, "ops", png, now.Add(-72*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	// Nothing shows this one, and it is old enough to go.
	unused, err := store.AddImage(ctx, tenant, "ops", png, now.Add(-72*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	made, err := store.Create(ctx, tenant, "ops", tutorial.Draft{Title: "Setup", Body: "![x](image:" + shown.ID + ")", BasedOn: "builtin:codex"}, now)
	if err != nil {
		t.Fatal(err)
	}
	recent, err := store.AddImage(ctx, tenant, "ops", png, now)
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		id   string
		want error
	}{"in a tutorial": {shown.ID, nil}, "in none, days old": {unused.ID, tutorial.ErrNotFound}, "just sent": {recent.ID, nil}, "no id": {"x' OR 1=1", tutorial.ErrNotFound}} {
		if image, err := store.ReadImage(ctx, test.id); !errors.Is(err, test.want) || (err == nil && (!bytes.Equal(image.Bytes, png) || image.Type != "image/png")) {
			t.Errorf("a picture %s: %q %v", name, image.Type, err)
		}
	}

	edited, err := store.Update(ctx, tenant, made.ID, "ann", tutorial.Draft{Title: "Setup", Body: "without it", Version: made.Version}, now)
	if err != nil || edited.Version != 2 || edited.UpdatedBy != "ann" || edited.CreatedBy != "ops" || edited.BasedOn != "builtin:codex" {
		t.Fatalf("%+v %v", edited, err)
	}
	if _, err := store.ReadImage(ctx, shown.ID); !errors.Is(err, tutorial.ErrNotFound) {
		t.Errorf("a picture taken out of its tutorial: %v", err)
	}
	if _, err := store.Update(ctx, tenant, made.ID, "bo", tutorial.Draft{Title: "Late", Body: "x", Version: made.Version}, now); !errors.Is(err, tutorial.ErrChanged) {
		t.Errorf("an edit of what was changed since: %v", err)
	}
	if _, err := store.Get(ctx, other, made.ID); !errors.Is(err, tutorial.ErrNotFound) {
		t.Errorf("another tenant's: %v", err)
	}
	if err := store.Delete(ctx, tenant, made.ID, now); err != nil {
		t.Fatal(err)
	}
	if items, err := store.List(ctx, tenant); err != nil || len(items) != 0 {
		t.Fatalf("%v %v", items, err)
	}
}
