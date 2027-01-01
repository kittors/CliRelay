package signup

import (
	"context"
	"errors"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
)

// The portal's plain address names no tenant; whose accounts it opens is the
// platform's choice, and the system tenant's without one.
func TestHome(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		ctx := context.Background()
		if _, err := f.db.Exec(`INSERT INTO tenants (id, slug, name, type, status) VALUES (?, 'system', 'System', 'system', 'active') ON CONFLICT DO NOTHING`, identity.SystemTenantID); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.svc.SetHome(ctx, identity.SystemTenantID, true) })
		leadsTo := func(step, want string) {
			t.Helper()
			if got, err := f.svc.Tenant(ctx, ""); err != nil || got != want {
				t.Fatalf("%s: the plain address leads to %q, %v; want %q", step, got, err, want)
			}
		}
		set := func(tenant string, here bool) {
			t.Helper()
			if err := f.svc.SetHome(ctx, tenant, here); err != nil {
				t.Fatalf("SetHome(%q, %v): %v", tenant, here, err)
			}
		}
		other, otherSlug := f.newTenant()

		leadsTo("out of the box", identity.SystemTenantID)
		set(f.tenant, true)
		leadsTo("chosen", f.tenant)
		if home, err := f.svc.Home(ctx); err != nil || home.Name != f.slug {
			t.Fatalf("Home = %+v, %v", home, err)
		}
		if got, err := f.svc.Tenant(ctx, otherSlug); err != nil || got != other {
			t.Fatalf("an address that names a tenant leads to %q, %v", got, err)
		}
		set(other, false)
		leadsTo("handed back by a tenant that does not have it", f.tenant)
		set(other, true)
		leadsTo("moved on", other)
		set(other, false)
		leadsTo("handed back", identity.SystemTenantID)

		set(f.tenant, true)
		if _, err := f.db.Exec(`UPDATE tenants SET status = 'suspended' WHERE id = ?`, f.tenant); err != nil {
			t.Fatal(err)
		}
		leadsTo("the chosen tenant was suspended", identity.SystemTenantID)
		if err := f.svc.SetHome(ctx, f.tenant, true); !errors.Is(err, ErrClosed) {
			t.Fatalf("a suspended tenant as the home = %v", err)
		}
	})
}
