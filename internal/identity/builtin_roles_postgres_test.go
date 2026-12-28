package identity

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	postgresstore "github.com/router-for-me/CLIProxyAPI/v6/internal/storage/postgres"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/testutil/postgrestest"
)

type rolesFixture struct {
	*Service
	db       *sql.DB
	platform Principal
	tenant   Tenant
	admin    Principal
}

const rolesFixturePassword = "Tenant-Password-123!"

func newRolesFixture(t *testing.T) *rolesFixture {
	t.Helper()
	dsn := os.Getenv("CLIRELAY_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("CLIRELAY_POSTGRES_TEST_DSN is not set")
	}
	postgrestest.LockSharedRuntimeDB(t, dsn)
	ctx := context.Background()
	db, err := postgresstore.OpenRuntimeDB(ctx, config.PostgresConfig{DSN: dsn, MaxOpenConns: 4, MaxIdleConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err = db.Exec(`TRUNCATE audit_logs,user_sessions,user_roles,role_permissions,menus,users,roles,permissions,tenants CASCADE`); err != nil {
		t.Fatal(err)
	}
	f := &rolesFixture{Service: NewService(db), db: db}
	f.bootstrap(t)
	f.platform = f.login(t, "admin", sessionTestPassword)
	f.tenant, _, err = f.CreateTenant(ctx, f.platform, CreateTenantInput{
		Name: "Roles Tenant", ExpiresAt: time.Now().Add(time.Hour),
		AdminUsername: "roles-admin", AdminDisplayName: "Roles Admin", AdminPassword: rolesFixturePassword,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.admin = f.login(t, "roles-admin", rolesFixturePassword)
	return f
}

func (f *rolesFixture) bootstrap(t *testing.T) {
	t.Helper()
	if err := f.Bootstrap(context.Background(), sessionTestPassword); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
}

func (f *rolesFixture) login(t *testing.T, username, password string) Principal {
	t.Helper()
	result, err := f.Login(context.Background(), username, password, false, "test")
	if err != nil {
		t.Fatalf("login %s: %v", username, err)
	}
	principal, err := f.Authenticate(context.Background(), result.AccessToken, "")
	if err != nil {
		t.Fatalf("authenticate %s: %v", username, err)
	}
	return principal
}

func (f *rolesFixture) role(t *testing.T, tenantID, code string) Role {
	t.Helper()
	roles, err := f.ListRoles(context.Background(), tenantID)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range roles {
		if role.Code == code {
			return role
		}
	}
	t.Fatalf("tenant %s has no role %s", tenantID, code)
	return Role{}
}

func (f *rolesFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.db.Exec(query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func samePermissions(got, want []string) bool {
	got, want = slices.Clone(got), slices.Clone(want)
	slices.Sort(got)
	slices.Sort(want)
	return slices.Equal(got, want)
}

func TestPostgresBuiltinRolesReachEveryTenant(t *testing.T) {
	f := newRolesFixture(t)
	for _, want := range BuiltinTenantRoles {
		for _, tenantID := range []string{SystemTenantID, f.tenant.ID} {
			got := f.role(t, tenantID, want.Code)
			if !got.SystemProtected || !samePermissions(got.Permissions, want.Permissions) {
				t.Errorf("role %s of tenant %s = protected %v %v, want protected %v", want.Code, tenantID, got.SystemProtected, got.Permissions, want.Permissions)
			}
		}
	}

	// A tenant from before the roles existed, whose admin already made a role of
	// one of their names, and a role that drifted from this build's definition.
	f.exec(t, `DELETE FROM roles WHERE tenant_id = ? AND code = ?`, f.tenant.ID, RoleTenantFinance)
	f.exec(t, `INSERT INTO roles (id, tenant_id, code, name, description, scope, system_protected) VALUES ('11111111-1111-4111-8111-111111111111', ?, 'custom_finance', 'Finance', '', 'tenant', false)`, f.tenant.ID)
	viewer := f.role(t, f.tenant.ID, RoleTenantViewer)
	f.exec(t, `DELETE FROM role_permissions WHERE role_id = ? AND permission_code = 'dashboard.read'`, viewer.ID)
	f.exec(t, `INSERT INTO role_permissions (role_id, permission_code) VALUES (?, 'providers.write')`, viewer.ID)
	f.bootstrap(t)
	if got := f.role(t, f.tenant.ID, RoleTenantFinance); got.Name != "Finance (tenant_finance)" {
		t.Errorf("name next to a taken one = %q", got.Name)
	}
	if got := f.role(t, f.tenant.ID, RoleTenantViewer); got.ID != viewer.ID || !slices.Contains(got.Permissions, "dashboard.read") || slices.Contains(got.Permissions, "providers.write") {
		t.Errorf("viewer after a restart = %v", got.Permissions)
	}

	// Its people are the tenant's to choose, its permissions are not.
	ctx := context.Background()
	operator := f.role(t, f.tenant.ID, RoleTenantOperator)
	member, _, err := f.CreateUser(ctx, f.admin, f.tenant.ID, "operator-user", "Operator", rolesFixturePassword, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.ReplaceRoleUsers(ctx, f.admin, f.tenant.ID, operator.ID, []string{member.ID}, operator.Version); err != nil {
		t.Fatalf("give a ready-made role to somebody: %v", err)
	}
	if _, err = f.ReplaceRolePermissions(ctx, f.admin, f.tenant.ID, operator.ID, []string{"dashboard.read"}, f.role(t, f.tenant.ID, RoleTenantOperator).Version); !errors.Is(err, ErrProtectedResource) {
		t.Errorf("edit a ready-made role: err=%v, want ErrProtectedResource", err)
	}
	if err = f.DeleteRole(ctx, f.admin, f.tenant.ID, operator.ID); !errors.Is(err, ErrProtectedResource) {
		t.Errorf("delete a ready-made role: err=%v, want ErrProtectedResource", err)
	}

	principal := f.login(t, "operator-user", rolesFixturePassword)
	if principal.PermissionVersion != PermissionVersion {
		t.Errorf("permission version = %d, want %d", principal.PermissionVersion, PermissionVersion)
	}
	if !principal.Has("end_users.write") || principal.Has("auth_files.export") || principal.Has("billing.read") {
		t.Errorf("operator permissions = %v", principal.PermissionList)
	}
	if !containsMenu(principal.Menus, "access.end-users") || containsMenu(principal.Menus, "access.billing") || containsMenu(principal.Menus, "access.ai-accounts") {
		t.Errorf("operator menus = %+v", principal.Menus)
	}
	// A page the operator may open must not leave an empty group behind.
	if !containsMenu(principal.Menus, "group.portal") || containsMenu(principal.Menus, "group.access") {
		t.Errorf("operator menu groups = %+v", principal.Menus)
	}
}

func TestPostgresSplitPermissionsAreGrantedOnce(t *testing.T) {
	f := newRolesFixture(t)
	ctx := context.Background()
	role, err := f.CreateRole(ctx, f.admin, f.tenant.ID, "Old style", "", []string{"auth_files.read", "auth_files.write", "tenant_settings.read"})
	if err != nil {
		t.Fatal(err)
	}
	reader, err := f.CreateRole(ctx, f.admin, f.tenant.ID, "Reader", "", []string{"auth_files.read", "api_keys.read"})
	if err != nil {
		t.Fatal(err)
	}

	// The database as an earlier version left it.
	for _, split := range permissionSplits {
		f.exec(t, `DELETE FROM role_permissions WHERE permission_code = ?`, split.New)
		f.exec(t, `UPDATE menus SET permission_code = NULL WHERE permission_code = ?`, split.New)
		f.exec(t, `DELETE FROM permissions WHERE code = ?`, split.New)
	}
	for _, code := range retiredPermissionCodes {
		f.exec(t, `INSERT INTO permissions (code, name, scope, resource, action) VALUES (?, 'old', 'tenant', 'old', 'read')`, code)
	}
	f.exec(t, `INSERT INTO role_permissions (role_id, permission_code) VALUES (?, 'tenant.profile.read')`, role.ID)

	f.bootstrap(t)
	// Nobody loses what they could do: whoever could write accounts could also
	// download them, and reading the settings included the billing pages.
	if got, want := f.role(t, f.tenant.ID, role.Code).Permissions, []string{"auth_files.read", "auth_files.write", "auth_files.export", "tenant_settings.read", "billing.read"}; !samePermissions(got, want) {
		t.Errorf("after the upgrade = %v, want %v", got, want)
	}
	// Seeing a list never meant to include the credentials in it.
	if got, want := f.role(t, f.tenant.ID, reader.Code).Permissions, []string{"auth_files.read", "api_keys.read", "end_users.read"}; !samePermissions(got, want) {
		t.Errorf("reader after the upgrade = %v, want %v", got, want)
	}
	if admin := f.role(t, f.tenant.ID, RoleTenantAdmin); !slices.Contains(admin.Permissions, "auth_files.export") || !slices.Contains(admin.Permissions, "billing.write") {
		t.Errorf("the tenant admin lacks a new permission: %v", admin.Permissions)
	}
	var retired int
	if err = f.db.QueryRow(`SELECT count(*) FROM permissions WHERE code IN ('platform.users.read','platform.roles.read','tenant.profile.read')`).Scan(&retired); err != nil || retired != 0 {
		t.Errorf("retired permissions left = %d, err=%v", retired, err)
	}

	// Taken away by an admin, a permission stays away: it once came back at
	// every start.
	current := f.role(t, f.tenant.ID, role.Code)
	if _, err = f.ReplaceRolePermissions(ctx, f.admin, f.tenant.ID, role.ID, []string{"auth_files.read", "auth_files.write", "api_keys.read"}, current.Version); err != nil {
		t.Fatal(err)
	}
	f.bootstrap(t)
	if got, want := f.role(t, f.tenant.ID, role.Code).Permissions, []string{"auth_files.read", "auth_files.write", "api_keys.read"}; !samePermissions(got, want) {
		t.Errorf("after another restart = %v, want %v", got, want)
	}
}

func TestPostgresMenuEditsSurviveARestart(t *testing.T) {
	f := newRolesFixture(t)
	ctx := context.Background()
	menu, err := f.GetMenu(ctx, "models.plaza")
	if err != nil {
		t.Fatal(err)
	}
	input := MenuInput{
		Code: menu.Code, ParentCode: "group.portal", Type: menu.Type, Path: menu.Path, Component: menu.Component,
		LabelKey: "Model catalog", Icon: menu.Icon, PermissionCode: menu.PermissionCode, SortOrder: 7,
		Visible: false, Enabled: menu.Enabled, Version: menu.Version,
	}
	if _, err = f.UpdateMenu(ctx, f.platform, menu.Code, input); err != nil {
		t.Fatal(err)
	}
	f.bootstrap(t)
	got, err := f.GetMenu(ctx, menu.Code)
	if err != nil {
		t.Fatal(err)
	}
	if got.ParentCode != "group.portal" || got.LabelKey != "Model catalog" || got.SortOrder != 7 || got.Visible {
		t.Errorf("after a restart = %+v", got)
	}

	// The address belongs to the page: moving it would leave links dead.
	input.Path, input.Version = "/models/elsewhere", got.Version
	if _, err = f.UpdateMenu(ctx, f.platform, menu.Code, input); err == nil {
		t.Error("the path of a system menu was changed")
	}

	// Putting the values back drops the override, so later versions decide again.
	input.Path, input.ParentCode, input.LabelKey, input.SortOrder, input.Visible = menu.Path, menu.ParentCode, menu.LabelKey, menu.SortOrder, menu.Visible
	if _, err = f.UpdateMenu(ctx, f.platform, menu.Code, input); err != nil {
		t.Fatal(err)
	}
	var overrides string
	if err = f.db.QueryRow(`SELECT overrides FROM menus WHERE code = ?`, menu.Code).Scan(&overrides); err != nil || overrides != "{}" {
		t.Errorf("overrides = %q, err=%v, want {}", overrides, err)
	}

	// An override naming something that is gone is skipped, not fatal.
	f.exec(t, `UPDATE menus SET overrides = '{"parent_code":"custom.gone","permission_code":"gone.read","sort_order":3}' WHERE code = ?`, menu.Code)
	f.bootstrap(t)
	if got, err = f.GetMenu(ctx, menu.Code); err != nil || got.ParentCode != menu.ParentCode || got.PermissionCode != menu.PermissionCode || got.SortOrder != 3 {
		t.Errorf("with a stale override = %+v, err=%v", got, err)
	}
}

func TestPostgresAdministratorsAreProtected(t *testing.T) {
	f := newRolesFixture(t)
	ctx := context.Background()

	// Ready-made roles are protected like the admin role, but holding one does
	// not make somebody an administrator: the last admin still cannot leave.
	viewer := f.role(t, f.tenant.ID, RoleTenantViewer)
	other, _, err := f.CreateUser(ctx, f.admin, f.tenant.ID, "viewer-user", "Viewer", rolesFixturePassword, []string{viewer.ID})
	if err != nil {
		t.Fatal(err)
	}
	users, err := f.ListUsers(ctx, f.tenant.ID)
	if err != nil {
		t.Fatal(err)
	}
	version := func(id string) int64 {
		for _, user := range users {
			if user.ID == id {
				return user.Version
			}
		}
		t.Fatalf("user %s not listed", id)
		return 0
	}
	if _, err = f.UpdateUserStatus(ctx, f.platform, f.tenant.ID, f.admin.User.ID, "disabled", version(f.admin.User.ID)); !errors.Is(err, ErrProtectedResource) {
		t.Errorf("disable the last tenant admin: err=%v, want ErrProtectedResource", err)
	}
	if _, err = f.UpdateUserStatus(ctx, f.admin, f.tenant.ID, other.ID, "disabled", version(other.ID)); err != nil {
		t.Errorf("disable the holder of a ready-made role: %v", err)
	}

	// Somebody who may manage people in the system tenant is not thereby above a
	// platform administrator.
	manager := Principal{
		Kind: "user_session", User: User{ID: "manager", TenantID: SystemTenantID}, HomeTenant: f.platform.HomeTenant, EffectiveTenant: f.platform.HomeTenant,
		Permissions: map[string]bool{"tenant.users.update": true, "tenant.users.delete": true, "tenant.users.assign_roles": true, "tenant.users.reset_password": true},
	}
	platformRole := f.role(t, SystemTenantID, RolePlatformSuperAdmin)
	second, _, err := f.CreateUser(ctx, f.platform, SystemTenantID, "second-platform-admin", "Second", rolesFixturePassword, []string{platformRole.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.UpdateUserStatus(ctx, manager, SystemTenantID, second.ID, "disabled", second.Version); err == nil {
		t.Error("a non-platform actor disabled a platform administrator")
	}
	if err = f.DeleteUser(ctx, manager, SystemTenantID, second.ID); err == nil {
		t.Error("a non-platform actor deleted a platform administrator")
	}
	if err = f.AssignUserRoles(ctx, manager, SystemTenantID, second.ID, nil); err == nil {
		t.Error("a non-platform actor took a platform administrator's roles away")
	}
	if err = f.ResetPassword(ctx, manager, SystemTenantID, second.ID, "Reset-Password-1!"); err == nil {
		t.Error("a non-platform actor reset a platform administrator's password")
	}
}
