package announcement_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/announcement"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/testutil/postgrestest"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// TestPostgresStore walks announcements through the table the migration creates.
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
	ctx, store := context.Background(), announcement.Store{DB: usage.RuntimeDB}
	const tenant, other = "00000000-0000-0000-0000-000000000001", "00000000-0000-0000-0000-0000000000ff"
	forget := func() { _, _ = usage.RuntimeDB().Exec(`DELETE FROM announcements WHERE tenant_id = ?`, tenant) }
	forget()
	t.Cleanup(forget)

	now := time.Now().UTC().Truncate(time.Second)
	hour := func(n int) *time.Time { at := now.Add(time.Duration(n) * time.Hour); return &at }
	alice, key := uuid.NewString(), uuid.NewString()
	create := func(draft announcement.Draft) announcement.Announcement {
		t.Helper()
		item, err := store.Create(ctx, tenant, "ops", draft, now)
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	all := create(announcement.Draft{Title: "Hello", Body: "to all", Audience: announcement.Everyone})
	create(announcement.Draft{Body: "to alice", Audience: announcement.Selected, AccountIDs: []string{alice}, Level: announcement.Important})
	create(announcement.Draft{Body: "to a key", Audience: announcement.Selected, KeyIDs: []string{key}, EndsAt: hour(2)})
	create(announcement.Draft{Body: "tomorrow", Audience: announcement.Accounts, StartsAt: hour(24)})

	reads := func(step, tenantID string, reader announcement.Reader, at time.Time, want ...string) {
		t.Helper()
		items, err := store.LiveFor(ctx, tenantID, reader, at)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, item := range items {
			got = append(got, item.Body)
		}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("%s: %q, want %q", step, got, want)
		}
	}
	reads("alice", tenant, announcement.Reader{AccountID: alice}, now, "to alice", "to all")
	reads("alice tomorrow", tenant, announcement.Reader{AccountID: alice}, *hour(25), "to alice", "tomorrow", "to all")
	reads("the key", tenant, announcement.Reader{KeyID: key}, now, "to all", "to a key")
	reads("the key once it is over", tenant, announcement.Reader{KeyID: key}, *hour(2), "to all")
	reads("another tenant", other, announcement.Reader{AccountID: alice}, now)

	got, err := store.Get(ctx, tenant, all.ID)
	if err != nil || got.Title != "Hello" || got.CreatedBy != "ops" || !got.StartsAt.Equal(now) || got.EndsAt != nil || got.Version != 1 {
		t.Fatalf("read back %+v, %v", got, err)
	}
	edited, err := store.Update(ctx, tenant, all.ID, "boss", announcement.Draft{Body: "to all of you", Audience: announcement.Everyone, Version: 1}, *hour(1))
	if err != nil || edited.Version != 2 || edited.UpdatedBy != "boss" || edited.CreatedBy != "ops" || !edited.RevisedAt.Equal(*hour(1)) {
		t.Fatalf("edited %+v, %v", edited, err)
	}
	if _, err := store.Update(ctx, tenant, all.ID, "late", announcement.Draft{Body: "x", Audience: announcement.Everyone, Version: 1}, *hour(1)); !errors.Is(err, announcement.ErrChanged) {
		t.Fatalf("an edit of an old version: %v", err)
	}
	down, err := store.TakeDown(ctx, tenant, all.ID, "boss", *hour(1))
	if err != nil || down.StatusAt(*hour(1)) != announcement.Over {
		t.Fatalf("taken down %+v, %v", down, err)
	}
	if again, err := store.TakeDown(ctx, tenant, all.ID, "boss", *hour(3)); err != nil || !again.EndsAt.Equal(*hour(1)) || again.Version != down.Version {
		t.Fatalf("taken down twice %+v, %v", again, err)
	}
	reads("alice after that", tenant, announcement.Reader{AccountID: alice}, *hour(1), "to alice")

	items, err := store.List(ctx, tenant)
	if err != nil || len(items) != 4 || items[0].Body != "tomorrow" {
		t.Fatalf("list %+v, %v", items, err)
	}
	for _, id := range []string{all.ID, uuid.NewString(), "nope"} {
		if err := store.Delete(ctx, other, id); !errors.Is(err, announcement.ErrNotFound) {
			t.Fatalf("delete %s of another tenant: %v", id, err)
		}
	}
	if err := store.Delete(ctx, tenant, all.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, tenant, all.ID); !errors.Is(err, announcement.ErrNotFound) {
		t.Fatalf("after deleting it: %v", err)
	}
}
