package management

import (
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
)

// ManagementRequestPermission returns the RBAC permission for a management
// method+path. Empty means middleware denies the request (fail closed).
// Exported so package routes can assert every registered route is mapped.
func ManagementRequestPermission(method, path string) string {
	return permissionForManagementRequest(method, path)
}

// isContentModerationTestRoute reports whether relative is one of the two
// routes that try content moderation out without changing it: the test of a
// profile and the dry run of a word policy. It matches them whole. A suffix
// check would also match a route whose last segment merely is "test" (the
// policy of an API key whose id is "test"), and give whoever may only try things
// out the right to change or delete that policy.
func isContentModerationTestRoute(relative string) bool {
	relative = strings.TrimSuffix(relative, "/")
	if relative == "/content-moderation/word-policies/test" {
		return true
	}
	rest, ok := strings.CutPrefix(relative, "/content-moderation/profiles/")
	if !ok {
		return false
	}
	id, ok := strings.CutSuffix(rest, "/test")
	return ok && id != "" && !strings.Contains(id, "/")
}

// isTopLevelAuthURLRoute matches single-segment "/<provider>-auth-url" routes
// without ever matching a dynamic ":id" segment on unrelated endpoints.
func isTopLevelAuthURLRoute(relative string) bool {
	trimmed := strings.TrimSuffix(relative, "/")
	return strings.HasPrefix(trimmed, "/") && strings.Count(trimmed, "/") == 1 && strings.HasSuffix(trimmed, "-auth-url")
}

func isOAuthManagementRoute(relative string) bool {
	trimmed := strings.TrimSuffix(relative, "/")
	return trimmed == "/get-auth-status" ||
		trimmed == "/oauth-callback" ||
		strings.HasPrefix(trimmed, "/oauth-import/") ||
		trimmed == "/oauth-excluded-models" ||
		trimmed == "/oauth-model-alias" ||
		trimmed == "/codex-oauth-admission" ||
		isTopLevelAuthURLRoute(trimmed)
}

func isGenerationTestRoute(method, relative, prefix string) bool {
	trimmed := strings.TrimSuffix(relative, "/")
	if trimmed == prefix+"/test" {
		return method == http.MethodPost
	}
	rest, ok := strings.CutPrefix(trimmed, prefix+"/test/")
	return ok && rest != "" && !strings.Contains(rest, "/") && (method == http.MethodGet || method == http.MethodHead)
}

func isProviderAPIKeyRoute(relative string) (isKey bool, isUsage bool) {
	trimmed := strings.TrimPrefix(strings.TrimSuffix(relative, "/"), "/")
	if trimmed == "" {
		return false, false
	}
	first, rest, hasRest := strings.Cut(trimmed, "/")
	if !strings.HasSuffix(first, "-api-key") {
		return false, false
	}
	if !hasRest {
		return true, false
	}
	return true, rest == "usage"
}

func principalHasManagementRequestPermission(principal identity.Principal, method, path, permission string) bool {
	if permission != "" && principal.Has(permission) {
		return true
	}
	relative := strings.TrimSuffix(strings.TrimPrefix(path, "/v0/management"), "/")
	if method == http.MethodPost && strings.HasPrefix(relative, "/end-users/") &&
		strings.Contains(relative, "/api-keys/") && strings.HasSuffix(relative, "/period-spending/reset") &&
		principal.Has("end_users.write") {
		return true
	}
	return (method == http.MethodGet || method == http.MethodHead) &&
		strings.HasPrefix(relative, "/end-users/") &&
		strings.HasSuffix(relative, "/daily-spending/reset-history") &&
		principal.Has("end_users.write")
}

// permissionForManagementRequest maps a management HTTP method+path to a
// permission code. Unknown routes return "" so middleware fails closed.
func permissionForManagementRequest(method, path string) string {
	relative := strings.TrimPrefix(path, "/v0/management")
	write := method != http.MethodGet && method != http.MethodHead
	isProviderKey, isProviderKeyUsage := isProviderAPIKeyRoute(relative)
	switch {
	case relative == "/tenants" && method == http.MethodGet:
		return "platform.tenants.read"
	case relative == "/tenants" && method == http.MethodPost:
		return "platform.tenants.create"
	case strings.HasPrefix(relative, "/tenants/") && strings.Contains(relative, "/admins/"):
		return "platform.users.manage"
	case strings.HasPrefix(relative, "/tenants/"):
		return "platform.tenants.update"
	case relative == "/users" && method == http.MethodGet:
		return "tenant.users.read"
	case relative == "/users" && method == http.MethodPost:
		return "tenant.users.create"
	// Key sub-resources under end-users use api_keys.* so legacy key-admin roles
	// keep working after the sidebar moves to 用户账号.
	case !write && strings.HasPrefix(relative, "/end-users/") && strings.Contains(relative, "/api-keys/") && strings.HasSuffix(relative, "/secret"):
		return "api_keys.reveal"
	case strings.HasPrefix(relative, "/end-users/") && strings.Contains(relative, "/api-keys"):
		if write {
			return "api_keys.write"
		}
		return "api_keys.read"
	case relative == "/registration/home":
		return permissionRegistrationHome
	// Sign-ups make the same accounts an administrator makes on /end-users, and
	// invite codes give the same quota: one permission for both.
	case strings.HasPrefix(relative, "/end-users"), relative == "/registration", strings.HasPrefix(relative, "/registration/"):
		if write {
			return "end_users.write"
		}
		return "end_users.read"
	case strings.HasSuffix(relative, "/reset-password") && strings.HasPrefix(relative, "/users/"):
		return "tenant.users.reset_password"
	case strings.HasSuffix(relative, "/roles") && strings.HasPrefix(relative, "/users/"):
		return "tenant.users.assign_roles"
	case strings.HasPrefix(relative, "/users/") && method == http.MethodDelete:
		return "tenant.users.delete"
	case strings.HasPrefix(relative, "/users/"):
		return "tenant.users.update"
	case relative == "/audit-logs" && method == http.MethodGet:
		return "tenant.audit.read"
	case relative == "/audit-logs" && method == http.MethodDelete:
		return "tenant.audit.delete"
	case strings.HasPrefix(relative, "/audit-logs/") && method == http.MethodGet:
		return "tenant.audit.read"
	case strings.HasPrefix(relative, "/audit-logs/") && method == http.MethodDelete:
		return "tenant.audit.delete"
	// The IP allow/deny list and the attempt history share one permission pair:
	// reading the attempt log tells you exactly who to ban, so splitting them
	// would produce a role that can see the attack and not act on it.
	case strings.HasPrefix(relative, "/ip-access"), strings.HasPrefix(relative, "/auth-attempts"):
		if write {
			return "platform.ip_access.write"
		}
		return "platform.ip_access.read"
	case relative == "/menus" && method == http.MethodGet:
		return "platform.menus.read"
	case relative == "/menus" && write:
		return "platform.menus.update"
	case strings.HasPrefix(relative, "/menus/"):
		return "platform.menus.update"
	case relative == "/roles" && method == http.MethodGet, relative == "/permissions":
		return "tenant.roles.read"
	case relative == "/roles" && method == http.MethodPost:
		return "tenant.roles.create"
	case strings.HasSuffix(relative, "/users") && strings.HasPrefix(relative, "/roles/"):
		return "tenant.users.assign_roles"
	case strings.HasPrefix(relative, "/roles/") && method == http.MethodDelete:
		return "tenant.roles.delete"
	case strings.HasPrefix(relative, "/roles/"):
		return "tenant.roles.update"
	case strings.HasPrefix(relative, "/dashboard-summary"):
		return "dashboard.read"
	case strings.HasPrefix(relative, "/system-stats"), relative == "/cluster":
		return "system.status.read"
	// /metrics reports the whole platform's traffic, so only platform
	// operators may switch it on or mint its token.
	case strings.HasPrefix(relative, "/observability"):
		if write {
			return "system.config.write"
		}
		return "system.config.read"
	// Loop protection is a tenant setting; the override of one API key is edited
	// in that key's editor, so it follows the key permissions. Listed before the
	// substring matches below: the :id of a key is not ours to keep out of them.
	case strings.HasPrefix(relative, "/loop-guard/keys/"):
		if write {
			return "api_keys.write"
		}
		return "api_keys.read"
	case relative == "/loop-guard":
		if write {
			return "tenant_settings.write"
		}
		return "tenant_settings.read"
	// Sensitive request/error log files — not system.config.
	case strings.HasPrefix(relative, "/request-error-logs"), strings.HasPrefix(relative, "/request-log-by-id"):
		return "system.logs.read"
	// Exact /logs only: /logs-max-total-size-mb is a config knob below.
	// DELETE clears rotated logs and truncates main.log — not a read capability.
	case relative == "/logs" || strings.HasPrefix(relative, "/logs/"):
		if method == http.MethodDelete {
			return "system.logs.delete"
		}
		return "system.logs.read"
	case strings.HasPrefix(relative, "/usage/logs"):
		if method == http.MethodDelete {
			return "request_logs.delete"
		}
		if strings.Contains(relative, "/content") || strings.Contains(relative, "/egress") {
			return "request_logs.content.read"
		}
		return "request_logs.read"
	// Write ops under /usage must not share monitor.read.
	case relative == "/usage/import" && write:
		return "system.config.write"
	case relative == "/usage/auth-file-quota-snapshot" && write:
		return "auth_files.write"
	// Exact /usage* stats paths only — /usage-statistics-enabled is config.
	case relative == "/usage" || strings.HasPrefix(relative, "/usage/"):
		return "monitor.read"
	// The pool capacity and usage board views add up the same account status the
	// list shows, so they are read with the same permission.
	case relative == "/ai-accounts/pool-capacity", relative == "/ai-accounts/usage-board":
		return "auth_files.read"
	// AI account status read model: same capability surface as auth-files list.
	case strings.HasPrefix(relative, "/ai-accounts/status-refresh") && write:
		return "auth_files.write"
	case strings.HasPrefix(relative, "/ai-accounts/status"):
		if write {
			return "auth_files.write"
		}
		return "auth_files.read"
	case isOAuthManagementRoute(relative):
		return "auth_files.oauth"
	// The file is the credential itself, so seeing the account list is not
	// enough to take it away.
	case strings.HasPrefix(relative, "/auth-files/download"):
		return "auth_files.export"
	case strings.HasPrefix(relative, "/auth-files"), relative == "/vertex/import":
		if write {
			return "auth_files.write"
		}
		return "auth_files.read"
	// Account/profile fingerprint APIs are auth-file scoped and read the shared
	// AI-account catalog (same account_key → same fingerprints). Global preset
	// PUT (/identity-fingerprint) still uses process runtime settings; tenants
	// can read learned state but only platform admins rewrite the shared preset.
	case relative == "/identity-fingerprint" && write:
		return "system.config.write"
	case strings.HasPrefix(relative, "/identity-fingerprint"):
		if write {
			return "auth_files.write"
		}
		return "auth_files.read"
	case strings.HasPrefix(relative, "/api-key-permission-profiles"):
		if write {
			return "api_key_profiles.write"
		}
		return "api_key_profiles.read"
	case strings.HasPrefix(relative, "/api-keys"), strings.HasPrefix(relative, "/api-key-entries"):
		if write {
			return "api_keys.write"
		}
		return "api_keys.read"
	// Pricing resync jobs recompute request costs after a model price edit: the
	// same people who price models read their progress.
	case strings.HasPrefix(relative, "/model"), relative == "/auth-group-model-owner-mappings", relative == "/pricing-resync-jobs":
		if write {
			return "models.write"
		}
		return "models.read"
	case strings.HasPrefix(relative, "/privacy-masking"):
		// Privacy masking is set up and read by the same people as content
		// moderation; trying a text out changes nothing, as a word policy's
		// dry run does not.
		if method == http.MethodPost && strings.TrimSuffix(relative, "/") == "/privacy-masking/preview" {
			return "content_moderation.test"
		}
		if write {
			return "content_moderation.write"
		}
		return "content_moderation.read"
	case strings.HasPrefix(relative, "/content-moderation"):
		if method == http.MethodPost && isContentModerationTestRoute(relative) {
			return "content_moderation.test"
		}
		if write {
			return "content_moderation.write"
		}
		return "content_moderation.read"
	case strings.HasPrefix(relative, "/video-generation"):
		if isGenerationTestRoute(method, relative, "/video-generation") {
			return "video_generation.test"
		}
		if write {
			return "video_generation.write"
		}
		return "video_generation.read"
	case strings.HasPrefix(relative, "/image-generation"):
		if isGenerationTestRoute(method, relative, "/image-generation") {
			return "image_generation.test"
		}
		if write {
			return "image_generation.write"
		}
		return "image_generation.read"
	case strings.HasPrefix(relative, "/channel-groups"), strings.HasPrefix(relative, "/routing"):
		if write {
			return "routing.write"
		}
		return "routing.read"
	case strings.HasPrefix(relative, "/proxy-pool"):
		if method == http.MethodPost && strings.TrimSuffix(relative, "/") == "/proxy-pool/check" {
			return "proxies.test"
		}
		if write {
			return "proxies.write"
		}
		return "proxies.read"
	case strings.HasPrefix(relative, "/ampcode"):
		if strings.Contains(relative, "model-mapping") {
			if write {
				return "models.write"
			}
			return "models.read"
		}
		if strings.Contains(relative, "upstream-api-key") {
			if write {
				return "providers.write"
			}
			return "providers.read"
		}
		if write {
			return "system.config.write"
		}
		return "system.config.read"
	case strings.HasPrefix(relative, "/update"), strings.HasPrefix(relative, "/latest-version"), strings.HasPrefix(relative, "/auto-update"):
		if write {
			return "system.update.manage"
		}
		return "system.status.read"
	case strings.HasPrefix(relative, "/config.yaml"):
		if write {
			return "system.config.write"
		}
		return "system.config.read"
	// Process-global config knobs (explicit so default stays fail-closed).
	case relative == "/config":
		return "tenant_settings.read"
	// The dry run is a tool for editing the payload rules on the config page.
	// It changes nothing, but a POST never maps to a read permission, so it
	// takes the one saving the rules takes.
	case relative == "/payload-rules/dry-run":
		return "system.config.write"
	case relative == "/debug", relative == "/logging-to-file", relative == "/logs-max-total-size-mb",
		relative == "/error-logs-max-files", relative == "/usage-statistics-enabled",
		relative == "/request-log", strings.HasPrefix(relative, "/request-log-storage"),
		relative == "/ws-auth":
		if write {
			return "system.config.write"
		}
		return "system.config.read"
	case strings.HasPrefix(relative, "/proxy-url"), strings.HasPrefix(relative, "/quota"), strings.HasPrefix(relative, "/request-retry"), strings.HasPrefix(relative, "/max-retry"), strings.HasPrefix(relative, "/force-model-prefix"):
		if write {
			return "tenant_settings.write"
		}
		return "tenant_settings.read"
	// Alerting is a tenant-level setting: each tenant picks its own channels and
	// thresholds. Sending a test message is a POST, so it takes the write
	// permission: it makes the server call out to an address the caller chose.
	case relative == "/alerts" || strings.HasPrefix(relative, "/alerts/"),
		// What the tenant's portal users are shown, and which of them get what.
		relative == "/service-status", relative == "/quota-resets", relative == "/portal-access", relative == "/portal-appearance",
		relative == "/announcements" || strings.HasPrefix(relative, "/announcements/"),
		relative == "/tutorials" || strings.HasPrefix(relative, "/tutorials/"):
		if write {
			return "tenant_settings.write"
		}
		return "tenant_settings.read"
	// Portal billing configuration, plans, target bindings and payment orders are tenant-scoped.
	case relative == "/billing" || strings.HasPrefix(relative, "/billing/"):
		if write {
			return "billing.write"
		}
		return "billing.read"
	case isProviderKey && isProviderKeyUsage && method == http.MethodPost:
		return "providers.test"
	case isProviderKey, strings.HasPrefix(relative, "/openai-compatibility"):
		if write {
			return "providers.write"
		}
		return "providers.read"
	case strings.HasPrefix(relative, "/api-call"):
		return "providers.test"
	default:
		// Fail closed: unmapped routes get no permission (middleware rejects "").
		return ""
	}
}
