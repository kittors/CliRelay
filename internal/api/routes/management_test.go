package routes

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	managementhandlers "github.com/router-for-me/CLIProxyAPI/v6/internal/api/handlers/management"
)

func TestRegisterManagementRouteTable(t *testing.T) {
	gin.SetMode(gin.TestMode)

	engine := gin.New()
	RegisterManagement(engine, &managementhandlers.Handler{}, ManagementOptions{})

	routes := make(map[string]gin.RouteInfo)
	for _, route := range engine.Routes() {
		key := route.Method + " " + route.Path
		if _, exists := routes[key]; exists {
			t.Fatalf("duplicate route registered: %s", key)
		}
		routes[key] = route
	}

	if got, want := len(routes), 469; got != want {
		t.Fatalf("route count = %d, want %d", got, want)
	}
	if got, want := sortedRouteKeys(routes), expectedManagementRoutes(); !slices.Equal(got, want) {
		t.Fatalf("management route snapshot mismatch\nmissing: %v\nextra: %v", diffStrings(want, got), diffStrings(got, want))
	}

	required := []string{
		"GET /v0/management/content-moderation/metrics",
		"GET /v0/management/content-moderation/profiles",
		"POST /v0/management/content-moderation/profiles",
		"GET /v0/management/content-moderation/profiles/:id",
		"PATCH /v0/management/content-moderation/profiles/:id",
		"DELETE /v0/management/content-moderation/profiles/:id",
		"POST /v0/management/content-moderation/profiles/:id/test",
		"GET /v0/management/content-moderation/channels",
		"PATCH /v0/management/content-moderation/channel-bindings",
		"GET /v0/management/content-moderation/word-policies",
		"GET /v0/management/content-moderation/word-policies/platform",
		"PUT /v0/management/content-moderation/word-policies/platform",
		"DELETE /v0/management/content-moderation/word-policies/platform",
		"GET /v0/management/content-moderation/word-policies/tenant",
		"PUT /v0/management/content-moderation/word-policies/tenant",
		"DELETE /v0/management/content-moderation/word-policies/tenant",
		"GET /v0/management/content-moderation/word-policies/keys/:id",
		"PUT /v0/management/content-moderation/word-policies/keys/:id",
		"DELETE /v0/management/content-moderation/word-policies/keys/:id",
		"GET /v0/management/content-moderation/word-policies/portal",
		"PUT /v0/management/content-moderation/word-policies/portal/users/:id",
		"GET /v0/management/content-moderation/word-policies/end-users/:id",
		"GET /v0/portal/word-policy",
		"POST /v0/portal/word-policy/test",
		"GET /v0/management/content-moderation/secret-masking",
		"PUT /v0/management/content-moderation/secret-masking",
		"GET /v0/management/privacy-masking/settings",
		"PUT /v0/management/privacy-masking/settings",
		"POST /v0/management/privacy-masking/preview",
		"GET /v0/management/privacy-masking/summary",
		"GET /v0/management/privacy-masking/records",
		"GET /v0/management/privacy-masking/records/:key",
		"DELETE /v0/management/privacy-masking/records",
		"POST /v0/management/content-moderation/word-policies/validate",
		"POST /v0/management/content-moderation/word-policies/test",
		"GET /v0/management/dashboard-summary",
		"GET /v0/management/system-stats/ws",
		"GET /v0/management/cluster",
		"GET /v0/management/model-configs",
		"PUT /v0/management/model-configs/*id",
		"PATCH /v0/management/auth-group-model-owner-mappings",
		"PATCH /v0/management/proxy-pool/:id",
		"GET /v0/management/usage/logs/:id/content",
		"GET /v0/management/usage/logs/:id/egress",
		"GET /v0/management/usage/monitor/overview",
		"GET /v0/management/usage/monitor/realtime",
		"POST /v0/management/ai-accounts/status-refresh",
		"GET /v0/management/ai-accounts/pool-capacity",
		"GET /v0/management/ai-accounts/usage-board",
		"GET /v0/management/usage/daily-consumers",
		"GET /v0/management/alerts/settings",
		"PUT /v0/management/alerts/settings",
		"POST /v0/management/alerts/test",
		"GET /v0/management/alerts/events",
		"POST /v0/management/api-call",
		"PATCH /v0/management/api-key-entries",
		"GET /v0/management/end-users/:id/daily-spending/reset-history",
		"POST /v0/management/end-users/:id/api-keys/:key_id/daily-spending/reset",
		"POST /v0/management/end-users/:id/api-keys/:key_id/period-spending/reset",
		"GET /v0/management/end-users/:id/api-keys/:key_id/daily-spending/reset-history",
		"POST /v0/management/opencode-go-api-key/usage",
		"GET /v0/management/cline-api-key",
		"PUT /v0/management/cline-api-key",
		"PATCH /v0/management/cline-api-key",
		"DELETE /v0/management/cline-api-key",
		"POST /v0/management/cline-api-key/usage",
		"GET /v0/management/ollama-cloud-api-key",
		"PUT /v0/management/ollama-cloud-api-key",
		"PATCH /v0/management/ollama-cloud-api-key",
		"DELETE /v0/management/ollama-cloud-api-key",
		"POST /v0/management/ollama-cloud-api-key/usage",
		"GET /v0/management/commandcode-api-key",
		"PUT /v0/management/commandcode-api-key",
		"PATCH /v0/management/commandcode-api-key",
		"DELETE /v0/management/commandcode-api-key",
		"POST /v0/management/commandcode-api-key/usage",
		"GET /v0/management/auth-files/models",
		"GET /v0/management/image-generation/size-presets",
		"PUT /v0/management/image-generation/size-presets",
		"GET /v0/management/video-generation/models",
		"POST /v0/management/video-generation/test",
		"GET /v0/management/video-generation/test/:task_id",
		"GET /v0/management/identity-fingerprint/account",
		"PUT /v0/management/identity-fingerprint/account/policy",
		"DELETE /v0/management/identity-fingerprint/account/profile",
		"GET /v0/management/identity-fingerprint/codex/recommendations",
		"DELETE /v0/management/identity-fingerprint/account/profile",
		"DELETE /v0/management/identity-fingerprint/learned",
		"GET /v0/management/codex-oauth-admission",
		"PUT /v0/management/codex-oauth-admission",
		"POST /v0/management/quota/clear-status",
		"POST /v0/management/auth-files/model-cooldown/clear",
		"POST /v0/management/auth-files/reset-credit",
		"GET /v0/management/observability/metrics",
		"PUT /v0/management/observability/metrics",
		"POST /v0/management/observability/metrics/token",
		"POST /v0/management/oauth-callback",
		"GET /v0/management/public/ping",
		"GET /v0/management/public/usage/logs/:id/content",
		"POST /v0/management/public/usage/summary",
	}
	for _, key := range required {
		if _, ok := routes[key]; !ok {
			t.Fatalf("required route %s was not registered", key)
		}
	}
}

// TestManagementRoutePermissionsComplete fails if any non-public management
// route maps to an empty permission (fail-open gap) or if sensitive/write
// routes regress to the wrong class of permission.
func TestManagementRoutePermissionsComplete(t *testing.T) {
	gin.SetMode(gin.TestMode)

	engine := gin.New()
	RegisterManagement(engine, &managementhandlers.Handler{}, ManagementOptions{})

	var missing []string
	for _, route := range engine.Routes() {
		if !strings.HasPrefix(route.Path, "/v0/management") {
			continue
		}
		// Public endpoints use separate middleware and do not go through
		// permissionForManagementRequest.
		if strings.Contains(route.Path, "/public/") {
			continue
		}
		samplePath := managementPermissionSamplePath(route.Path)
		perm := managementhandlers.ManagementRequestPermission(route.Method, samplePath)
		if perm == "" {
			missing = append(missing, route.Method+" "+route.Path)
		}
		// Non-read methods must never map to a *.read capability.
		if route.Method != http.MethodGet && route.Method != http.MethodHead && strings.HasSuffix(perm, ".read") {
			t.Errorf("%s %s maps write method to read permission %q", route.Method, route.Path, perm)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		t.Fatalf("routes without explicit permission (fail closed expected non-empty):\n%s", strings.Join(missing, "\n"))
	}

	// Lock sensitive / write cases called out in the review findings.
	locked := []struct {
		method, path, want string
	}{
		{http.MethodGet, "/v0/management/request-error-logs", "system.logs.read"},
		{http.MethodGet, "/v0/management/request-error-logs/err.log", "system.logs.read"},
		{http.MethodGet, "/v0/management/request-log-by-id/req-1", "system.logs.read"},
		{http.MethodGet, "/v0/management/logs", "system.logs.read"},
		{http.MethodDelete, "/v0/management/logs", "system.logs.delete"},
		{http.MethodPost, "/v0/management/usage/import", "system.config.write"},
		{http.MethodPost, "/v0/management/usage/auth-file-quota-snapshot", "auth_files.write"},
		{http.MethodPost, "/v0/management/auth-files/reset-credit", "auth_files.write"},
		// The credential itself is not part of seeing the account list, and a key
		// in plain text is not part of seeing the key list.
		{http.MethodGet, "/v0/management/auth-files", "auth_files.read"},
		{http.MethodGet, "/v0/management/auth-files/settings", "auth_files.read"},
		{http.MethodGet, "/v0/management/auth-files/download", "auth_files.export"},
		{http.MethodGet, "/v0/management/end-users/u-1/api-keys", "api_keys.read"},
		{http.MethodGet, "/v0/management/end-users/u-1/api-keys/k-1/secret", "api_keys.reveal"},
		{http.MethodPatch, "/v0/management/end-users/u-1/api-keys/secret", "api_keys.write"},
		{http.MethodGet, "/v0/management/ai-accounts/status", "auth_files.read"},
		{http.MethodPost, "/v0/management/ai-accounts/status-refresh", "auth_files.write"},
		{http.MethodGet, "/v0/management/ai-accounts/status-refresh/job-1", "auth_files.read"},
		{http.MethodGet, "/v0/management/ai-accounts/pool-capacity", "auth_files.read"},
		{http.MethodGet, "/v0/management/ai-accounts/usage-board", "auth_files.read"},
		// Who used the accounts is the monitor center's data, not the account list's.
		{http.MethodGet, "/v0/management/usage/daily-consumers", "monitor.read"},
		// Alerting is tenant-level; sending a test makes the server call out, so it is a write.
		{http.MethodGet, "/v0/management/alerts/settings", "tenant_settings.read"},
		{http.MethodPut, "/v0/management/alerts/settings", "tenant_settings.write"},
		{http.MethodPost, "/v0/management/alerts/test", "tenant_settings.write"},
		{http.MethodGet, "/v0/management/alerts/events", "tenant_settings.read"},
		{http.MethodGet, "/v0/management/billing/settings", "billing.read"},
		{http.MethodPut, "/v0/management/billing/settings", "billing.write"},
		{http.MethodPost, "/v0/management/billing/settings/test", "billing.write"},
		{http.MethodGet, "/v0/management/billing/plans", "billing.read"},
		{http.MethodPost, "/v0/management/billing/plans", "billing.write"},
		{http.MethodPatch, "/v0/management/billing/plans/plan-1", "billing.write"},
		{http.MethodDelete, "/v0/management/billing/plans/plan-1", "billing.write"},
		{http.MethodGet, "/v0/management/billing/bindings", "billing.read"},
		{http.MethodGet, "/v0/management/billing/targets", "billing.read"},
		{http.MethodPut, "/v0/management/billing/bindings", "billing.write"},
		{http.MethodPost, "/v0/management/billing/bindings/b-1/rotate-code", "billing.write"},
		{http.MethodDelete, "/v0/management/billing/bindings/b-1", "billing.write"},
		{http.MethodPatch, "/v0/management/billing/entitlements", "billing.write"},
		{http.MethodGet, "/v0/management/billing/orders", "billing.read"},
		{http.MethodPost, "/v0/management/billing/orders/CP123/sync", "billing.write"},
		{http.MethodPost, "/v0/management/billing/orders/CP123/fulfill", "billing.write"},
		{http.MethodPost, "/v0/management/billing/orders/manual", "billing.write"},
		{http.MethodGet, "/v0/management/cluster", "system.status.read"},
		{http.MethodPost, "/v0/management/payload-rules/dry-run", "system.config.write"},
		// /metrics exposes every tenant's traffic: platform operators only.
		{http.MethodGet, "/v0/management/observability/metrics", "system.config.read"},
		{http.MethodPut, "/v0/management/observability/metrics", "system.config.write"},
		{http.MethodPost, "/v0/management/observability/metrics/token", "system.config.write"},
		// Loop protection: the tenant's switches are a tenant setting, a key's
		// override belongs to the key editor. An id that looks like another route
		// must not change which permission applies.
		{http.MethodGet, "/v0/management/service-status", "tenant_settings.read"},
		{http.MethodPut, "/v0/management/service-status", "tenant_settings.write"},
		{http.MethodGet, "/v0/management/quota-resets", "tenant_settings.read"},
		{http.MethodGet, "/v0/management/announcements", "tenant_settings.read"},
		{http.MethodGet, "/v0/management/announcements/audience", "tenant_settings.read"},
		{http.MethodPost, "/v0/management/announcements", "tenant_settings.write"},
		{http.MethodPut, "/v0/management/announcements/a-1", "tenant_settings.write"},
		{http.MethodPost, "/v0/management/announcements/a-1/withdraw", "tenant_settings.write"},
		{http.MethodDelete, "/v0/management/announcements/a-1", "tenant_settings.write"},
		{http.MethodGet, "/v0/management/portal-access", "tenant_settings.read"},
		{http.MethodPut, "/v0/management/portal-access", "tenant_settings.write"},
		{http.MethodGet, "/v0/management/portal-appearance", "tenant_settings.read"},
		{http.MethodPut, "/v0/management/portal-appearance", "tenant_settings.write"},
		{http.MethodGet, "/v0/management/end-users/user-1/portal-access", "end_users.read"},
		{http.MethodPut, "/v0/management/end-users/user-1/portal-access", "end_users.write"},
		{http.MethodGet, "/v0/management/api-key-entries/key-1/portal-access", "api_keys.read"},
		{http.MethodPut, "/v0/management/api-key-entries/key-1/portal-access", "api_keys.write"},
		{http.MethodGet, "/v0/management/loop-guard", "tenant_settings.read"},
		{http.MethodPut, "/v0/management/loop-guard", "tenant_settings.write"},
		{http.MethodGet, "/v0/management/loop-guard/keys/key-1", "api_keys.read"},
		{http.MethodPut, "/v0/management/loop-guard/keys/key-1", "api_keys.write"},
		{http.MethodPut, "/v0/management/loop-guard/keys/model-oauth-api-key", "api_keys.write"},
		// Word policies: reading is the moderation read permission, every change
		// (including the import preview, a POST) the write permission, and only the
		// dry-run dialog maps to the test permission. Editing the platform policy
		// additionally needs a platform administrator, which the handler checks.
		{http.MethodGet, "/v0/management/content-moderation/word-policies", "content_moderation.read"},
		{http.MethodGet, "/v0/management/content-moderation/word-policies/platform", "content_moderation.read"},
		{http.MethodGet, "/v0/management/content-moderation/word-policies/keys/sample-id", "content_moderation.read"},
		{http.MethodPut, "/v0/management/content-moderation/word-policies/platform", "content_moderation.write"},
		{http.MethodPut, "/v0/management/content-moderation/word-policies/tenant", "content_moderation.write"},
		{http.MethodGet, "/v0/management/content-moderation/secret-masking", "content_moderation.read"},
		{http.MethodPut, "/v0/management/content-moderation/secret-masking", "content_moderation.write"},
		{http.MethodDelete, "/v0/management/content-moderation/word-policies/keys/sample-id", "content_moderation.write"},
		{http.MethodPost, "/v0/management/content-moderation/word-policies/validate", "content_moderation.write"},
		{http.MethodPost, "/v0/management/content-moderation/word-policies/test", "content_moderation.test"},
		{http.MethodGet, "/v0/management/content-moderation/word-policies/portal", "content_moderation.read"},
		{http.MethodPut, "/v0/management/content-moderation/word-policies/portal", "content_moderation.write"},
		{http.MethodGet, "/v0/management/privacy-masking/records", "content_moderation.read"},
		{http.MethodDelete, "/v0/management/privacy-masking/records", "content_moderation.write"},
		{http.MethodPut, "/v0/management/privacy-masking/settings", "content_moderation.write"},
		{http.MethodPost, "/v0/management/privacy-masking/preview", "content_moderation.test"},
		{http.MethodPut, "/v0/management/content-moderation/word-policies/portal/users/sample-id", "content_moderation.write"},
		{http.MethodGet, "/v0/management/content-moderation/word-policies/end-users/sample-id", "content_moderation.read"},
		{http.MethodPut, "/v0/management/content-moderation/word-policies/end-users/sample-id", "content_moderation.write"},
		{http.MethodDelete, "/v0/management/content-moderation/word-policies/end-users/sample-id", "content_moderation.write"},
		{http.MethodPost, "/v0/management/content-moderation/profiles/profile-1/test", "content_moderation.test"},
		// An API key whose id is "test" must not turn its policy's routes into
		// the dry-run permission: reading it is a read, changing it a write.
		{http.MethodGet, "/v0/management/content-moderation/word-policies/keys/test", "content_moderation.read"},
		{http.MethodPut, "/v0/management/content-moderation/word-policies/keys/test", "content_moderation.write"},
		{http.MethodDelete, "/v0/management/content-moderation/word-policies/keys/test", "content_moderation.write"},
		{http.MethodGet, "/v0/management/content-moderation/profiles/test", "content_moderation.read"},
		{http.MethodPatch, "/v0/management/content-moderation/profiles/test", "content_moderation.write"},
		{http.MethodDelete, "/v0/management/content-moderation/profiles/test", "content_moderation.write"},
		// Only a POST to the dry-run route is a dry run.
		{http.MethodGet, "/v0/management/content-moderation/word-policies/test", "content_moderation.read"},
		{http.MethodPut, "/v0/management/content-moderation/word-policies/test", "content_moderation.write"},
		// Dynamic :id segments containing oauth / model- / check must never downgrade
		// write routes into auth_files.oauth, models.write, or proxies.test.
		{http.MethodPost, "/v0/management/proxy-pool/check", "proxies.test"},
		{http.MethodPatch, "/v0/management/proxy-pool/check", "proxies.write"},
		{http.MethodPost, "/v0/management/proxy-pool/check/adopt", "proxies.write"},
		{http.MethodPatch, "/v0/management/proxy-pool/us-oauth", "proxies.write"},
		{http.MethodPatch, "/v0/management/proxy-pool/model-us", "proxies.write"},
		{http.MethodDelete, "/v0/management/billing/plans/oauth-1", "billing.write"},
		{http.MethodDelete, "/v0/management/billing/plans/model-pro", "billing.write"},
		{http.MethodDelete, "/v0/management/content-moderation/profiles/oauth-1", "content_moderation.write"},
		{http.MethodGet, "/v0/management/force-model-prefix", "tenant_settings.read"},
		{http.MethodPut, "/v0/management/force-model-prefix", "tenant_settings.write"},
		{http.MethodGet, "/v0/management/video-generation/test/task-1", "video_generation.test"},
		{http.MethodDelete, "/v0/management/video-generation/test/task-1", "video_generation.write"},
		{http.MethodGet, "/v0/management/totally-unknown-route", ""},
	}
	for _, item := range locked {
		if got := managementhandlers.ManagementRequestPermission(item.method, item.path); got != item.want {
			t.Errorf("ManagementRequestPermission(%s,%s)=%q want %q", item.method, item.path, got, item.want)
		}
	}
}

func managementPermissionSamplePath(routePath string) string {
	// permissionForManagementRequest uses prefix/suffix heuristics; substitute
	// path params with stable sample segments.
	path := routePath
	path = strings.ReplaceAll(path, ":code", "system.config")
	path = strings.ReplaceAll(path, ":id", "sample-id")
	path = strings.ReplaceAll(path, ":name", "error.log")
	path = strings.ReplaceAll(path, ":task_id", "task-1")
	path = strings.ReplaceAll(path, ":channel", "openai")
	path = strings.ReplaceAll(path, "*id", "wildcard-id")
	return path
}

func sortedRouteKeys(routes map[string]gin.RouteInfo) []string {
	keys := make([]string, 0, len(routes))
	for key := range routes {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func diffStrings(want, got []string) []string {
	gotSet := make(map[string]struct{}, len(got))
	for _, value := range got {
		gotSet[value] = struct{}{}
	}
	var diff []string
	for _, value := range want {
		if _, ok := gotSet[value]; !ok {
			diff = append(diff, value)
		}
	}
	return diff
}

func expectedManagementRoutes() []string {
	routes := []string{
		"GET /v0/auth/me",
		"POST /v0/auth/login",
		"POST /v0/auth/logout",
		"POST /v0/auth/refresh",
		"PUT /v0/auth/password",
		"PATCH /v0/auth/profile",
		"GET /v0/portal/api-keys",
		"POST /v0/portal/api-keys",
		"GET /v0/portal/api-keys/:id/secret",
		"PATCH /v0/portal/api-keys/:id",
		"POST /v0/portal/api-keys/:id/rotate",
		"POST /v0/portal/api-keys/:id/period-spending/reset",
		"DELETE /v0/portal/api-keys/:id",
		"GET /v0/portal/key-templates",
		"POST /v0/portal/key-templates",
		"PUT /v0/portal/key-templates/:id",
		"DELETE /v0/portal/key-templates/:id",
		"GET /v0/portal/word-policy",
		"PUT /v0/portal/word-policy",
		"DELETE /v0/portal/word-policy",
		"POST /v0/portal/word-policy/validate",
		"POST /v0/portal/word-policy/test",
		"GET /v0/portal/privacy-masking/settings",
		"POST /v0/portal/privacy-masking/preview",
		"GET /v0/portal/privacy-masking/summary",
		"GET /v0/portal/privacy-masking/records",
		"GET /v0/portal/privacy-masking/records/:key",
		"GET /v0/portal/access-freezes",
		"GET /v0/portal/billing/overview",
		"POST /v0/portal/billing/orders",
		"GET /v0/portal/billing/orders",
		"GET /v0/portal/billing/orders/:order_no",
		"POST /v0/portal/auth/login",
		"POST /v0/portal/auth/logout",
		"GET /v0/portal/auth/me",
		"GET /v0/portal/auth/attempts",
		"PUT /v0/portal/auth/password",
		"POST /v0/portal/auth/refresh",
		"GET /v0/management/menus",
		"POST /v0/management/menus",
		"PATCH /v0/management/menus/:code",
		"DELETE /v0/management/menus/:code",
		"GET /v0/management/permissions",
		"GET /v0/management/roles",
		"POST /v0/management/roles",
		"PUT /v0/management/roles/:id/permissions",
		"PUT /v0/management/roles/:id/users",
		"GET /v0/management/tenants",
		"POST /v0/management/tenants",
		"PATCH /v0/management/tenants/:id",
		"DELETE /v0/management/tenants/:id",
		"PATCH /v0/management/tenants/:id/admins/:user_id",
		"POST /v0/management/tenants/:id/admins/:user_id/password",
		"GET /v0/management/users",
		"POST /v0/management/users",
		"POST /v0/management/users/:id/reset-password",
		"PATCH /v0/management/users/:id",
		"DELETE /v0/management/users/:id",
		"PUT /v0/management/users/:id/roles",
		"GET /v0/management/end-users",
		"POST /v0/management/end-users",
		"POST /v0/management/end-users/batch/permission-profile",
		"GET /v0/management/end-users/access-freezes",
		"GET /v0/management/end-users/access-freezes/strikes",
		"GET /v0/management/end-users/access-freezes/settings",
		"PUT /v0/management/end-users/access-freezes/settings",
		"POST /v0/management/end-users/access-freezes/:freeze_id/release",
		"PATCH /v0/management/end-users/:id",
		"DELETE /v0/management/end-users/:id",
		"GET /v0/management/end-users/:id/portal-access",
		"PUT /v0/management/end-users/:id/portal-access",
		"GET /v0/management/api-key-entries/:id/portal-access",
		"PUT /v0/management/api-key-entries/:id/portal-access",
		"POST /v0/management/end-users/:id/reset-password",
		"POST /v0/management/end-users/:id/daily-spending/reset",
		"POST /v0/management/end-users/:id/period-spending/reset",
		"GET /v0/management/end-users/:id/daily-spending/reset-history",
		"GET /v0/management/end-users/:id/api-keys",
		"POST /v0/management/end-users/:id/api-keys",
		"PATCH /v0/management/end-users/:id/api-keys/:key_id",
		"POST /v0/management/end-users/:id/api-keys/:key_id/rotate",
		"POST /v0/management/end-users/:id/api-keys/:key_id/daily-spending/reset",
		"POST /v0/management/end-users/:id/api-keys/:key_id/period-spending/reset",
		"GET /v0/management/end-users/:id/api-keys/:key_id/daily-spending/reset-history",
		"GET /v0/management/end-users/:id/api-keys/:key_id/secret",
		"DELETE /v0/management/end-users/:id/api-keys/:key_id",
		"POST /v0/management/end-users/:id/api-keys/:key_id/default",
		"GET /v0/management/audit-logs",
		"DELETE /v0/management/audit-logs",
		"GET /v0/management/audit-logs/:id",
		"DELETE /v0/management/audit-logs/:id",
		"GET /v0/management/ip-access/rules",
		"POST /v0/management/ip-access/rules",
		"PATCH /v0/management/ip-access/rules/:id",
		"DELETE /v0/management/ip-access/rules/:id",
		"GET /v0/management/ip-access/status",
		"GET /v0/management/ip-access/policy",
		"PUT /v0/management/ip-access/policy",
		"PATCH /v0/management/ip-access/rules",
		"GET /v0/management/auth-attempts",
		"GET /v0/management/auth-attempts/summary",
		"GET /v0/management/auth-attempts/export",
		"DELETE /v0/management/roles/:id",
		"DELETE /v0/management/ampcode/model-mappings",
		"DELETE /v0/management/ampcode/upstream-api-key",
		"DELETE /v0/management/ampcode/upstream-api-keys",
		"DELETE /v0/management/ampcode/upstream-url",
		"DELETE /v0/management/api-key-entries",
		"DELETE /v0/management/api-keys",
		"DELETE /v0/management/auth-files",
		"DELETE /v0/management/bedrock-api-key",
		"DELETE /v0/management/claude-api-key",
		"DELETE /v0/management/cline-api-key",
		"DELETE /v0/management/codex-api-key",
		"DELETE /v0/management/content-moderation/profiles/:id",
		"DELETE /v0/management/content-moderation/word-policies/keys/:id",
		"DELETE /v0/management/content-moderation/word-policies/platform",
		"DELETE /v0/management/content-moderation/word-policies/tenant",
		"DELETE /v0/management/gemini-api-key",
		"DELETE /v0/management/identity-fingerprint/account/profile",
		"DELETE /v0/management/identity-fingerprint/learned",
		"DELETE /v0/management/logs",
		"DELETE /v0/management/model-configs/*id",
		"DELETE /v0/management/oauth-excluded-models",
		"DELETE /v0/management/oauth-model-alias",
		"DELETE /v0/management/ollama-cloud-api-key",
		"DELETE /v0/management/commandcode-api-key",
		"GET /v0/management/commandcode-api-key",
		"PATCH /v0/management/commandcode-api-key",
		"POST /v0/management/commandcode-api-key/usage",
		"PUT /v0/management/commandcode-api-key",
		"DELETE /v0/management/opencode-go-api-key",
		"DELETE /v0/management/openai-compatibility",
		"DELETE /v0/management/proxy-url",
		"DELETE /v0/management/usage/logs",
		"DELETE /v0/management/vertex-api-key",
		"GET /v0/management/ai-accounts/pool-capacity",
		"GET /v0/management/ai-accounts/status",
		"GET /v0/management/ai-accounts/status-refresh/:job_id",
		"GET /v0/management/ai-accounts/usage-board",
		"POST /v0/management/ai-accounts/status-refresh",
		"GET /v0/management/alerts/events",
		"GET /v0/management/alerts/settings",
		"POST /v0/management/alerts/test",
		"PUT /v0/management/alerts/settings",
		"GET /v0/management/billing/settings",
		"PUT /v0/management/billing/settings",
		"POST /v0/management/billing/settings/test",
		"GET /v0/management/billing/plans",
		"POST /v0/management/billing/plans",
		"PATCH /v0/management/billing/plans/:id",
		"DELETE /v0/management/billing/plans/:id",
		"GET /v0/management/billing/bindings",
		"GET /v0/management/billing/targets",
		"PUT /v0/management/billing/bindings",
		"POST /v0/management/billing/bindings/:id/rotate-code",
		"DELETE /v0/management/billing/bindings/:id",
		"PATCH /v0/management/billing/entitlements",
		"GET /v0/management/billing/orders",
		"POST /v0/management/billing/orders/:order_no/sync",
		"POST /v0/management/billing/orders/:order_no/fulfill",
		"POST /v0/management/billing/orders/manual",
		"GET /v0/management/public/billing/pay/:code",
		"POST /v0/management/public/billing/pay/:code/orders",
		"GET /v0/management/public/billing/pay/:code/orders/:order_no",
		"POST /v0/management/public/billing/callback/xunhupay/:tenant_id/:channel",
		"POST /v0/management/public/billing/key/overview",
		"POST /v0/management/public/billing/key/orders",
		"POST /v0/management/public/billing/key/orders/list",
		"POST /v0/management/public/billing/key/orders/status",
		"GET /v0/management/ampcode",
		"GET /v0/management/ampcode/force-model-mappings",
		"GET /v0/management/ampcode/model-mappings",
		"GET /v0/management/ampcode/restrict-management-to-localhost",
		"GET /v0/management/ampcode/upstream-api-key",
		"GET /v0/management/ampcode/upstream-api-keys",
		"GET /v0/management/ampcode/upstream-url",
		"GET /v0/management/antigravity-auth-url",
		"GET /v0/management/anthropic-auth-url",
		"GET /v0/management/api-key-entries",
		"GET /v0/management/api-key-entries/daily-spending/reset-history",
		"GET /v0/management/api-key-permission-profiles",
		"GET /v0/management/api-keys",
		"GET /v0/management/auth-files",
		"GET /v0/management/auth-files/download",
		"GET /v0/management/auth-files/models",
		"GET /v0/management/auth-files/settings",
		"GET /v0/management/auth-files/warmup/policies",
		"GET /v0/management/auth-files/warmup/targets",
		"GET /v0/management/auth-group-model-owner-mappings",
		"GET /v0/management/auto-update/channel",
		"GET /v0/management/auto-update/enabled",
		"GET /v0/management/bedrock-api-key",
		"GET /v0/management/channel-groups",
		"GET /v0/management/claude-api-key",
		"GET /v0/management/cline-api-key",
		"GET /v0/management/cluster",
		"GET /v0/management/codex-api-key",
		"GET /v0/management/codex-auth-url",
		"GET /v0/management/codex-oauth-admission",
		"GET /v0/management/config",
		"GET /v0/management/config.yaml",
		"GET /v0/management/content-moderation/channels",
		"GET /v0/management/content-moderation/metrics",
		"GET /v0/management/content-moderation/profiles",
		"GET /v0/management/content-moderation/profiles/:id",
		"GET /v0/management/content-moderation/word-policies",
		"GET /v0/management/content-moderation/word-policies/keys/:id",
		"GET /v0/management/content-moderation/word-policies/platform",
		"GET /v0/management/content-moderation/word-policies/tenant",
		"GET /v0/management/content-moderation/word-policies/portal",
		"PUT /v0/management/content-moderation/word-policies/portal",
		"PUT /v0/management/content-moderation/word-policies/portal/users/:id",
		"GET /v0/management/content-moderation/word-policies/end-users/:id",
		"PUT /v0/management/content-moderation/word-policies/end-users/:id",
		"DELETE /v0/management/content-moderation/word-policies/end-users/:id",
		"GET /v0/management/dashboard-summary",
		"GET /v0/management/debug",
		"GET /v0/management/error-logs-max-files",
		"GET /v0/management/force-model-prefix",
		"GET /v0/management/gemini-api-key",
		"GET /v0/management/gemini-cli-auth-url",
		"GET /v0/management/get-auth-status",
		"GET /v0/management/identity-fingerprint",
		"GET /v0/management/identity-fingerprint/account",
		"GET /v0/management/identity-fingerprint/codex/recommendations",
		"GET /v0/management/iflow-auth-url",
		"GET /v0/management/image-generation/channels",
		"GET /v0/management/image-generation/size-presets",
		"GET /v0/management/image-generation/test/:task_id",
		"GET /v0/management/video-generation/models",
		"GET /v0/management/video-generation/test/:task_id",
		"GET /v0/management/kimi-auth-url",
		"GET /v0/management/latest-version",
		"GET /v0/management/logging-to-file",
		"GET /v0/management/logs",
		"GET /v0/management/logs-max-total-size-mb",
		"GET /v0/management/announcements",
		"GET /v0/management/announcements/audience",
		"POST /v0/management/announcements",
		"PUT /v0/management/announcements/:id",
		"POST /v0/management/announcements/:id/withdraw",
		"DELETE /v0/management/announcements/:id",
		"GET /v0/management/service-status",
		"GET /v0/management/quota-resets",
		"GET /v0/management/portal-access",
		"GET /v0/management/portal-appearance",
		"GET /v0/management/loop-guard",
		"GET /v0/management/loop-guard/keys/:id",
		"GET /v0/management/max-retry-interval",
		"GET /v0/management/model-configs",
		"GET /v0/management/model-definitions/:channel",
		"GET /v0/management/model-openrouter-sync",
		"GET /v0/management/model-owner-presets",
		"GET /v0/management/model-path-availability",
		"GET /v0/management/model-pricing",
		"GET /v0/management/pricing-resync-jobs",
		"GET /v0/management/models",
		"GET /v0/management/models/configured-availability",
		"GET /v0/management/models/test/:task_id",
		"GET /v0/management/models/test/options",
		"POST /v0/management/models/test",
		"GET /v0/management/oauth-excluded-models",
		"GET /v0/management/oauth-model-alias",
		"GET /v0/management/observability/metrics",
		"PUT /v0/management/observability/metrics",
		"POST /v0/management/observability/metrics/token",
		"GET /v0/management/ollama-cloud-api-key",
		"GET /v0/management/opencode-go-api-key",
		"GET /v0/management/openai-compatibility",
		"POST /v0/management/payload-rules/dry-run",
		"GET /v0/management/proxy-pool",
		"GET /v0/management/proxy-pool/egress-status",
		"GET /v0/management/proxy-url",
		"GET /v0/management/public/ping",
		"GET /v0/management/public/usage",
		"GET /v0/management/public/usage/chart-data",
		"GET /v0/management/public/usage/logs",
		"GET /v0/management/public/usage/logs/:id/content",
		"GET /v0/management/qwen-auth-url",
		"GET /v0/management/quota-exceeded/switch-preview-model",
		"GET /v0/management/quota-exceeded/switch-project",
		"GET /v0/management/request-error-logs",
		"GET /v0/management/request-error-logs/:name",
		"GET /v0/management/request-log",
		"GET /v0/management/request-log-storage/store-content",
		"GET /v0/management/request-log-storage/status",
		"GET /v0/management/request-log-by-id/:id",
		"GET /v0/management/request-retry",
		"GET /v0/management/routing-config",
		"GET /v0/management/routing-config/virtual-models",
		"GET /v0/management/routing-simulation",
		"GET /v0/management/routing/strategy",
		"GET /v0/management/system-stats",
		"GET /v0/management/system-stats/ws",
		"GET /v0/management/update/check",
		"GET /v0/management/update/current",
		"GET /v0/management/update/events",
		"GET /v0/management/update/progress",
		"GET /v0/management/usage",
		"GET /v0/management/usage/auth-file-group-trend",
		"GET /v0/management/usage/auth-file-trend",
		"GET /v0/management/usage/chart-data",
		"GET /v0/management/usage/daily-consumers",
		"GET /v0/management/usage/entity-stats",
		"GET /v0/management/usage/export",
		"GET /v0/management/usage/logs",
		"GET /v0/management/usage/logs/:id/content",
		"GET /v0/management/usage/logs/:id/egress",
		"GET /v0/management/usage/monitor/in-flight",
		"GET /v0/management/usage/monitor/overview",
		"GET /v0/management/usage/monitor/realtime",
		"GET /v0/management/usage-statistics-enabled",
		"GET /v0/management/vertex-api-key",
		"GET /v0/management/xai-auth-url",
		"GET /v0/management/ws-auth",
		"PATCH /v0/management/ampcode/force-model-mappings",
		"PATCH /v0/management/ampcode/model-mappings",
		"PATCH /v0/management/ampcode/restrict-management-to-localhost",
		"PATCH /v0/management/ampcode/upstream-api-key",
		"PATCH /v0/management/ampcode/upstream-api-keys",
		"PATCH /v0/management/ampcode/upstream-url",
		"PATCH /v0/management/api-key-entries",
		"PATCH /v0/management/api-keys",
		"PATCH /v0/management/auth-files/fields",
		"PATCH /v0/management/auth-files/status",
		"PATCH /v0/management/auth-group-model-owner-mappings",
		"PATCH /v0/management/auto-update/channel",
		"PATCH /v0/management/auto-update/enabled",
		"PATCH /v0/management/bedrock-api-key",
		"PATCH /v0/management/claude-api-key",
		"PATCH /v0/management/cline-api-key",
		"PATCH /v0/management/codex-api-key",
		"PATCH /v0/management/content-moderation/channel-bindings",
		"PATCH /v0/management/content-moderation/profiles/:id",
		"PATCH /v0/management/debug",
		"PATCH /v0/management/error-logs-max-files",
		"PATCH /v0/management/force-model-prefix",
		"PATCH /v0/management/gemini-api-key",
		"PATCH /v0/management/logging-to-file",
		"PATCH /v0/management/logs-max-total-size-mb",
		"PATCH /v0/management/max-retry-interval",
		"PATCH /v0/management/oauth-excluded-models",
		"PATCH /v0/management/oauth-model-alias",
		"PATCH /v0/management/ollama-cloud-api-key",
		"PATCH /v0/management/opencode-go-api-key",
		"PATCH /v0/management/openai-compatibility",
		"PATCH /v0/management/proxy-pool/:id",
		"PATCH /v0/management/proxy-url",
		"PATCH /v0/management/quota-exceeded/switch-preview-model",
		"PATCH /v0/management/quota-exceeded/switch-project",
		"PATCH /v0/management/request-log",
		"PATCH /v0/management/request-log-storage/store-content",
		"PATCH /v0/management/request-retry",
		"PATCH /v0/management/routing/strategy",
		"PATCH /v0/management/usage-statistics-enabled",
		"PATCH /v0/management/vertex-api-key",
		"PATCH /v0/management/ws-auth",
		"POST /v0/management/api-call",
		"POST /v0/management/content-moderation/profiles",
		"POST /v0/management/content-moderation/profiles/:id/test",
		"POST /v0/management/content-moderation/word-policies/test",
		"GET /v0/management/content-moderation/secret-masking",
		"PUT /v0/management/content-moderation/secret-masking",
		"GET /v0/management/privacy-masking/settings",
		"PUT /v0/management/privacy-masking/settings",
		"POST /v0/management/privacy-masking/preview",
		"GET /v0/management/privacy-masking/summary",
		"GET /v0/management/privacy-masking/records",
		"GET /v0/management/privacy-masking/records/:key",
		"DELETE /v0/management/privacy-masking/records",
		"POST /v0/management/content-moderation/word-policies/validate",
		"POST /v0/management/api-key-entries/daily-spending/reset",
		"POST /v0/management/api-key-entries/period-spending/reset",
		"POST /v0/management/auth-files",
		"POST /v0/management/auth-files/model-cooldown/clear",
		"POST /v0/management/auth-files/reset-credit",
		"POST /v0/management/auth-files/warmup/batch",
		"POST /v0/management/auth-files/warmup/policies",
		"POST /v0/management/auth-files/warmup/run",
		"POST /v0/management/iflow-auth-url",
		"POST /v0/management/image-generation/test",
		"POST /v0/management/model-configs",
		"POST /v0/management/model-openrouter-sync/run",
		"POST /v0/management/oauth-callback",
		"POST /v0/management/oauth-import/anthropic-session",
		"POST /v0/management/oauth-import/antigravity-refresh-token",
		"POST /v0/management/oauth-import/codex-refresh-token",
		"POST /v0/management/oauth-import/xai-sso",
		"POST /v0/management/cline-api-key/usage",
		"POST /v0/management/ollama-cloud-api-key/usage",
		"POST /v0/management/opencode-go-api-key/usage",
		"POST /v0/management/proxy-pool/check",
		"POST /v0/management/proxy-pool/:id/adopt",
		"POST /v0/management/public/usage",
		"POST /v0/management/public/service-status",
		"POST /v0/management/public/announcements",
		"POST /v0/management/public/quota-resets",
		"POST /v0/management/public/reset-periods",
		"POST /v0/management/public/usage/chart-data",
		"POST /v0/management/public/usage/logs",
		"POST /v0/management/public/usage/logs/:id/content",
		"POST /v0/management/public/usage/summary",
		"POST /v0/management/quota/clear-status",
		"POST /v0/management/quota/reconcile",
		"POST /v0/management/usage/auth-file-quota-snapshot",
		"POST /v0/management/usage/import",
		"POST /v0/management/update/apply",
		"POST /v0/management/vertex/import",
		"POST /v0/management/video-generation/test",
		"PUT /v0/management/auth-files/sharing",
		"PUT /v0/management/proxy-pool/:id/sharing",
		"PUT /v0/management/ampcode/force-model-mappings",
		"PUT /v0/management/ampcode/model-mappings",
		"PUT /v0/management/ampcode/restrict-management-to-localhost",
		"PUT /v0/management/ampcode/upstream-api-key",
		"PUT /v0/management/ampcode/upstream-api-keys",
		"PUT /v0/management/ampcode/upstream-url",
		"PUT /v0/management/api-key-entries",
		"PUT /v0/management/api-key-permission-profiles",
		"PUT /v0/management/api-keys",
		"PUT /v0/management/auto-update/channel",
		"PUT /v0/management/auto-update/enabled",
		"PUT /v0/management/bedrock-api-key",
		"PUT /v0/management/claude-api-key",
		"PUT /v0/management/cline-api-key",
		"PUT /v0/management/codex-api-key",
		"PUT /v0/management/codex-oauth-admission",
		"PUT /v0/management/content-moderation/word-policies/keys/:id",
		"PUT /v0/management/content-moderation/word-policies/platform",
		"PUT /v0/management/content-moderation/word-policies/tenant",
		"PUT /v0/management/config.yaml",
		"PUT /v0/management/debug",
		"PUT /v0/management/error-logs-max-files",
		"PUT /v0/management/force-model-prefix",
		"PUT /v0/management/gemini-api-key",
		"PUT /v0/management/identity-fingerprint",
		"PUT /v0/management/identity-fingerprint/account/policy",
		"PUT /v0/management/image-generation/size-presets",
		"PUT /v0/management/logging-to-file",
		"PUT /v0/management/logs-max-total-size-mb",
		"PUT /v0/management/service-status",
		"PUT /v0/management/portal-access",
		"PUT /v0/management/portal-appearance",
		"PUT /v0/management/loop-guard",
		"PUT /v0/management/loop-guard/keys/:id",
		"PUT /v0/management/max-retry-interval",
		"PUT /v0/management/model-configs/*id",
		"PUT /v0/management/model-openrouter-sync",
		"PUT /v0/management/model-owner-presets",
		"PUT /v0/management/model-pricing",
		"PUT /v0/management/oauth-excluded-models",
		"PUT /v0/management/oauth-model-alias",
		"PUT /v0/management/ollama-cloud-api-key",
		"PUT /v0/management/opencode-go-api-key",
		"PUT /v0/management/openai-compatibility",
		"PUT /v0/management/proxy-pool",
		"PUT /v0/management/proxy-url",
		"PUT /v0/management/quota-exceeded/switch-preview-model",
		"PUT /v0/management/quota-exceeded/switch-project",
		"PUT /v0/management/request-log",
		"PUT /v0/management/request-log-storage/store-content",
		"PUT /v0/management/request-retry",
		"PUT /v0/management/routing-config",
		"PUT /v0/management/routing-config/virtual-models",
		"PUT /v0/management/routing/strategy",
		"PUT /v0/management/usage-statistics-enabled",
		"PUT /v0/management/vertex-api-key",
		"PUT /v0/management/ws-auth",
	}
	slices.Sort(routes)
	return routes
}

func TestManagementRoutesApplySecurityHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)

	engine := gin.New()
	RegisterManagement(engine, &managementhandlers.Handler{}, ManagementOptions{})

	req := httptest.NewRequest(http.MethodGet, "/v0/management/config", nil)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	if got := rec.Header().Get("Cache-Control"); got != "no-store, private, max-age=0" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q", got)
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q", got)
	}
}
