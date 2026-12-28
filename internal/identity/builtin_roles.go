package identity

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

const (
	RolePlatformSuperAdmin = "platform_super_admin"
	RoleTenantAdmin        = "tenant_admin"
	RoleTenantOperator     = "tenant_operator"
	RoleTenantChannels     = "tenant_channels"
	RoleTenantFinance      = "tenant_finance"
	RoleTenantViewer       = "tenant_viewer"
)

// BuiltinRole is a ready-made role every tenant gets. Its permissions are kept
// by this file: each start brings every tenant's copy in line, so a permission
// added in a later version reaches the people who hold the role. The panel does
// not let anyone edit one; it offers a copy instead.
type BuiltinRole struct {
	Code        string
	Name        string
	Description string
	Permissions []string
}

// BuiltinTenantRoles are the ready-made roles next to tenant_admin, which holds
// every tenant permission and is kept apart. The panel names them by code, so
// the names here are only what the API and an older panel show.
var BuiltinTenantRoles = []BuiltinRole{
	{
		Code:        RoleTenantOperator,
		Name:        "User Operations",
		Description: "Built-in role: portal users, their API keys and quota templates, usage and request logs.",
		Permissions: []string{
			"dashboard.read", "monitor.read", "request_logs.read",
			"end_users.read", "end_users.write",
			"api_keys.read", "api_keys.reveal", "api_keys.write",
			"api_key_profiles.read", "api_key_profiles.write",
			// What a quota template and a key choose from.
			"models.read", "routing.read",
		},
	},
	{
		Code:        RoleTenantChannels,
		Name:        "Channel Maintenance",
		Description: "Built-in role: upstream providers, AI accounts, models, routing and proxies.",
		Permissions: []string{
			"dashboard.read", "monitor.read", "request_logs.read",
			"providers.read", "providers.write", "providers.test",
			// No auth_files.export: adding and repairing accounts does not need
			// their credentials back.
			"auth_files.read", "auth_files.write", "auth_files.oauth",
			"models.read", "models.write",
			"image_generation.read", "image_generation.write", "image_generation.test",
			"video_generation.read", "video_generation.write", "video_generation.test",
			"routing.read", "routing.write",
			"proxies.read", "proxies.write", "proxies.test",
		},
	},
	{
		Code:        RoleTenantFinance,
		Name:        "Finance",
		Description: "Built-in role: plans, orders and payment settings, and what was spent.",
		Permissions: []string{
			"dashboard.read", "monitor.read",
			"billing.read", "billing.write",
			// Whom a plan or an order is for.
			"end_users.read", "api_key_profiles.read",
		},
	},
	{
		Code:        RoleTenantViewer,
		Name:        "Viewer",
		Description: "Built-in role: dashboards, usage and the request list. No changes, no credentials, no request bodies.",
		Permissions: []string{
			"dashboard.read", "monitor.read", "request_logs.read",
			"auth_files.read", "models.read",
		},
	},
}

func isBuiltinTenantRole(code string) bool {
	for _, role := range BuiltinTenantRoles {
		if role.Code == code {
			return true
		}
	}
	return false
}

// seedBuiltinRoles brings the ready-made roles of every tenant in line with
// BuiltinTenantRoles. tenantID narrows it to one tenant; empty means all.
func seedBuiltinRoles(ctx context.Context, tx *sql.Tx, tenantID string) error {
	for _, role := range BuiltinTenantRoles {
		missing, err := tenantsWithoutRole(ctx, tx, role.Code, tenantID)
		if err != nil {
			return fmt.Errorf("identity: find tenants without %s: %w", role.Code, err)
		}
		for _, tenant := range missing {
			if err = insertBuiltinRole(ctx, tx, tenant, role); err != nil {
				return fmt.Errorf("identity: seed role %s: %w", role.Code, err)
			}
		}

		scope := ` WHERE code = ? AND scope = 'tenant' AND system_protected = true`
		args := []any{role.Code}
		if tenantID != "" {
			scope += ` AND tenant_id = ?`
			args = append(args, tenantID)
		}
		held := strings.TrimSuffix(strings.Repeat("?,", len(role.Permissions)), ",")
		codes := make([]any, 0, len(role.Permissions))
		for _, code := range role.Permissions {
			codes = append(codes, code)
		}
		if _, err = tx.ExecContext(ctx,
			`DELETE FROM role_permissions WHERE role_id IN (SELECT id FROM roles`+scope+`) AND permission_code NOT IN (`+held+`)`,
			append(append([]any{}, args...), codes...)...); err != nil {
			return fmt.Errorf("identity: trim role %s: %w", role.Code, err)
		}
		if _, err = tx.ExecContext(ctx,
			`INSERT INTO role_permissions (role_id, permission_code)
			 SELECT r.id, p.code FROM (SELECT id FROM roles`+scope+`) r CROSS JOIN permissions p
			  WHERE p.scope = 'tenant' AND p.code IN (`+held+`)
			 ON CONFLICT DO NOTHING`,
			append(append([]any{}, args...), codes...)...); err != nil {
			return fmt.Errorf("identity: grant role %s: %w", role.Code, err)
		}
	}
	return nil
}

func tenantsWithoutRole(ctx context.Context, tx *sql.Tx, code, tenantID string) ([]string, error) {
	query := `SELECT id FROM tenants t WHERE NOT EXISTS (SELECT 1 FROM roles r WHERE r.tenant_id = t.id AND r.code = ?)`
	args := []any{code}
	if tenantID != "" {
		query += ` AND t.id = ?`
		args = append(args, tenantID)
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// insertBuiltinRole adds one ready-made role to one tenant. Role names are
// unique within a tenant and an admin may already have made a role of this
// name, so a taken name gets the code after it: a clash must not stop the
// server from starting.
func insertBuiltinRole(ctx context.Context, tx *sql.Tx, tenantID string, role BuiltinRole) error {
	name := role.Name
	var taken bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM roles WHERE tenant_id = ? AND name = ?)`, tenantID, name).Scan(&taken); err != nil {
		return err
	}
	if taken {
		name += " (" + role.Code + ")"
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO roles (id, tenant_id, code, name, description, scope, system_protected)
		VALUES (?, ?, ?, ?, ?, 'tenant', true)
		ON CONFLICT DO NOTHING
	`, uuid.NewString(), tenantID, role.Code, name, role.Description)
	return err
}

// missingSplitPermissions returns the split permissions the database does not
// have yet. It must run before the catalog is seeded.
func missingSplitPermissions(ctx context.Context, tx *sql.Tx) (map[string]bool, error) {
	missing := make(map[string]bool, len(permissionSplits))
	for _, split := range permissionSplits {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM permissions WHERE code = ?)`, split.New).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			missing[split.New] = true
		}
	}
	return missing, nil
}

// grantSplitPermissions gives each newly added split permission to the custom
// roles that hold the permission it came from. Protected roles are kept by
// their own seeds.
func grantSplitPermissions(ctx context.Context, tx *sql.Tx, added map[string]bool) error {
	for _, split := range permissionSplits {
		if !added[split.New] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO role_permissions (role_id, permission_code)
			SELECT rp.role_id, ?
			  FROM role_permissions rp JOIN roles r ON r.id = rp.role_id
			 WHERE rp.permission_code = ? AND r.system_protected = false
			ON CONFLICT DO NOTHING
		`, split.New, split.From); err != nil {
			return fmt.Errorf("identity: grant %s from %s: %w", split.New, split.From, err)
		}
	}
	return nil
}

// retirePermissions deletes the permissions of retiredPermissionCodes and the
// grants of them. One an admin put on a menu of their own stays: dropping it
// there would show that menu to everyone.
func retirePermissions(ctx context.Context, tx *sql.Tx) error {
	for _, code := range retiredPermissionCodes {
		if _, err := tx.ExecContext(ctx, `DELETE FROM role_permissions WHERE permission_code = ? AND NOT EXISTS (SELECT 1 FROM menus WHERE permission_code = ?)`, code, code); err != nil {
			return fmt.Errorf("identity: retire permission %s: %w", code, err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM permissions WHERE code = ? AND NOT EXISTS (SELECT 1 FROM menus WHERE permission_code = ?)`, code, code); err != nil {
			return fmt.Errorf("identity: retire permission %s: %w", code, err)
		}
	}
	return nil
}
