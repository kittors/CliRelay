// Package management provides the management API handlers and middleware
// for configuring the server and managing auth files.
package management

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/alerting"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/billing"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/contentmoderation"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/loopguard"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/aiaccountstatus"
	imagegeneration "github.com/router-for-me/CLIProxyAPI/v6/internal/management/imagegeneration"
	settingsstore "github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/store"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/warmup"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/observability"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quotareset"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/servicestatus"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/signup"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	sdkaccess "github.com/router-for-me/CLIProxyAPI/v6/sdk/access"
	sdkAuth "github.com/router-for-me/CLIProxyAPI/v6/sdk/auth"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/egressbreaker"
)

// Handler aggregates config reference, persistence path and helpers.
type Handler struct {
	cfg                  *config.Config
	configFilePath       string
	mu                   sync.Mutex
	loginThrottle        *loginThrottle
	auditRepeat          *auditRepeatLimiter
	authManager          *coreauth.Manager
	usageStats           *usage.RequestStatistics
	tokenStore           coreauth.Store
	localPassword        string
	allowRemoteOverride  bool
	envSecret            string
	logDir               string
	postAuthHook         coreauth.PostAuthHook
	onConfigMutated      func(*config.Config)
	onModelConfigMutated func(tenantID string)
	startTime            time.Time
	accessManager        *sdkaccess.Manager
	trendCacheMu         sync.Mutex
	trendCache           map[string]trendCacheEntry
	systemStatsCacheMu   sync.Mutex
	systemStatsCache     systemStatsCacheEntry
	imageGeneration      *imagegeneration.Service
	videoGeneration      *imagegeneration.Service
	modelTest            *imagegeneration.Service
	identityService      *identity.Service
	aiAccountStatus      *aiaccountstatus.Service
	statusScheduler      *aiaccountstatus.Scheduler
	warmupSvc            *warmup.Service
	// alertService serves the /alerts routes, alertEngine evaluates the rules in
	// the background and alertSender delivers for both. All three are built on
	// first use (see alerts_bootstrap.go).
	alertService *alerting.Service
	alertEngine  *alerting.Engine
	alertSender  *alerting.Dispatcher
	// stopRewards ends the loop that gives invite rewards (see invite_rules.go).
	stopRewards context.CancelFunc
	// poolCache keeps GET /ai-accounts/pool-capacity answers for a few seconds
	// (see pool_capacity.go).
	poolCache poolCapacityCache
	// statusCache does the same for the service status the portal reads (see
	// service_status.go).
	statusCache tenantAnswerCache[servicestatus.Status]
	// resetCache does it for the Codex quota resets, and resetWatcher reads the
	// page that announces them (see quota_resets.go).
	resetCache   tenantAnswerCache[quotaResetFacts]
	resetWatcher *quotareset.Watcher
	// boardCache and consumerCache do it for the two halves of the usage board,
	// per tenant and number of days (see usage_board.go).
	boardCache    tenantAnswerCache[aiaccountstatus.UsageBoard]
	consumerCache tenantAnswerCache[consumerDaysResponse]
	// importKinds overrides the credential-import exchanges in tests; nil uses
	// the package defaults that build real upstream clients.
	importKinds map[string]credentialImportKind
	// metrics overrides the process-wide metrics exporter in tests.
	metrics *observability.Exporter
	// egress overrides the process-wide egress breaker in tests.
	egress *egressbreaker.Breaker
	// routingSimulator runs GET /routing-simulation; nil until the API server
	// sets it, and the endpoint answers 503 until then.
	routingSimulator RoutingSimulator
	// loopGuard overrides the process-wide loop protection settings in tests.
	loopGuard *loopguard.Registry
	// secretMasking overrides the process-wide secret masking settings in tests.
	secretMasking *contentmoderation.SecretMaskingRegistry
	// billingSvc serves tenant payment settings, plans, bindings, orders and XunhuPay webhooks.
	billingSvc *billing.Service
	// signupSvc opens portal accounts for people who register themselves.
	signupSvc *signup.Service
}

type trendCacheEntry struct {
	expiresAt time.Time
	payload   any
}

// NewHandler creates a new management handler instance.
func NewHandler(cfg *config.Config, configFilePath string, manager *coreauth.Manager) *Handler {
	envSecret, _ := os.LookupEnv("MANAGEMENT_PASSWORD")
	envSecret = strings.TrimSpace(envSecret)
	// IP access control follows database availability, not one startup path: any
	// caller that assembles the management API itself must get a working registry
	// rather than 503 on every rule endpoint.
	ensureIPAccessRuntime(cfg)
	ensureObservabilityRuntime()
	// Same for the loop protection and secret masking settings the inference
	// path reads.
	settingsstore.AttachLoopGuardSettings()
	settingsstore.AttachSecretMaskingSettings()

	h := &Handler{
		cfg:                 cfg,
		configFilePath:      configFilePath,
		loginThrottle:       newLoginThrottle(throttlePoliciesFromConfig(cfg)),
		auditRepeat:         newAuditRepeatLimiter(auditRepeatWindow, auditRepeatIdleTTL),
		authManager:         manager,
		usageStats:          usage.GetRequestStatistics(),
		tokenStore:          sdkAuth.GetTokenStore(),
		allowRemoteOverride: envSecret != "",
		envSecret:           envSecret,
		startTime:           time.Now(),
		trendCache:          make(map[string]trendCacheEntry),
	}
	h.imageGeneration = h.newImageGenerationService()
	h.videoGeneration = h.newVideoGenerationService()
	h.modelTest = h.newModelTestService()
	return h
}

func (h *Handler) warmupService() *warmup.Service {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.warmupSvc == nil {
		h.warmupSvc = warmup.NewService(h.cfg, h.authManager)
		if store := sharedWarmupPolicyStore(); store != nil {
			h.warmupSvc.SetPolicyStore(store)
		}
		h.warmupSvc.Start()
	}
	return h.warmupSvc
}

func (h *Handler) newImageGenerationService() *imagegeneration.Service {
	if h == nil {
		return nil
	}
	return shareTaskSnapshots(imagegeneration.NewService(func(ctx context.Context, tenantID string, payload []byte, alt string) ([]byte, error) {
		return h.executeImageGenerationTestForTenant(ctx, tenantID, payload, alt)
	}, imageGenerationSystemAPIKey), jobKindImageGenerationTest)
}

func (h *Handler) ensureImageGenerationService() *imagegeneration.Service {
	if h == nil || h.authManager == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.imageGeneration == nil {
		h.imageGeneration = h.newImageGenerationService()
	}
	return h.imageGeneration
}

func (h *Handler) ensureVideoGenerationService() *imagegeneration.Service {
	if h == nil || h.authManager == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.videoGeneration == nil {
		h.videoGeneration = h.newVideoGenerationService()
	}
	return h.videoGeneration
}

// Close stops background cleanup workers owned by the management handler.
func (h *Handler) Close() {
	if h == nil {
		return
	}
	h.loginThrottle.close()
	h.stopAccountStatusScheduler()
	h.stopWarmupScheduler()
	h.stopAlertEngine()
	h.stopQuotaResetWatcher()
	h.stopInviteRewards()
}

// NewHandler creates a new management handler instance.
func NewHandlerWithoutConfigFilePath(cfg *config.Config, manager *coreauth.Manager) *Handler {
	return NewHandler(cfg, "", manager)
}

// SetConfig updates the in-memory config reference when the server hot-reloads.
func (h *Handler) SetConfig(cfg *config.Config) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.cfg = cfg
	// Recreate lazily so provider probes use the new proxy/TLS/runtime config.
	h.aiAccountStatus = nil
	h.mu.Unlock()
	ensureIPAccessRuntime(cfg)
	// Throttle thresholds are part of the reloadable config, so a limit raised in
	// config.yaml has to take effect without a restart — otherwise the documented
	// escape hatch for an over-tight limit is "restart the server". Panel-set
	// overrides are re-applied on top, or a config reload would silently revert
	// them while the panel kept displaying them as active.
	h.loginThrottle.setPolicies(overlayThrottleOverride(throttlePoliciesFromConfig(cfg), storedThrottleOverride()))
	// Interval and on/off are reloadable for the same reason: turning the probe
	// down must not require a restart.
	h.StartAccountStatusScheduler()
}

// SetAuthManager updates the auth manager reference used by management endpoints.
func (h *Handler) SetAuthManager(manager *coreauth.Manager) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.authManager = manager
	// Recreate lazily so tenant auth selection never uses the replaced manager.
	h.aiAccountStatus = nil
	h.mu.Unlock()
	h.ensureImageGenerationService()
}

func (h *Handler) SetConfigMutatedHook(fn func(*config.Config)) { h.onConfigMutated = fn }

func (h *Handler) SetModelConfigMutatedHook(fn func(tenantID string)) { h.onModelConfigMutated = fn }

// SetAccessManager wires the request authentication access manager so management writes
// (such as API key channel/model restrictions) can be applied immediately at runtime.
func (h *Handler) SetAccessManager(manager *sdkaccess.Manager) { h.accessManager = manager }

// SetUsageStatistics allows replacing the usage statistics reference.
func (h *Handler) SetUsageStatistics(stats *usage.RequestStatistics) { h.usageStats = stats }

// SetLocalPassword configures the runtime-local password accepted for localhost requests.
func (h *Handler) SetLocalPassword(password string) { h.localPassword = password }

// SetLogDirectory updates the directory where main.log should be looked up.
func (h *Handler) SetLogDirectory(dir string) {
	if dir == "" {
		return
	}
	if !filepath.IsAbs(dir) {
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
	}
	h.logDir = dir
}

// SetPostAuthHook registers a hook to be called after auth record creation but before persistence.
func (h *Handler) SetPostAuthHook(hook coreauth.PostAuthHook) {
	h.postAuthHook = hook
}

// Middleware enforces access control for management endpoints.
// The implementation lives in middleware_auth.go, where the step order that
// keeps the ban check ahead of every secret comparison is documented.
func (h *Handler) Middleware() gin.HandlerFunc {
	return h.managementAuthMiddleware
}

// resolveSessionToken returns a user-session token for management auth.
// Prefer Authorization Bearer; for WebSocket handshakes only, also accept ?token=cps_*.
func resolveSessionToken(c *gin.Context) string {
	if token := bearerToken(c); strings.HasPrefix(token, "cps_") {
		return token
	}
	if !shouldReadManagementTokenFromQuery(c) {
		return ""
	}
	if token := strings.TrimSpace(c.Query("token")); strings.HasPrefix(token, "cps_") {
		return token
	}
	return ""
}

// authenticateSessionToken validates a cps_* identity session and enforces RBAC + tenant scope.
// Returns false when the request was already aborted with an error response.
func (h *Handler) authenticateSessionToken(c *gin.Context, token string) bool {
	service := h.identity()
	if service == nil {
		abortError(c, http.StatusServiceUnavailable, "identity_unavailable", "身份认证服务尚未初始化，请稍后重试或检查数据库配置")
		return false
	}
	principal, err := service.Authenticate(c.Request.Context(), token, c.GetHeader("X-Effective-Tenant-ID"))
	if err != nil {
		identityError(c, err)
		return false
	}
	if principal.User.MustChangePassword {
		abortError(c, http.StatusForbidden, "password_change_required", "当前账号首次登录或密码已重置，必须先修改密码后才能继续访问管理接口")
		return false
	}
	// Prefer Gin's matched route template (e.g. /v0/management/proxy-pool/:id)
	// so caller-controlled path parameter values cannot influence RBAC or scope matching.
	routePath := c.FullPath()
	if routePath == "" {
		routePath = c.Request.URL.Path
	}
	permission := permissionForManagementRequest(c.Request.Method, routePath)
	if !principalHasManagementRequestPermission(principal, c.Request.Method, routePath, permission) {
		identityError(c, identity.ErrPermissionDenied)
		h.recordManagementDenial(c, principal, denialPermission)
		return false
	}
	// Some runtime/config stores remain process-global. Business-tenant sessions
	// may only use fully tenant-scoped routes. Platform super-admins keep access
	// after tenant switch so ops pages like /logs still work under an effective
	// business tenant.
	if deniesTenantResourceScope(principal, routePath) {
		abortError(c, http.StatusForbidden, "tenant_resource_scope_unavailable", "当前租户工作区未开放该全局/系统级资源接口，请切换至系统管理员或对应权限范围后重试")
		h.recordManagementDenial(c, principal, denialTenantScope)
		return false
	}
	c.Set(managementPrincipalKey, principal)
	h.nextWithManagementAudit(c)
	return true
}

// persist stores the settings the live config changed, each checked against
// the version this node loaded, and reloads the runtime. Handlers that edit
// the live config in place use it; new code edits a fresh copy through
// mutateSystemConfig instead.
func (h *Handler) persist(c *gin.Context) bool {
	h.mu.Lock()
	cfg := h.cfg
	mutated := h.onConfigMutated
	_, err := settingsstore.CommitLiveConfig(c.Request.Context(), cfg, h.configFilePath, requestVersion(c))
	h.mu.Unlock()
	if err != nil {
		writeConfigSaveError(c, "保存系统配置", err)
		return false
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
	if mutated != nil {
		mutated(cfg)
	}
	return true
}

// persistNodeLocal writes config.yaml for the settings that stay per node
// (auto-update) and reloads the runtime.
func (h *Handler) persistNodeLocal(c *gin.Context) bool {
	h.mu.Lock()
	cfg := h.cfg
	mutated := h.onConfigMutated
	err := settingsstore.SaveNodeLocalConfig(cfg, h.configFilePath)
	h.mu.Unlock()
	if err != nil {
		writeInternalError(c, "保存节点本地配置", err)
		return false
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
	if mutated != nil {
		mutated(cfg)
	}
	return true
}

func (h *Handler) saveConfigFile() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return settingsstore.SaveConfig(h.cfg, h.configFilePath)
}

// persistDerivedSetting applies a derived change (for example renaming a
// channel wherever it is referenced) to the stored value of key, retrying on
// concurrent writes, and adopts the result into the live config.
func (h *Handler) persistDerivedSetting(key string, mutate func(*config.Config) bool) error {
	if !settingsstore.StoreAvailable() {
		return nil
	}
	h.mu.Lock()
	var base config.Config
	if h.cfg != nil {
		base = *h.cfg
	}
	h.mu.Unlock()
	stored, changed, err := usage.UpdateRuntimeSetting(context.Background(), &base, identity.SystemTenantID, key, mutate)
	if err != nil || !changed {
		return err
	}
	h.mu.Lock()
	if h.cfg != nil {
		settingsstore.AdoptKeys(h.cfg, stored, key)
	}
	h.mu.Unlock()
	return nil
}

// Helper methods for simple types. They edit a fresh copy of the system
// configuration; see mutateSystemConfig.
func (h *Handler) updateBoolField(c *gin.Context, set func(*config.Config, bool)) {
	var body struct {
		Value *bool `json:"value"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	if body.Value == nil {
		writeMissingFieldError(c, "value", "请提供布尔类型的 value 字段")
		return
	}
	h.mutateSystemConfig(c, func(cfg *config.Config) error { set(cfg, *body.Value); return nil })
}

func (h *Handler) updateIntField(c *gin.Context, set func(*config.Config, int)) {
	var body struct {
		Value *int `json:"value"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	if body.Value == nil {
		writeMissingFieldError(c, "value", "请提供整数类型的 value 字段")
		return
	}
	h.mutateSystemConfig(c, func(cfg *config.Config) error { set(cfg, *body.Value); return nil })
}

func (h *Handler) updateStringField(c *gin.Context, set func(*config.Config, string)) {
	var body struct {
		Value *string `json:"value"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	if body.Value == nil {
		writeMissingFieldError(c, "value", "请提供字符串类型的 value 字段")
		return
	}
	h.mutateSystemConfig(c, func(cfg *config.Config) error { set(cfg, *body.Value); return nil })
}
