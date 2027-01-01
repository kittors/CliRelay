package management

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	serviceapp "github.com/router-for-me/CLIProxyAPI/v6/internal/app/service"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/configsync"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/runtimeconfig"
	settingsstore "github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/store"
)

const configVersionContextKey = "management.config_version"

// configConflictMessage is shown to the operator as is; the panel keys its own
// wording on the error code.
const configConflictMessage = "数据已被其他节点修改，请刷新 (configuration was modified by another node or administrator; refresh and retry)"

// CaptureConfigVersion remembers the version a write request says it edited:
// the If-Match header, or else a top-level "version" field of a JSON object
// body. The body is restored for the handler. The version is optional so that
// panels predating versioning keep working with last-writer-wins semantics.
func CaptureConfigVersion() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c == nil || c.Request == nil {
			return
		}
		switch c.Request.Method {
		case http.MethodPut, http.MethodPatch, http.MethodPost, http.MethodDelete:
		default:
			c.Next()
			return
		}
		if version, ok := parseConfigVersion(c.GetHeader("If-Match")); ok {
			c.Set(configVersionContextKey, version)
			c.Next()
			return
		}
		contentType := strings.ToLower(c.ContentType())
		if c.Request.Body == nil || (contentType != "" && contentType != "application/json") {
			c.Next()
			return
		}
		data, err := io.ReadAll(c.Request.Body)
		var rest io.Reader = bytes.NewReader(data)
		if err != nil {
			// Hand the handler the same failure it would have hit reading.
			rest = io.MultiReader(rest, errorReader{err: err})
		}
		c.Request.Body = io.NopCloser(rest)
		if err == nil {
			if version, ok := bodyConfigVersion(data); ok {
				c.Set(configVersionContextKey, version)
			}
		}
		c.Next()
	}
}

type errorReader struct{ err error }

func (r errorReader) Read([]byte) (int, error) { return 0, r.err }

// parseConfigVersion accepts `3`, `"3"` and `W/"3"`.
func parseConfigVersion(raw string) (int64, bool) {
	raw = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "W/"))
	raw = strings.Trim(raw, `"`)
	if raw == "" {
		return 0, false
	}
	version, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || version < 0 {
		return 0, false
	}
	return version, true
}

func bodyConfigVersion(data []byte) (int64, bool) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return 0, false
	}
	var body struct {
		Version json.RawMessage `json:"version"`
	}
	if err := json.Unmarshal(trimmed, &body); err != nil || len(body.Version) == 0 {
		return 0, false
	}
	return parseConfigVersion(string(body.Version))
}

// requestVersion returns the version the client edited, or nil when it sent
// none.
func requestVersion(c *gin.Context) *int64 {
	if c == nil {
		return nil
	}
	if value, ok := c.Get(configVersionContextKey); ok {
		if version, ok := value.(int64); ok {
			return &version
		}
	}
	return nil
}

// requestExpectedVersion is the version a whole-value replacement is checked
// against: the client's, or none at all for clients that send none.
func requestExpectedVersion(c *gin.Context) int64 {
	if version := requestVersion(c); version != nil {
		return *version
	}
	return configsync.AnyVersion
}

// writeConfigConflict answers a version conflict with 409 and reports whether
// err was one.
func writeConfigConflict(c *gin.Context, err error) bool {
	if !errors.Is(err, configsync.ErrVersionConflict) {
		return false
	}
	details := gin.H{}
	var conflict *configsync.ConflictError
	if errors.As(err, &conflict) {
		details = gin.H{"domain": conflict.Domain, "key": conflict.Key, "expected_version": conflict.Expected, "current_version": conflict.Current}
	}
	c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "config_version_conflict", "message": configConflictMessage, "details": details}})
	return true
}

// writeConfigSaveError answers a failed configuration write.
func writeConfigSaveError(c *gin.Context, what string, err error) {
	if writeConfigConflict(c, err) {
		return
	}
	writeInternalError(c, what, err)
}

// freshConfig returns a copy of the configuration of tenantID whose runtime
// settings were just read from the database. Management edits apply to this
// copy, never to the live config, so they start from the stored values even
// when this node has not heard of another node's change yet.
func (h *Handler) freshConfig(tenantID string) *config.Config {
	h.mu.Lock()
	var base config.Config
	if h.cfg != nil {
		base = *h.cfg
	}
	h.mu.Unlock()
	return settingsstore.FreshConfig(&base, tenantID)
}

// mutateSystemConfig applies a management edit to a fresh copy of the system
// configuration, stores the settings it changed against the versions it read
// and then makes them live. A mutate error is answered with 400.
func (h *Handler) mutateSystemConfig(c *gin.Context, mutate func(*config.Config) error) bool {
	if !settingsstore.StoreAvailable() {
		return h.mutateLiveConfigFile(c, mutate)
	}
	cfg := h.freshConfig(identity.SystemTenantID)
	if err := mutate(cfg); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_config_change", "配置更新校验失败："+err.Error())
		return false
	}
	return h.commitConfig(c, identity.SystemTenantID, cfg)
}

// mutateLiveConfigFile is the path without a database, where config.yaml is
// the store: edit the live config, write the file, and undo the edit when the
// write fails so memory never runs ahead of what was saved.
func (h *Handler) mutateLiveConfigFile(c *gin.Context, mutate func(*config.Config) error) bool {
	h.mu.Lock()
	if h.cfg == nil {
		h.cfg = &config.Config{}
	}
	previous := *h.cfg
	err := mutate(h.cfg)
	if err != nil {
		*h.cfg = previous
		h.mu.Unlock()
		writeError(c, http.StatusBadRequest, "invalid_config_change", "配置更新校验失败："+err.Error())
		return false
	}
	if saveErr := settingsstore.SaveConfig(h.cfg, h.configFilePath); saveErr != nil {
		*h.cfg = previous
		h.mu.Unlock()
		writeInternalError(c, "保存配置文件", saveErr)
		return false
	}
	cfg := h.cfg
	mutated := h.onConfigMutated
	h.mu.Unlock()
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
	if mutated != nil {
		mutated(cfg)
	}
	return true
}

// commitRequestConfig commits cfg, the fresh copy the request edited, for the
// request's effective tenant.
func (h *Handler) commitRequestConfig(c *gin.Context, cfg *config.Config) bool {
	return h.commitConfig(c, effectiveTenantID(c), cfg)
}

// commitConfig stores the settings cfg changed for tenantID and makes them
// live on this node. Other nodes learn about it from the event the write
// published.
func (h *Handler) commitConfig(c *gin.Context, tenantID string, cfg *config.Config) bool {
	keys, err := settingsstore.CommitTenantConfig(c.Request.Context(), tenantID, cfg, requestVersion(c), h.configFilePath)
	if err != nil {
		writeConfigSaveError(c, "failed to save config", err)
		return false
	}
	response := gin.H{"status": "ok"}
	if len(keys) == 1 {
		setVersionHeader(c, cfg.RuntimeSettingState().Version(keys[0]))
	}
	if tenantID != identity.SystemTenantID {
		if h.authManager != nil {
			h.authManager.SetConfigForTenant(tenantID, cfg)
			serviceapp.RebindTenantExecutors(h.cfg, h.authManager, tenantID, nil)
			for _, key := range keys {
				if runtimeconfig.ReloadScopeForKey(key) == runtimeconfig.ReloadWithModels {
					h.notifyModelsChanged(tenantID)
					break
				}
			}
		}
		c.JSON(http.StatusOK, response)
		return true
	}
	h.mu.Lock()
	if h.cfg == nil {
		h.cfg = &config.Config{}
	}
	live := h.cfg
	settingsstore.AdoptKeys(live, cfg, keys...)
	mutated := h.onConfigMutated
	h.mu.Unlock()
	if h.authManager != nil {
		h.authManager.SetConfig(live)
	}
	c.JSON(http.StatusOK, response)
	if mutated != nil {
		mutated(live)
	}
	return true
}

// requestSettingVersion is the version of key in the fresh config copy this
// request works on (see providerConfigForTenant).
func (h *Handler) requestSettingVersion(c *gin.Context, key string) int64 {
	cfg := h.providerConfigForTenant(c)
	if cfg == nil {
		return 0
	}
	return cfg.RuntimeSettingState().Version(key)
}

// setVersionHeader reports a version as the ETag of the response. Versions go
// in a header rather than the body because several of these bodies are maps
// that existing clients decode into a single value type.
func setVersionHeader(c *gin.Context, version int64) {
	c.Header("ETag", strconv.Quote(strconv.FormatInt(version, 10)))
}

// jsonWithLiveVersion answers a read of a live setting with its version.
func (h *Handler) jsonWithLiveVersion(c *gin.Context, key string, body any) {
	setVersionHeader(c, h.liveSettingVersion(key))
	c.JSON(http.StatusOK, body)
}

// jsonWithRequestVersion answers a read served from the request's fresh copy.
func (h *Handler) jsonWithRequestVersion(c *gin.Context, key string, body any) {
	setVersionHeader(c, h.requestSettingVersion(c, key))
	c.JSON(http.StatusOK, body)
}

// liveSettingVersion is the version of key this node's live config holds.
func (h *Handler) liveSettingVersion(key string) int64 {
	if h == nil {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cfg == nil {
		return 0
	}
	return h.cfg.RuntimeSettingState().Version(key)
}

// configResponse is GET /config: the sanitized config plus the version of each
// stored setting, which the panel sends back with a write to detect that
// someone else changed the setting in between.
type configResponse struct {
	*config.Config
	RuntimeSettingVersions map[string]int64   `json:"runtime-setting-versions,omitempty"`
	Capabilities           configCapabilities `json:"capabilities"`
}

// configCapabilities says which optional tools this backend has. The panel
// follows the latest codeProxy release, not this binary, so it offers a tool
// only when the backend it talks to says so.
type configCapabilities struct {
	// PayloadRulesDryRun: POST /payload-rules/dry-run.
	PayloadRulesDryRun bool `json:"payload-rules-dry-run"`
	// Alerts: the /alerts routes (settings, test send, history).
	Alerts bool `json:"alerts"`
	// PoolCapacity: GET /ai-accounts/pool-capacity.
	PoolCapacity bool `json:"pool-capacity"`
	// PrivacyMasking: the /privacy-masking routes (settings, preview, records)
	// and the portal's /v0/portal/privacy-masking.
	PrivacyMasking bool `json:"privacy-masking"`
	// NodeMetrics: GET /cluster carries each node's resource snapshot
	// (snapshot, snapshot_at), which the dashboard's node view shows.
	NodeMetrics bool `json:"node-metrics"`
	// Billing: the /billing routes (settings, plans, target bindings, orders,
	// portal self-service checkout and XunhuPay webhooks).
	Billing bool `json:"billing"`
	// ServiceStatus: the /service-status routes (what the portal shows about the
	// service) and /v0/management/public/service-status.
	ServiceStatus bool `json:"service-status"`
	// PortalAccess: GET/PUT /portal-access (which portal features each permission
	// profile gets) and portal_features in GET /v0/portal/auth/me.
	PortalAccess bool `json:"portal-access"`
	// PortalFeatures: the switches of GET /portal-access are the only ones (the
	// service status has none of its own any more), a permission profile carries
	// its exceptions as portal-features, and GET /end-users/:id/portal-access says
	// what one user gets.
	PortalFeatures bool `json:"portal-features"`
	// PortalSubjects: a single portal account and a single API key have portal
	// switches of their own (PUT /end-users/:id/portal-access, GET and PUT
	// /api-key-entries/:id/portal-access), and the switches include which of their
	// own figures the users see.
	PortalSubjects bool `json:"portal-subjects"`
	// PortalAppearance: GET/PUT /portal-appearance, and the look in
	// GET /v0/portal/auth/me and the public usage summary.
	PortalAppearance bool `json:"portal-appearance"`
	// PortalKeys: the lookup of an API key has switches and a look to itself
	// (key_default in /portal-access, key in /portal-appearance, features in the
	// public usage summary), and the models and setup-guide features exist.
	PortalKeys bool `json:"portal-keys"`
	// Announcements: /announcements and /v0/management/public/announcements. The
	// notice of /service-status is read-only since.
	Announcements bool `json:"announcements"`
	// Tutorials: the /tutorials routes and /v0/management/public/tutorials. The
	// setup-guide switch of /portal-access has a page behind it since.
	Tutorials bool `json:"tutorials"`
	// QuotaResets: GET /quota-resets and /v0/management/public/quota-resets.
	QuotaResets bool `json:"quota-resets"`
	// Registration: the /registration routes (sign-up settings, mail channel, invite
	// codes, records) and the portal's /v0/portal/registration.
	Registration bool `json:"registration"`
}

// currentCapabilities is what this build declares, in GET /config and in
// GET /v0/auth/me.
func currentCapabilities() configCapabilities {
	return configCapabilities{PayloadRulesDryRun: true, Alerts: true, PoolCapacity: true, PrivacyMasking: true, NodeMetrics: true, Billing: true, ServiceStatus: true, PortalAccess: true, PortalFeatures: true, PortalSubjects: true, PortalAppearance: true, PortalKeys: true, Announcements: true, Tutorials: true, QuotaResets: true, Registration: true}
}

func newConfigResponse(cfg *config.Config, versions map[string]int64) configResponse {
	return configResponse{
		Config:                 cfg,
		RuntimeSettingVersions: versions,
		Capabilities:           currentCapabilities(),
	}
}

// WithLiveConfig runs fn with this node's live configuration while holding the
// handler lock. Cluster reloads use it to apply, in place, a change another
// node made, the same way this node's handlers apply their own.
func (h *Handler) WithLiveConfig(fn func(*config.Config)) {
	if h == nil || fn == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cfg == nil {
		return
	}
	fn(h.cfg)
}
