package identity

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

func ensureRolesDelegable(ctx context.Context, tx *sql.Tx, actor Principal, tenantID string, roleIDs []string) error {
	seen := make(map[string]struct{}, len(roleIDs))
	for _, roleID := range roleIDs {
		roleID = strings.TrimSpace(roleID)
		if roleID == "" {
			return fmt.Errorf("%w: role id is required", ErrValidation)
		}
		if _, ok := seen[roleID]; ok {
			continue
		}
		seen[roleID] = struct{}{}

		var roleTenant string
		if err := tx.QueryRowContext(ctx, `SELECT tenant_id FROM roles WHERE id = ?`, roleID).Scan(&roleTenant); err != nil {
			return err
		}
		if roleTenant != tenantID {
			return ErrTenantScope
		}
		if actor.PlatformAdmin {
			continue
		}

		rows, err := tx.QueryContext(ctx, `SELECT permission_code FROM role_permissions WHERE role_id = ?`, roleID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var permission string
			if err = rows.Scan(&permission); err != nil {
				_ = rows.Close()
				return err
			}
			if !actor.Has(permission) {
				_ = rows.Close()
				return ErrPermissionDenied
			}
		}
		if err = rows.Close(); err != nil {
			return err
		}
		if err = rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) ListRoles(ctx context.Context, tenantID string) ([]Role, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, r.tenant_id, r.code, r.name, r.description, r.scope, r.system_protected, r.version, p.code FROM roles r LEFT JOIN role_permissions rp ON rp.role_id = r.id LEFT JOIN permissions p ON p.code = rp.permission_code WHERE r.tenant_id = ? ORDER BY r.name, p.code`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := map[string]*Role{}
	var order []string
	for rows.Next() {
		var role Role
		var perm sql.NullString
		if err = rows.Scan(&role.ID, &role.TenantID, &role.Code, &role.Name, &role.Description, &role.Scope, &role.SystemProtected, &role.Version, &perm); err != nil {
			return nil, err
		}
		stored := byID[role.ID]
		if stored == nil {
			role.Permissions = []string{}
			byID[role.ID] = &role
			order = append(order, role.ID)
			stored = &role
		}
		if perm.Valid {
			stored.Permissions = append(stored.Permissions, perm.String)
		}
	}
	roles := make([]Role, 0, len(order))
	for _, id := range order {
		roles = append(roles, *byID[id])
	}
	return roles, rows.Err()
}

func (s *Service) ListPermissions(ctx context.Context) ([]PermissionSeed, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT code, name, scope, resource, action, sensitive FROM permissions ORDER BY sort_order, code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []PermissionSeed
	for rows.Next() {
		var item PermissionSeed
		if err = rows.Scan(&item.Code, &item.Name, &item.Scope, &item.Resource, &item.Action, &item.Sensitive); err != nil {
			return nil, err
		}
		item.MenuCode = menuCodeForPermission(item)
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Service) CreateRole(ctx context.Context, actor Principal, tenantID, name, description string, permissions []string) (Role, error) {
	if !actor.Has("tenant.roles.create") && !actor.Has("platform.roles.manage") {
		return Role{}, ErrPermissionDenied
	}
	if err := ensureActorTenantScope(actor, tenantID); err != nil {
		return Role{}, err
	}
	code := generatedIdentifier("role_")
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	if !validIdentifier(code, 64, false) || name == "" || len(name) > 128 || len(description) > 1000 {
		return Role{}, fmt.Errorf("%w: invalid role input", ErrValidation)
	}
	roleID := uuid.NewString()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Role{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, `INSERT INTO roles (id,tenant_id,code,name,description,scope) VALUES (?,?,?,?,?,'tenant')`, roleID, tenantID, code, name, description); err != nil {
		return Role{}, err
	}
	for _, permission := range permissions {
		var scope string
		if err = tx.QueryRowContext(ctx, `SELECT scope FROM permissions WHERE code=?`, permission).Scan(&scope); err != nil {
			return Role{}, err
		}
		if scope != "tenant" {
			return Role{}, ErrPermissionDenied
		}
		if !actor.Has(permission) && !actor.PlatformAdmin {
			return Role{}, ErrPermissionDenied
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO role_permissions(role_id,permission_code,created_by)VALUES(?,?,?)`, roleID, permission, actor.User.ID); err != nil {
			return Role{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return Role{}, err
	}
	s.RecordAudit(ctx, AuditEvent{TenantID: tenantID, ActorKind: actor.Kind, ActorUserID: actor.User.ID, ActorSessionID: actor.SessionID, Action: "role.create", ResourceType: "role", ResourceID: roleID, Result: "success"})
	roles, err := s.ListRoles(ctx, tenantID)
	if err != nil {
		return Role{}, err
	}
	for _, role := range roles {
		if role.ID == roleID {
			return role, nil
		}
	}
	return Role{}, sql.ErrNoRows
}

func (s *Service) ReplaceRolePermissions(ctx context.Context, actor Principal, tenantID, roleID string, permissions []string, version int64) (Role, error) {
	if !actor.Has("tenant.roles.update") && !actor.Has("platform.roles.manage") {
		return Role{}, ErrPermissionDenied
	}
	if err := ensureActorTenantScope(actor, tenantID); err != nil {
		return Role{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Role{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var protected bool
	var currentVersion int64
	if err = tx.QueryRowContext(ctx, `SELECT system_protected,version FROM roles WHERE id=? AND tenant_id=? FOR UPDATE`, roleID, tenantID).Scan(&protected, &currentVersion); err != nil {
		return Role{}, err
	}
	if protected {
		return Role{}, ErrProtectedResource
	}
	if currentVersion != version {
		return Role{}, ErrVersionConflict
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM role_permissions WHERE role_id=?`, roleID); err != nil {
		return Role{}, err
	}
	for _, permission := range permissions {
		var scope string
		if err = tx.QueryRowContext(ctx, `SELECT scope FROM permissions WHERE code=?`, permission).Scan(&scope); err != nil {
			return Role{}, err
		}
		if scope != "tenant" || (!actor.Has(permission) && !actor.PlatformAdmin) {
			return Role{}, ErrPermissionDenied
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO role_permissions(role_id,permission_code,created_by)VALUES(?,?,?)`, roleID, permission, actor.User.ID); err != nil {
			return Role{}, err
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE roles SET updated_at=now(),version=version+1 WHERE id=?`, roleID); err != nil {
		return Role{}, err
	}
	if err = tx.Commit(); err != nil {
		return Role{}, err
	}
	s.RecordAudit(ctx, AuditEvent{TenantID: tenantID, ActorKind: actor.Kind, ActorUserID: actor.User.ID, ActorSessionID: actor.SessionID, Action: "role.permissions.replace", ResourceType: "role", ResourceID: roleID, Result: "success"})
	roles, err := s.ListRoles(ctx, tenantID)
	if err != nil {
		return Role{}, err
	}
	for _, role := range roles {
		if role.ID == roleID {
			return role, nil
		}
	}
	return Role{}, sql.ErrNoRows
}

func (s *Service) AssignUserRoles(ctx context.Context, actor Principal, tenantID, userID string, roleIDs []string) error {
	if !actor.Has("tenant.users.assign_roles") && !actor.Has("platform.users.manage") {
		return ErrPermissionDenied
	}
	if userID == SystemUserID {
		return ErrProtectedResource
	}
	if err := ensureActorTenantScope(actor, tenantID); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = ensureNotTenantAdmin(ctx, tx, tenantID, userID); err != nil {
		return err
	}
	if err = ensureMayManageUser(ctx, tx, actor, userID); err != nil {
		return err
	}
	if err = ensureRolesDelegable(ctx, tx, actor, tenantID, roleIDs); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM user_roles WHERE user_id=?`, userID); err != nil {
		return err
	}
	for _, roleID := range roleIDs {
		if _, err = tx.ExecContext(ctx, `INSERT INTO user_roles(user_id,role_id,created_by)VALUES(?,?,?)`, userID, roleID, actor.User.ID); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE users SET updated_at=now(),version=version+1 WHERE id=?`, userID); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.RecordAudit(ctx, AuditEvent{TenantID: tenantID, ActorKind: actor.Kind, ActorUserID: actor.User.ID, ActorSessionID: actor.SessionID, Action: "user.roles.replace", ResourceType: "user", ResourceID: userID, Result: "success"})
	return nil
}

func (s *Service) ReplaceRoleUsers(ctx context.Context, actor Principal, tenantID, roleID string, userIDs []string, version int64) error {
	canManage := actor.Has("platform.users.manage") || (actor.Has("tenant.users.assign_roles") && actor.Has("tenant.roles.update"))
	if !canManage {
		return ErrPermissionDenied
	}
	if err := ensureActorTenantScope(actor, tenantID); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var roleTenant, roleCode string
	var protected bool
	var currentVersion int64
	if err = tx.QueryRowContext(ctx, `SELECT tenant_id,code,system_protected,version FROM roles WHERE id=? FOR UPDATE`, roleID).Scan(&roleTenant, &roleCode, &protected, &currentVersion); err != nil {
		return err
	}
	if roleTenant != tenantID {
		return ErrTenantScope
	}
	if currentVersion != version {
		return ErrVersionConflict
	}
	// Who holds a ready-made role is the tenant's to decide; only the
	// administrator roles keep their members out of this bulk edit.
	if protected && !isBuiltinTenantRole(roleCode) {
		return ErrProtectedResource
	}
	if err = ensureRolesDelegable(ctx, tx, actor, tenantID, []string{roleID}); err != nil {
		return err
	}

	selected := make(map[string]struct{}, len(userIDs))
	for _, userID := range userIDs {
		userID = strings.TrimSpace(userID)
		if userID == "" {
			return fmt.Errorf("%w: user id is required", ErrValidation)
		}
		if userID == SystemUserID {
			return ErrProtectedResource
		}
		if _, exists := selected[userID]; exists {
			continue
		}
		var userTenant string
		if err = tx.QueryRowContext(ctx, `SELECT tenant_id FROM users WHERE id=?`, userID).Scan(&userTenant); err != nil {
			return err
		}
		if userTenant != tenantID {
			return ErrTenantScope
		}
		selected[userID] = struct{}{}
	}

	current := make(map[string]struct{})
	affected := make(map[string]struct{}, len(selected))
	rows, err := tx.QueryContext(ctx, `SELECT user_id FROM user_roles WHERE role_id=?`, roleID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var userID string
		if err = rows.Scan(&userID); err != nil {
			_ = rows.Close()
			return err
		}
		current[userID] = struct{}{}
		affected[userID] = struct{}{}
	}
	if err = rows.Close(); err != nil {
		return err
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for userID := range current {
		if _, remainsAssigned := selected[userID]; remainsAssigned {
			continue
		}
		if err = ensureNotTenantAdmin(ctx, tx, tenantID, userID); err != nil {
			return err
		}
	}
	for userID := range selected {
		affected[userID] = struct{}{}
		if _, alreadyAssigned := current[userID]; alreadyAssigned {
			continue
		}
		if err = ensureNotTenantAdmin(ctx, tx, tenantID, userID); err != nil {
			return err
		}
	}

	if _, err = tx.ExecContext(ctx, `DELETE FROM user_roles WHERE role_id=?`, roleID); err != nil {
		return err
	}
	for userID := range selected {
		if _, err = tx.ExecContext(ctx, `INSERT INTO user_roles(user_id,role_id,created_by)VALUES(?,?,?)`, userID, roleID, actor.User.ID); err != nil {
			return err
		}
	}
	for userID := range affected {
		if _, err = tx.ExecContext(ctx, `UPDATE users SET updated_at=now(),version=version+1 WHERE id=?`, userID); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE roles SET updated_at=now(),version=version+1 WHERE id=?`, roleID); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.RecordAudit(ctx, AuditEvent{TenantID: tenantID, ActorKind: actor.Kind, ActorUserID: actor.User.ID, ActorSessionID: actor.SessionID, Action: "role.users.replace", ResourceType: "role", ResourceID: roleID, Result: "success"})
	return nil
}

func (s *Service) DeleteRole(ctx context.Context, actor Principal, tenantID, roleID string) error {
	if !actor.Has("tenant.roles.delete") && !actor.Has("platform.roles.manage") {
		return ErrPermissionDenied
	}
	if err := ensureActorTenantScope(actor, tenantID); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var protected bool
	if err = tx.QueryRowContext(ctx, `SELECT system_protected FROM roles WHERE id=? AND tenant_id=? FOR UPDATE`, roleID, tenantID).Scan(&protected); err != nil {
		return err
	}
	if protected {
		return ErrProtectedResource
	}
	var assigned int
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_roles WHERE role_id=?`, roleID).Scan(&assigned); err != nil {
		return err
	}
	if assigned > 0 {
		return ErrProtectedResource
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM roles WHERE id=? AND tenant_id=?`, roleID, tenantID); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.RecordAudit(ctx, AuditEvent{TenantID: tenantID, ActorKind: actor.Kind, ActorUserID: actor.User.ID, ActorSessionID: actor.SessionID, Action: "role.delete", ResourceType: "role", ResourceID: roleID, Result: "success"})
	return nil
}
