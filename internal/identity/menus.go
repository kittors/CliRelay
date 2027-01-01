package identity

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

const (
	MenuManagementCode        = "system.menus"
	ContentModerationMenuCode = "runtime.content-moderation"
)

// retiredMenuCodes are menus earlier builds seeded and this one no longer has.
// seedMenus deletes their rows.
var retiredMenuCodes = []string{
	// Seeded by CliRelay#1134 and removed again: the panel's appearance settings
	// live in a drawer opened from the header, not on a sidebar page.
	"system.appearance",
	// The CC Switch import settings page, removed with the feature.
	"access.ccswitch",
}

type Menu struct {
	Code            string `json:"code"`
	ParentCode      string `json:"parent_code"`
	Type            string `json:"type"`
	Path            string `json:"path"`
	Component       string `json:"component"`
	LinkURL         string `json:"link_url"`
	LabelKey        string `json:"label_key"`
	Title           string `json:"title"`
	Icon            string `json:"icon"`
	PermissionCode  string `json:"permission_code"`
	SortOrder       int    `json:"sort_order"`
	Visible         bool   `json:"visible"`
	Enabled         bool   `json:"enabled"`
	BadgeType       string `json:"badge_type"`
	BadgeContent    string `json:"badge_content"`
	HideMenu        bool   `json:"hide_menu"`
	SystemProtected bool   `json:"system_protected"`
	Version         int64  `json:"version"`
}

type MenuSeed struct {
	Code           string
	ParentCode     string
	Type           string
	Path           string
	Component      string
	LabelKey       string
	Icon           string
	PermissionCode string
	SortOrder      int
	// HideMenu hides from sidebar while keeping route/permission for deep links.
	HideMenu bool
}

type MenuInput struct {
	Code           string `json:"code"`
	ParentCode     string `json:"parent_code"`
	Type           string `json:"type"`
	Path           string `json:"path"`
	Component      string `json:"component"`
	LinkURL        string `json:"link_url"`
	LabelKey       string `json:"label_key"`
	Title          string `json:"title"`
	Icon           string `json:"icon"`
	PermissionCode string `json:"permission_code"`
	SortOrder      int    `json:"sort_order"`
	Visible        bool   `json:"visible"`
	Enabled        bool   `json:"enabled"`
	BadgeType      string `json:"badge_type"`
	BadgeContent   string `json:"badge_content"`
	HideMenu       bool   `json:"hide_menu"`
	Version        int64  `json:"version"`
}

// MenuCatalog is the system menu seed.
// Directories carry a route prefix (path) and Layout component so nested children form
// secondary routes under that prefix (e.g. /runtime/monitor under /runtime).
//
// Information architecture (operator-facing):
// 仪表盘 — overview
// 运行观测 — live health, usage, request traces, runtime logs
// 门户与用户 — the people who use the gateway: accounts, quota templates, what the portal shows, billing
// 上游接入 — where requests go: providers, AI accounts, outbound proxies
// 模型与调度 — model plaza, catalog, image and video models, routing groups
// 后台与租户 — the people who run it: tenants, members, roles, audit
// 系统设置 — global config, alerts, menu management
// 系统信息 — host/runtime status (top-level leaf, pinned last)
//
// Codes and paths are fixed once released: roles, bookmarks and older panels
// refer to them. Moving a page to another group changes its ParentCode only, so
// a path does not always start with the path of its group.
var MenuCatalog = []MenuSeed{
	{Code: "dashboard", Type: "menu", Path: "/dashboard", Component: "dashboard", LabelKey: "shell.nav_dashboard", Icon: "layout-dashboard", PermissionCode: "dashboard.read", SortOrder: 10},
	{Code: "group.runtime", Type: "directory", Path: "/runtime", Component: "Layout", LabelKey: "shell.nav_group_runtime", Icon: "activity", SortOrder: 20},
	{Code: "group.portal", Type: "directory", Path: "/portal-users", Component: "Layout", LabelKey: "shell.nav_group_portal", Icon: "user-round", SortOrder: 25},
	{Code: "group.access", Type: "directory", Path: "/access", Component: "Layout", LabelKey: "shell.nav_group_access", Icon: "bot", SortOrder: 30},
	{Code: "group.models", Type: "directory", Path: "/models", Component: "Layout", LabelKey: "shell.nav_group_models", Icon: "layers", SortOrder: 40},
	{Code: "group.governance", Type: "directory", Path: "/governance", Component: "Layout", LabelKey: "shell.nav_group_governance", Icon: "users-round", SortOrder: 50},
	{Code: "group.system", Type: "directory", Path: "/system", Component: "Layout", LabelKey: "shell.nav_group_system", Icon: "settings", SortOrder: 60},
	// Top-level leaf after all groups. Stable code kept for role/menu bindings; path stays under /runtime.
	{Code: "runtime.system", Type: "menu", Path: "/runtime/system", Component: "system", LabelKey: "shell.nav_system", Icon: "info", PermissionCode: "system.status.read", SortOrder: 70},
	// Runtime / observability
	{Code: "runtime.monitor", ParentCode: "group.runtime", Type: "menu", Path: "/runtime/monitor", Component: "monitor", LabelKey: "shell.nav_monitor", Icon: "activity", PermissionCode: "monitor.read", SortOrder: 10},
	// Quota and cost per reset period and per day; reads the accounts, and adds who
	// used them for those who may read the monitor center.
	{Code: "runtime.usage-board", ParentCode: "group.runtime", Type: "menu", Path: "/runtime/usage-board", Component: "usage-board", LabelKey: "shell.nav_usage_board", Icon: "chart-column", PermissionCode: "auth_files.read", SortOrder: 15},
	{Code: "runtime.request-logs", ParentCode: "group.runtime", Type: "menu", Path: "/runtime/request-logs", Component: "request-logs", LabelKey: "shell.nav_request_logs", Icon: "scroll-text", PermissionCode: "request_logs.read", SortOrder: 20},
	// Privacy masking's records and settings; the same people as content moderation's see them.
	{Code: "runtime.privacy-masking", ParentCode: "group.runtime", Type: "menu", Path: "/runtime/privacy-masking", Component: "privacy-masking", LabelKey: "shell.nav_privacy_masking", Icon: "shield-check", PermissionCode: "content_moderation.read", SortOrder: 25},
	{Code: "runtime.logs", ParentCode: "group.runtime", Type: "menu", Path: "/runtime/logs", Component: "logs", LabelKey: "shell.nav_logs", Icon: "file-text", PermissionCode: "system.logs.read", SortOrder: 30},
	// Portal & users: everything about the people who use the gateway
	{Code: "access.end-users", ParentCode: "group.portal", Type: "menu", Path: "/access/end-users", Component: "end-users", LabelKey: "shell.nav_end_users", Icon: "user-round", PermissionCode: "end_users.read", SortOrder: 10},
	// How people open an account themselves: switches, mail, invite codes, who did.
	{Code: "access.registration", ParentCode: "group.portal", Type: "menu", Path: "/access/registration", Component: "registration", LabelKey: "shell.nav_registration", Icon: "user-round-plus", PermissionCode: "end_users.read", SortOrder: 15},
	// Stable code kept; quota templates belong with the accounts they are bound to.
	{Code: "system.api-key-permissions", ParentCode: "group.portal", Type: "menu", Path: "/access/api-key-permissions", Component: "api-key-permissions", LabelKey: "shell.nav_api_key_permissions", Icon: "gauge", PermissionCode: "api_key_profiles.read", SortOrder: 20},
	// What the portal shows: features per template, the service status, access freezes.
	{Code: "access.portal-settings", ParentCode: "group.portal", Type: "menu", Path: "/access/portal-settings", Component: "portal-settings", LabelKey: "shell.nav_portal_settings", Icon: "layout-grid", PermissionCode: "tenant_settings.read", SortOrder: 30},
	// What the tenant has to say to its portal users and key holders.
	{Code: "access.announcements", ParentCode: "group.portal", Type: "menu", Path: "/access/announcements", Component: "announcements", LabelKey: "shell.nav_announcements", Icon: "megaphone", PermissionCode: "tenant_settings.read", SortOrder: 35},
	// How its users set the gateway up on their own computers.
	{Code: "access.tutorials", ParentCode: "group.portal", Type: "menu", Path: "/access/tutorials", Component: "tutorials", LabelKey: "shell.nav_tutorials", Icon: "book-open", PermissionCode: "tenant_settings.read", SortOrder: 37},
	// Stable code kept for existing menu references; content moderation judges what users send.
	{Code: ContentModerationMenuCode, ParentCode: "group.portal", Type: "menu", Path: "/access/content-moderation", Component: "content-moderation", LabelKey: "shell.nav_content_moderation", Icon: "shield-alert", PermissionCode: "content_moderation.read", SortOrder: 40},
	{Code: "access.billing", ParentCode: "group.portal", Type: "menu", Path: "/access/billing", Component: "billing", LabelKey: "shell.nav_billing", Icon: "wallet", PermissionCode: "billing.read", SortOrder: 50},
	// API Keys page remains routable for user-scoped deep links, but sidebar entry is hidden:
	// product entry is「门户用户」with multi-key management under each user.
	{Code: "access.api-keys", ParentCode: "group.portal", Type: "menu", Path: "/access/api-keys", Component: "api-keys", LabelKey: "shell.nav_api_keys", Icon: "sparkles", PermissionCode: "api_keys.read", SortOrder: 60, HideMenu: true},
	// Upstream access: where requests go
	{Code: "access.providers", ParentCode: "group.access", Type: "menu", Path: "/access/ai-providers", Component: "providers", LabelKey: "shell.nav_ai_providers", Icon: "bot", PermissionCode: "providers.read", SortOrder: 10},
	// Stable code kept for role/menu bindings; path lives under /access as AI OAuth accounts.
	{Code: "system.account-security", ParentCode: "group.access", Type: "menu", Path: "/access/ai-accounts", Component: "account-security", LabelKey: "shell.nav_ai_accounts", Icon: "key-round", PermissionCode: "auth_files.read", SortOrder: 20},
	{Code: "models.proxies", ParentCode: "group.access", Type: "menu", Path: "/models/proxies", Component: "proxies", LabelKey: "shell.nav_proxies", Icon: "network", PermissionCode: "proxies.read", SortOrder: 30},
	// Models & routing. The plaza, image and video pages read tenant routes, so
	// they are bound to tenant permissions: on a platform one no tenant ever saw them.
	{Code: "models.plaza", ParentCode: "group.models", Type: "menu", Path: "/models/plaza", Component: "model-plaza", LabelKey: "shell.nav_model_plaza", Icon: "store", PermissionCode: "models.read", SortOrder: 5},
	{Code: "models.catalog", ParentCode: "group.models", Type: "menu", Path: "/models/catalog", Component: "models", LabelKey: "shell.nav_models", Icon: "cpu", PermissionCode: "models.read", SortOrder: 10},
	{Code: "models.image-generation", ParentCode: "group.models", Type: "menu", Path: "/models/image-generation", Component: "image-generation", LabelKey: "shell.nav_image_generation", Icon: "image", PermissionCode: "image_generation.read", SortOrder: 20},
	{Code: "models.video-generation", ParentCode: "group.models", Type: "menu", Path: "/models/video-generation", Component: "video-generation", LabelKey: "shell.nav_video_generation", Icon: "video", PermissionCode: "video_generation.read", SortOrder: 25},
	{Code: "models.channel-groups", ParentCode: "group.models", Type: "menu", Path: "/models/channel-groups", Component: "channel-groups", LabelKey: "shell.nav_channel_groups", Icon: "layers", PermissionCode: "routing.read", SortOrder: 30},
	// Back office
	{Code: "governance.tenants", ParentCode: "group.governance", Type: "menu", Path: "/governance/tenants", Component: "tenants", LabelKey: "shell.nav_tenants", Icon: "building-2", PermissionCode: "platform.tenants.read", SortOrder: 10},
	{Code: "governance.users", ParentCode: "group.governance", Type: "menu", Path: "/governance/users", Component: "users", LabelKey: "shell.nav_users", Icon: "users-round", PermissionCode: "tenant.users.read", SortOrder: 20},
	{Code: "governance.roles", ParentCode: "group.governance", Type: "menu", Path: "/governance/roles", Component: "roles", LabelKey: "shell.nav_roles", Icon: "shield-check", PermissionCode: "tenant.roles.read", SortOrder: 30},
	{Code: "governance.audit", ParentCode: "group.governance", Type: "menu", Path: "/governance/audit-logs", Component: "audit-logs", LabelKey: "shell.nav_audit_logs", Icon: "file-text", PermissionCode: "tenant.audit.read", SortOrder: 40},
	{Code: "governance.ip-access", ParentCode: "group.governance", Type: "menu", Path: "/governance/ip-access", Component: "ip-access", LabelKey: "shell.nav_ip_access", Icon: "shield-ban", PermissionCode: "platform.ip_access.read", SortOrder: 50},
	// System settings only
	{Code: "system.config", ParentCode: "group.system", Type: "menu", Path: "/system/config", Component: "config", LabelKey: "shell.nav_config", Icon: "settings", PermissionCode: "system.config.read", SortOrder: 10},
	// Tenant-scoped, like the /alerts API it edits (tenant_settings.read/write): every tenant
	// sets its own channels and thresholds. Must not use platform system.config.read, or
	// ordinary tenants never see this menu.
	{Code: "system.alerts", ParentCode: "group.system", Type: "menu", Path: "/system/alerts", Component: "alerts", LabelKey: "shell.nav_alerts", Icon: "bell", PermissionCode: "tenant_settings.read", SortOrder: 15},
	{Code: MenuManagementCode, ParentCode: "group.system", Type: "menu", Path: "/system/menu-management", Component: "menu-management", LabelKey: "shell.nav_menu_management", Icon: "menu", PermissionCode: "platform.menus.read", SortOrder: 20},
}

const menuSelectSQL = `SELECT code,parent_code,menu_type,path,component,link_url,label_key,title,icon,permission_code,sort_order,visible,enabled,badge_type,badge_content,hide_menu,system_protected,version FROM menus`

func seedMenus(ctx context.Context, tx *sql.Tx) error {
	overrides, err := loadMenuOverrides(ctx, tx)
	if err != nil {
		return fmt.Errorf("identity: read menu overrides: %w", err)
	}
	for _, menu := range MenuCatalog {
		menu = overrides[menu.Code].apply(menu)
		var parent any
		if menu.ParentCode != "" {
			parent = menu.ParentCode
		}
		var permission any
		if menu.PermissionCode != "" {
			permission = menu.PermissionCode
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO menus (code,parent_code,menu_type,path,component,label_key,icon,permission_code,sort_order,hide_menu,system_protected)
			VALUES (?,?,?,?,?,?,?,?,?,?,true)
			ON CONFLICT (code) DO UPDATE SET
			  parent_code=EXCLUDED.parent_code, menu_type=EXCLUDED.menu_type, path=EXCLUDED.path,
			  component=EXCLUDED.component, label_key=EXCLUDED.label_key, icon=EXCLUDED.icon,
			  permission_code=EXCLUDED.permission_code, sort_order=EXCLUDED.sort_order,
			  system_protected=true, updated_at=now()
		`, menu.Code, parent, menu.Type, menu.Path, menu.Component, menu.LabelKey, menu.Icon, permission, menu.SortOrder, menu.HideMenu); err != nil {
			return fmt.Errorf("identity: seed menu %s: %w", menu.Code, err)
		}
	}
	// Targeted product migration: hide legacy API Keys sidebar entry without
	// resetting custom hide_menu on other menus during catalog re-seed.
	if _, err := tx.ExecContext(ctx, `
		UPDATE menus SET hide_menu = true, updated_at = now() WHERE code = 'access.api-keys'
	`); err != nil {
		return fmt.Errorf("identity: hide access.api-keys menu: %w", err)
	}
	// Targeted product migration: drop the rows of retired menus (catalog entries are only
	// upserted, so removing one from MenuCatalog leaves its row behind). A row an admin has hung
	// child menus under is left alone: parent_code is ON DELETE RESTRICT and a failed delete
	// would abort startup.
	for _, code := range retiredMenuCodes {
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM menus WHERE code = ?
			  AND NOT EXISTS (SELECT 1 FROM menus child WHERE child.parent_code = ?)
		`, code, code); err != nil {
			return fmt.Errorf("identity: retire %s menu: %w", code, err)
		}
	}
	return nil
}

func scanMenu(scanner interface {
	Scan(dest ...any) error
}) (Menu, error) {
	var menu Menu
	var parent, permission sql.NullString
	if err := scanner.Scan(
		&menu.Code, &parent, &menu.Type, &menu.Path, &menu.Component, &menu.LinkURL, &menu.LabelKey, &menu.Title,
		&menu.Icon, &permission, &menu.SortOrder, &menu.Visible, &menu.Enabled, &menu.BadgeType, &menu.BadgeContent,
		&menu.HideMenu, &menu.SystemProtected, &menu.Version,
	); err != nil {
		return Menu{}, err
	}
	if parent.Valid {
		menu.ParentCode = parent.String
	}
	if permission.Valid {
		menu.PermissionCode = permission.String
	}
	return menu, nil
}

func (s *Service) ListMenus(ctx context.Context) ([]Menu, error) {
	rows, err := s.db.QueryContext(ctx, menuSelectSQL+` ORDER BY sort_order,code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	menus := make([]Menu, 0)
	for rows.Next() {
		menu, err := scanMenu(rows)
		if err != nil {
			return nil, err
		}
		menus = append(menus, menu)
	}
	return menus, rows.Err()
}

func (s *Service) GetMenu(ctx context.Context, code string) (Menu, error) {
	row := s.db.QueryRowContext(ctx, menuSelectSQL+` WHERE code=?`, code)
	menu, err := scanMenu(row)
	if err != nil {
		return Menu{}, err
	}
	return menu, nil
}

func isNavLeafType(menuType string) bool {
	switch menuType {
	case "menu", "embed", "link":
		return true
	default:
		return false
	}
}

func (s *Service) ListPrincipalMenus(ctx context.Context, principal Principal) ([]Menu, error) {
	menus, err := s.ListMenus(ctx)
	if err != nil {
		return nil, err
	}
	byCode := make(map[string]Menu, len(menus))
	included := make(map[string]bool, len(menus))
	for _, menu := range menus {
		byCode[menu.Code] = menu
		if (isNavLeafType(menu.Type) || menu.Type == "button") && (menu.PermissionCode == "" || principal.Has(menu.PermissionCode)) {
			included[menu.Code] = true
		}
	}
	for code := range included {
		for parent := byCode[code].ParentCode; parent != ""; parent = byCode[parent].ParentCode {
			included[parent] = true
		}
	}
	result := make([]Menu, 0, len(included))
	for _, menu := range menus {
		if included[menu.Code] {
			result = append(result, menu)
		}
	}
	return result, nil
}

func normalizeMenuInput(input MenuInput, create bool) (MenuInput, error) {
	input.Code = strings.TrimSpace(input.Code)
	input.ParentCode = strings.TrimSpace(input.ParentCode)
	input.Type = strings.TrimSpace(input.Type)
	input.Path = strings.TrimSpace(input.Path)
	input.Component = strings.TrimSpace(input.Component)
	input.LinkURL = strings.TrimSpace(input.LinkURL)
	input.LabelKey = strings.TrimSpace(input.LabelKey)
	input.Title = strings.TrimSpace(input.Title)
	input.Icon = strings.TrimSpace(input.Icon)
	input.PermissionCode = strings.TrimSpace(input.PermissionCode)
	input.BadgeType = strings.TrimSpace(input.BadgeType)
	input.BadgeContent = strings.TrimSpace(input.BadgeContent)
	if input.Code == "" || input.LabelKey == "" {
		return MenuInput{}, fmt.Errorf("%w: code and label_key required", ErrValidation)
	}
	if input.SortOrder < 0 || input.SortOrder > 10000 {
		return MenuInput{}, fmt.Errorf("%w: invalid sort_order", ErrValidation)
	}
	switch input.Type {
	case "directory":
		// Directory is a route-prefix node: path is the secondary-route base (e.g. /runtime).
		// Component defaults to Layout so the admin table shows a real binding, not blank.
		if input.Path == "" {
			return MenuInput{}, fmt.Errorf("%w: directory path required", ErrValidation)
		}
		if !strings.HasPrefix(input.Path, "/") {
			return MenuInput{}, fmt.Errorf("%w: path must start with /", ErrValidation)
		}
		if input.Component == "" {
			input.Component = "Layout"
		}
		input.LinkURL = ""
	case "menu":
		if input.Path == "" {
			return MenuInput{}, fmt.Errorf("%w: menu path required", ErrValidation)
		}
		if !strings.HasPrefix(input.Path, "/") {
			return MenuInput{}, fmt.Errorf("%w: path must start with /", ErrValidation)
		}
	case "button":
		input.Path = ""
		input.Component = ""
		input.LinkURL = ""
	case "embed", "link":
		if input.Path == "" || input.LinkURL == "" {
			return MenuInput{}, fmt.Errorf("%w: path and link_url required", ErrValidation)
		}
		if !strings.HasPrefix(input.Path, "/") {
			return MenuInput{}, fmt.Errorf("%w: path must start with /", ErrValidation)
		}
		input.Component = ""
	default:
		return MenuInput{}, fmt.Errorf("%w: invalid menu type", ErrValidation)
	}
	if create && input.Version != 0 {
		input.Version = 0
	}
	return input, nil
}

// validateMenuRelations checks the parent and the permission of a menu. A
// system menu keeps its released path wherever it is moved (see MenuCatalog),
// so fixedPath exempts it from nesting under its parent's.
func (s *Service) validateMenuRelations(ctx context.Context, input MenuInput, existingCode string, fixedPath bool) error {
	if input.ParentCode != "" {
		if input.ParentCode == input.Code {
			return fmt.Errorf("%w: parent cannot be self", ErrValidation)
		}
		parent, err := s.GetMenu(ctx, input.ParentCode)
		if err != nil {
			if err == sql.ErrNoRows {
				return fmt.Errorf("%w: parent menu not found", ErrValidation)
			}
			return err
		}
		if parent.Type == "button" || parent.Type == "link" {
			return fmt.Errorf("%w: invalid parent type", ErrValidation)
		}
		// Nested page/embed/link under a directory must use a secondary path under the parent prefix.
		if !fixedPath && parent.Type == "directory" && parent.Path != "" &&
			(input.Type == "menu" || input.Type == "embed" || input.Type == "link") &&
			input.Path != "" {
			prefix := strings.TrimRight(parent.Path, "/")
			if input.Path != prefix && !strings.HasPrefix(input.Path, prefix+"/") {
				return fmt.Errorf("%w: child path must be nested under parent path %s", ErrValidation, prefix)
			}
		}
		// prevent cycles when reparenting
		if existingCode != "" {
			for cursor := parent; cursor.ParentCode != ""; {
				if cursor.ParentCode == existingCode {
					return fmt.Errorf("%w: cyclic parent", ErrValidation)
				}
				next, err := s.GetMenu(ctx, cursor.ParentCode)
				if err != nil {
					return err
				}
				cursor = next
			}
		}
	}
	if input.PermissionCode != "" {
		var code string
		if err := s.db.QueryRowContext(ctx, `SELECT code FROM permissions WHERE code=?`, input.PermissionCode).Scan(&code); err != nil {
			if err == sql.ErrNoRows {
				return fmt.Errorf("%w: permission not found", ErrValidation)
			}
			return err
		}
	}
	return nil
}

func (s *Service) CreateMenu(ctx context.Context, actor Principal, input MenuInput) (Menu, error) {
	if !actor.Has("platform.menus.update") {
		return Menu{}, ErrPermissionDenied
	}
	input, err := normalizeMenuInput(input, true)
	if err != nil {
		return Menu{}, err
	}
	if err := s.validateMenuRelations(ctx, input, "", false); err != nil {
		return Menu{}, err
	}
	var parent any
	if input.ParentCode != "" {
		parent = input.ParentCode
	}
	var permission any
	if input.PermissionCode != "" {
		permission = input.PermissionCode
	}
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO menus (
		  code,parent_code,menu_type,path,component,link_url,label_key,title,icon,permission_code,
		  sort_order,visible,enabled,badge_type,badge_content,hide_menu,system_protected
		) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,false)
	`, input.Code, parent, input.Type, input.Path, input.Component, input.LinkURL, input.LabelKey, input.Title,
		input.Icon, permission, input.SortOrder, input.Visible, input.Enabled, input.BadgeType, input.BadgeContent, input.HideMenu); err != nil {
		return Menu{}, err
	}
	menu, err := s.GetMenu(ctx, input.Code)
	if err != nil {
		return Menu{}, err
	}
	s.RecordAudit(ctx, AuditEvent{TenantID: actor.EffectiveTenant.ID, ActorKind: actor.Kind, ActorUserID: actor.User.ID, ActorSessionID: actor.SessionID, Action: "menu.create", ResourceType: "menu", ResourceID: input.Code, Result: "success"})
	return menu, nil
}

func (s *Service) UpdateMenu(ctx context.Context, actor Principal, code string, input MenuInput) (Menu, error) {
	if !actor.Has("platform.menus.update") {
		return Menu{}, ErrPermissionDenied
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return Menu{}, fmt.Errorf("%w: code required", ErrValidation)
	}
	existing, err := s.GetMenu(ctx, code)
	if err != nil {
		if err == sql.ErrNoRows {
			return Menu{}, ErrVersionConflict
		}
		return Menu{}, err
	}
	input.Code = code
	input, err = normalizeMenuInput(input, false)
	if err != nil {
		return Menu{}, err
	}
	if (code == MenuManagementCode || code == "group.system") && (!input.Visible || !input.Enabled) {
		return Menu{}, ErrProtectedResource
	}
	if existing.SystemProtected {
		// keep seed identity stable; allow display/order/meta edits only for protected
		input.Type = existing.Type
		// The page behind a system menu is part of the panel: at another path or
		// with another component it is a page that does not exist.
		if (input.Path != "" && input.Path != existing.Path) || (input.Component != "" && input.Component != existing.Component) {
			return Menu{}, fmt.Errorf("%w: path and component of a system menu cannot be changed", ErrValidation)
		}
		input.Path = existing.Path
		input.Component = existing.Component
		if input.PermissionCode == "" {
			input.PermissionCode = existing.PermissionCode
		}
		if input.ParentCode == "" {
			input.ParentCode = existing.ParentCode
		}
	}
	if err := s.validateMenuRelations(ctx, input, code, existing.SystemProtected); err != nil {
		return Menu{}, err
	}
	var parent any
	if input.ParentCode != "" {
		parent = input.ParentCode
	}
	var permission any
	if input.PermissionCode != "" {
		permission = input.PermissionCode
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE menus SET
		  parent_code=?, menu_type=?, path=?, component=?, link_url=?, label_key=?, title=?, icon=?,
		  permission_code=?, sort_order=?, visible=?, enabled=?, badge_type=?, badge_content=?, hide_menu=?,
		  overrides=?, updated_at=now(), version=version+1
		WHERE code=? AND version=?
	`, parent, input.Type, input.Path, input.Component, input.LinkURL, input.LabelKey, input.Title, input.Icon,
		permission, input.SortOrder, input.Visible, input.Enabled, input.BadgeType, input.BadgeContent, input.HideMenu,
		menuOverridesFor(input).encode(), code, input.Version)
	if err != nil {
		return Menu{}, err
	}
	if count, _ := res.RowsAffected(); count == 0 {
		return Menu{}, ErrVersionConflict
	}
	menu, err := s.GetMenu(ctx, code)
	if err != nil {
		return Menu{}, err
	}
	s.RecordAudit(ctx, AuditEvent{TenantID: actor.EffectiveTenant.ID, ActorKind: actor.Kind, ActorUserID: actor.User.ID, ActorSessionID: actor.SessionID, Action: "menu.update", ResourceType: "menu", ResourceID: code, Result: "success"})
	return menu, nil
}

func (s *Service) DeleteMenu(ctx context.Context, actor Principal, code string, version int64) error {
	if !actor.Has("platform.menus.update") {
		return ErrPermissionDenied
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return fmt.Errorf("%w: code required", ErrValidation)
	}
	existing, err := s.GetMenu(ctx, code)
	if err != nil {
		if err == sql.ErrNoRows {
			return ErrVersionConflict
		}
		return err
	}
	if existing.SystemProtected || code == MenuManagementCode || code == "group.system" {
		return ErrProtectedResource
	}
	if existing.Version != version {
		return ErrVersionConflict
	}
	var childCount int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM menus WHERE parent_code=?`, code).Scan(&childCount); err != nil {
		return err
	}
	if childCount > 0 {
		return fmt.Errorf("%w: menu has children", ErrValidation)
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM menus WHERE code=? AND version=? AND system_protected=false`, code, version)
	if err != nil {
		return err
	}
	if count, _ := res.RowsAffected(); count == 0 {
		return ErrVersionConflict
	}
	s.RecordAudit(ctx, AuditEvent{TenantID: actor.EffectiveTenant.ID, ActorKind: actor.Kind, ActorUserID: actor.User.ID, ActorSessionID: actor.SessionID, Action: "menu.delete", ResourceType: "menu", ResourceID: code, Result: "success"})
	return nil
}
