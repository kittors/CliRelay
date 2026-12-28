package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

func TestNormalizeUsername(t *testing.T) {
	if got := NormalizeUsername("  Admin.User  "); got != "admin.user" {
		t.Fatalf("NormalizeUsername() = %q", got)
	}
}

func TestHashPasswordPolicyAndVerification(t *testing.T) {
	if _, err := HashPassword("too-short"); err == nil {
		t.Fatal("expected short password to be rejected")
	}
	if _, err := HashPassword("alllowercase!"); err == nil {
		t.Fatal("expected password without uppercase and sufficient complexity to be rejected")
	}
	hash, err := HashPassword("Correct-Horse-1!")
	if err != nil || hash == "" {
		t.Fatalf("HashPassword() hash=%q err=%v", hash, err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte("Correct-Horse-1!")); err != nil {
		t.Fatalf("CompareHashAndPassword() err=%v", err)
	}
}

func TestCreateUserGeneratesInitialPasswordWhenBlank(t *testing.T) {
	ctx := context.Background()
	service, db := newSQLiteCreateUserTestService(t)
	principal := Principal{
		PlatformAdmin:   true,
		Kind:            "user",
		User:            User{ID: SystemUserID, TenantID: SystemTenantID},
		EffectiveTenant: Tenant{ID: SystemTenantID},
	}

	user, initialPassword, err := service.CreateUser(ctx, principal, SystemTenantID, "generated-user", "Generated User", "   ", nil)
	if err != nil {
		t.Fatalf("CreateUser() err=%v", err)
	}
	if user.ID == "" {
		t.Fatal("CreateUser() returned empty user id")
	}
	if initialPassword == "" {
		t.Fatal("CreateUser() did not return generated password")
	}
	if _, err := HashPassword(initialPassword); err != nil {
		t.Fatalf("generated password does not satisfy policy: %v", err)
	}

	var passwordHash string
	if err := db.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id = ?`, user.ID).Scan(&passwordHash); err != nil {
		t.Fatalf("query generated user hash: %v", err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(initialPassword)); err != nil {
		t.Fatalf("generated password does not verify against stored hash: %v", err)
	}
}

func TestValidateTenant(t *testing.T) {
	now := time.Now().UTC()
	active := Tenant{Type: "standard", Status: "active", ExpiresAt: ptrTime(now.Add(time.Hour))}
	if err := validateTenant(active, now); err != nil {
		t.Fatalf("active tenant rejected: %v", err)
	}
	expired := active
	expired.ExpiresAt = ptrTime(now)
	if !errors.Is(validateTenant(expired, now), ErrTenantExpired) {
		t.Fatal("expected expired tenant")
	}
	suspended := active
	suspended.Status = "suspended"
	if !errors.Is(validateTenant(suspended, now), ErrTenantSuspended) {
		t.Fatal("expected suspended tenant")
	}
	if err := validateTenant(Tenant{Type: "system", Status: "active"}, now); err != nil {
		t.Fatalf("system tenant rejected: %v", err)
	}
}

func TestRandomTokenHashesOnlyStableToken(t *testing.T) {
	token, hash, err := randomToken()
	if err != nil {
		t.Fatal(err)
	}
	if token == "" || hash == "" || token == hash {
		t.Fatalf("token/hash invalid token=%q hash=%q", token, hash)
	}
	if got := tokenHash(token); got != hash {
		t.Fatalf("tokenHash() = %q, want %q", got, hash)
	}
}

func TestEnsureActorTenantScope(t *testing.T) {
	actor := Principal{EffectiveTenant: Tenant{ID: "tenant-a"}}
	if err := ensureActorTenantScope(actor, "tenant-a"); err != nil {
		t.Fatalf("current tenant rejected: %v", err)
	}
	if err := ensureActorTenantScope(actor, "tenant-b"); !errors.Is(err, ErrTenantScope) {
		t.Fatalf("cross-tenant scope error = %v", err)
	}
	actor.PlatformAdmin = true
	if err := ensureActorTenantScope(actor, "tenant-b"); err != nil {
		t.Fatalf("platform admin tenant scope rejected: %v", err)
	}
}

func TestMenuCatalogReferencesExistingParents(t *testing.T) {
	seen := make(map[string]MenuSeed, len(MenuCatalog))
	for _, menu := range MenuCatalog {
		if menu.Code == "" {
			t.Fatalf("invalid menu code %q", menu.Code)
		}
		if _, ok := seen[menu.Code]; ok {
			t.Fatalf("duplicate menu code %q", menu.Code)
		}
		if menu.ParentCode != "" {
			// A page keeps its address when it moves to another group, so its
			// path need not sit under the group's.
			if _, ok := seen[menu.ParentCode]; !ok {
				t.Fatalf("menu %s references parent %s before it is declared", menu.Code, menu.ParentCode)
			}
		}
		if menu.Type == "directory" {
			if menu.Path == "" {
				t.Fatalf("directory %s missing path prefix", menu.Code)
			}
			if menu.Component == "" {
				t.Fatalf("directory %s missing component", menu.Code)
			}
		}
		if menu.Type == "menu" && menu.Path == "" {
			t.Fatalf("menu %s missing path", menu.Code)
		}
		seen[menu.Code] = menu
	}
	if _, ok := seen[MenuManagementCode]; !ok {
		t.Fatal("menu management entry is missing")
	}
	// System info is a top-level leaf (not under 运行观测), pinned after all groups.
	systemInfo, ok := seen["runtime.system"]
	if !ok {
		t.Fatal("runtime.system menu is missing")
	}
	if systemInfo.ParentCode != "" {
		t.Fatalf("runtime.system parent = %q, want empty top-level parent", systemInfo.ParentCode)
	}
	if systemInfo.SortOrder < seen["group.system"].SortOrder {
		t.Fatalf("runtime.system sort_order %d must be after group.system %d", systemInfo.SortOrder, seen["group.system"].SortOrder)
	}
	// Model plaza is a tenant-facing available-models surface under models group.
	plaza, ok := seen["models.plaza"]
	if !ok {
		t.Fatal("models.plaza menu is missing")
	}
	if plaza.ParentCode != "group.models" {
		t.Fatalf("models.plaza parent = %q, want group.models", plaza.ParentCode)
	}
	if plaza.Path != "/models/plaza" {
		t.Fatalf("models.plaza path = %q, want /models/plaza", plaza.Path)
	}
	if plaza.Component != "model-plaza" {
		t.Fatalf("models.plaza component = %q, want model-plaza", plaza.Component)
	}
	// A tenant role can hold the permission of every page in the tenant's menu.
	// models.plaza once asked for a platform permission, which no tenant role
	// can be given.
	if plaza.PermissionCode != "models.read" {
		t.Fatalf("models.plaza permission = %q, want models.read", plaza.PermissionCode)
	}
	// Content moderation is about what portal users send; its stable code preserves existing references.
	moderation, ok := seen[ContentModerationMenuCode]
	if !ok {
		t.Fatalf("%s menu is missing", ContentModerationMenuCode)
	}
	if moderation.ParentCode != "group.portal" {
		t.Fatalf("%s parent = %q, want group.portal", ContentModerationMenuCode, moderation.ParentCode)
	}
	if moderation.Path != "/access/content-moderation" {
		t.Fatalf("%s path = %q, want /access/content-moderation", ContentModerationMenuCode, moderation.Path)
	}
	if moderation.PermissionCode != "content_moderation.read" {
		t.Fatalf("%s permission = %q, want content_moderation.read", ContentModerationMenuCode, moderation.PermissionCode)
	}
	// seedMenus deletes the rows of retired menus; one still in the catalog would be seeded
	// and deleted on every start.
	for _, code := range retiredMenuCodes {
		if menu, ok := seen[code]; ok {
			t.Fatalf("retired menu is still in the catalog: %+v", menu)
		}
	}
}

// A page in a menu group tenants see must be reachable by some tenant role.
func TestTenantMenusAskForTenantPermissions(t *testing.T) {
	scopes := make(map[string]string, len(PermissionCatalog))
	for _, permission := range PermissionCatalog {
		scopes[permission.Code] = permission.Scope
	}
	for _, menu := range MenuCatalog {
		if menu.PermissionCode == "" {
			continue
		}
		scope, known := scopes[menu.PermissionCode]
		if !known {
			t.Errorf("menu %s asks for %q, which is not in the catalog", menu.Code, menu.PermissionCode)
		}
		switch menu.ParentCode {
		case "group.portal", "group.access", "group.models":
			if scope != "tenant" {
				t.Errorf("menu %s in %s asks for the platform permission %q", menu.Code, menu.ParentCode, menu.PermissionCode)
			}
		}
	}
}

func TestBuiltinTenantRolesHoldKnownTenantPermissions(t *testing.T) {
	scopes := make(map[string]string, len(PermissionCatalog))
	for _, permission := range PermissionCatalog {
		scopes[permission.Code] = permission.Scope
	}
	for _, role := range BuiltinTenantRoles {
		held := make(map[string]bool, len(role.Permissions))
		for _, code := range role.Permissions {
			if scopes[code] != "tenant" {
				t.Errorf("role %s holds %q, which is not a tenant permission", role.Code, code)
			}
			if held[code] {
				t.Errorf("role %s lists %q twice", role.Code, code)
			}
			held[code] = true
		}
		for _, code := range []string{"auth_files.export", "tenant.roles.update", "tenant.users.assign_roles", "tenant_settings.write"} {
			if held[code] {
				t.Errorf("role %s holds %s, which belongs to the tenant admin", role.Code, code)
			}
		}
		if role.Code == RoleTenantViewer {
			for code := range held {
				if !strings.HasSuffix(code, ".read") || code == "request_logs.content.read" {
					t.Errorf("the viewer role can do more than look: %s", code)
				}
			}
		}
	}
}

func TestListPrincipalMenusShowsUnpermissionedMenusToEveryone(t *testing.T) {
	dsn := fmt.Sprintf("file:identity_principal_menus_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Errorf("close sqlite menus db: %v", closeErr)
		}
	})
	if _, err = db.Exec(`CREATE TABLE menus (
		code TEXT PRIMARY KEY, parent_code TEXT, menu_type TEXT NOT NULL, path TEXT NOT NULL DEFAULT '',
		component TEXT NOT NULL DEFAULT '', link_url TEXT NOT NULL DEFAULT '', label_key TEXT NOT NULL,
		title TEXT NOT NULL DEFAULT '', icon TEXT NOT NULL DEFAULT '', permission_code TEXT,
		sort_order INTEGER NOT NULL DEFAULT 0, visible BOOLEAN NOT NULL DEFAULT true,
		enabled BOOLEAN NOT NULL DEFAULT true, badge_type TEXT NOT NULL DEFAULT '',
		badge_content TEXT NOT NULL DEFAULT '', hide_menu BOOLEAN NOT NULL DEFAULT false,
		system_protected BOOLEAN NOT NULL DEFAULT true, version INTEGER NOT NULL DEFAULT 1
	)`); err != nil {
		t.Fatalf("create sqlite menus schema: %v", err)
	}
	// An admin-created link without a permission code sits next to permission-gated pages.
	rows := []struct{ code, parent, menuType, path, permission string }{
		{"dashboard", "", "menu", "/dashboard", "dashboard.read"},
		{"group.system", "", "directory", "/system", ""},
		{"system.config", "group.system", "menu", "/system/config", "system.config.read"},
		{"system.handbook", "group.system", "menu", "/system/handbook", ""},
	}
	for index, row := range rows {
		var parent, permission any
		if row.parent != "" {
			parent = row.parent
		}
		if row.permission != "" {
			permission = row.permission
		}
		if _, err = db.Exec(
			`INSERT INTO menus (code,parent_code,menu_type,path,label_key,permission_code,sort_order) VALUES (?,?,?,?,?,?,?)`,
			row.code, parent, row.menuType, row.path, row.code, permission, index,
		); err != nil {
			t.Fatalf("insert menu %s: %v", row.code, err)
		}
	}

	menus, err := NewService(db).ListPrincipalMenus(context.Background(), Principal{Permissions: map[string]bool{}})
	if err != nil {
		t.Fatalf("ListPrincipalMenus: %v", err)
	}
	got := make([]string, 0, len(menus))
	for _, menu := range menus {
		got = append(got, menu.Code)
	}
	// The unpermissioned leaf is visible to a principal without permissions, and so is the
	// directory around it; permission-gated pages are not.
	if strings.Join(got, ",") != "group.system,system.handbook" {
		t.Fatalf("menus for a principal without permissions = %v, want [group.system system.handbook]", got)
	}
}

func TestGeneratedIdentifier(t *testing.T) {
	first := generatedIdentifier("tenant-")
	second := generatedIdentifier("tenant-")
	if !strings.HasPrefix(first, "tenant-") || len(first) != len("tenant-")+32 || first == second {
		t.Fatalf("generated identifiers first=%q second=%q", first, second)
	}
}

func TestSystemLogsDeletePermissionCatalog(t *testing.T) {
	var found *PermissionSeed
	for i := range PermissionCatalog {
		if PermissionCatalog[i].Code == "system.logs.delete" {
			found = &PermissionCatalog[i]
			break
		}
	}
	if found == nil {
		t.Fatal("system.logs.delete missing from PermissionCatalog")
	}
	if found.Scope != "platform" || found.Resource != "system_logs" || found.Action != "delete" || !found.Sensitive {
		t.Fatalf("system.logs.delete seed = %+v, want platform/system_logs/delete/sensitive", *found)
	}
}

func TestMenuCodeForPermission(t *testing.T) {
	menuCodes := make(map[string]bool, len(MenuCatalog))
	for _, menu := range MenuCatalog {
		menuCodes[menu.Code] = true
	}
	tests := map[string]string{
		"tenant.users.update":     "governance.users",
		"request_logs.delete":     "runtime.request-logs",
		"system.logs.delete":      "runtime.logs",
		"platform.menus.update":   MenuManagementCode,
		"content_moderation.read": ContentModerationMenuCode,
		"proxies.test":            "models.proxies",
	}
	for _, permission := range PermissionCatalog {
		got := menuCodeForPermission(permission)
		if got == "" {
			t.Errorf("permission %s has no menu mapping", permission.Code)
		} else if !menuCodes[got] {
			t.Errorf("permission %s references unknown menu %s", permission.Code, got)
		}
		want, ok := tests[permission.Code]
		if !ok {
			continue
		}
		if got != want {
			t.Errorf("menuCodeForPermission(%s)=%q want %q", permission.Code, got, want)
		}
		delete(tests, permission.Code)
	}
	if len(tests) != 0 {
		t.Fatalf("permissions missing from catalog: %v", tests)
	}
}

func TestResetPasswordProtectsSystemUserAndSelf(t *testing.T) {
	service := NewService(nil)
	actor := Principal{
		PlatformAdmin:   false,
		User:            User{ID: "operator-1", TenantID: SystemTenantID},
		EffectiveTenant: Tenant{ID: SystemTenantID},
		Permissions:     map[string]bool{"tenant.users.reset_password": true},
	}
	if err := service.ResetPassword(context.Background(), actor, SystemTenantID, SystemUserID, "Valid-Pass-1!"); !errors.Is(err, ErrProtectedResource) {
		t.Fatalf("ResetPassword(SystemUserID) err=%v, want ErrProtectedResource", err)
	}
	if err := service.ResetPassword(context.Background(), actor, SystemTenantID, actor.User.ID, "Valid-Pass-1!"); !errors.Is(err, ErrProtectedResource) {
		t.Fatalf("ResetPassword(self) err=%v, want ErrProtectedResource", err)
	}
}

func newSQLiteCreateUserTestService(t *testing.T) (*Service, *sql.DB) {
	t.Helper()
	dsn := fmt.Sprintf("file:identity_create_user_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(4)
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Errorf("close sqlite identity db: %v", closeErr)
		}
	})
	for _, statement := range []string{
		`CREATE TABLE users (
			id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, username TEXT NOT NULL, username_normalized TEXT NOT NULL,
			display_name TEXT NOT NULL, password_hash TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active',
			must_change_password BOOLEAN NOT NULL DEFAULT false, last_login_at TIMESTAMP NULL,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			version INTEGER NOT NULL DEFAULT 1, created_by TEXT
		)`,
		`CREATE TABLE roles (id TEXT PRIMARY KEY, code TEXT NOT NULL, name TEXT NOT NULL)`,
		`CREATE TABLE user_roles (user_id TEXT NOT NULL, role_id TEXT NOT NULL, created_by TEXT)`,
	} {
		if _, err = db.Exec(statement); err != nil {
			t.Fatalf("create sqlite identity schema: %v", err)
		}
	}
	return NewService(db), db
}

func ptrTime(value time.Time) *time.Time { return &value }
