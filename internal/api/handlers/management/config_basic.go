package management

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/api/bodyutil"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/errclassify"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/runtimeconfig"
	settingsstore "github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/store"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
	log "github.com/sirupsen/logrus"
	"gopkg.in/yaml.v3"
)

const (
	latestReleaseURL       = "https://api.github.com/repos/router-for-me/CLIProxyAPI/releases/latest"
	latestReleaseUserAgent = "CLIProxyAPI"
)

func (h *Handler) GetConfig(c *gin.Context) {
	if h == nil || h.cfg == nil {
		c.JSON(200, gin.H{})
		return
	}
	tenantID := effectiveTenantID(c)
	if tenantID == identity.SystemTenantID {
		c.JSON(200, newConfigResponse(sanitizeConfigForAPI(h.cfg), h.cfg.RuntimeSettingState().Versions()))
		return
	}
	runtimeCfg := usage.BuildTenantRuntimeConfig(h.cfg, tenantID)
	tenantView := &config.Config{
		Routing:              runtimeCfg.Routing,
		ProxyPool:            runtimeCfg.ProxyPool,
		GeminiKey:            runtimeCfg.GeminiKey,
		CodexKey:             runtimeCfg.CodexKey,
		ClaudeKey:            runtimeCfg.ClaudeKey,
		BedrockKey:           runtimeCfg.BedrockKey,
		OpenCodeGoKey:        runtimeCfg.OpenCodeGoKey,
		ClineKey:             runtimeCfg.ClineKey,
		OllamaCloudKey:       runtimeCfg.OllamaCloudKey,
		CommandCodeKey:       runtimeCfg.CommandCodeKey,
		OpenAICompatibility:  runtimeCfg.OpenAICompatibility,
		VertexCompatAPIKey:   runtimeCfg.VertexCompatAPIKey,
		ClaudeHeaderDefaults: runtimeCfg.ClaudeHeaderDefaults,
		KimiHeaderDefaults:   runtimeCfg.KimiHeaderDefaults,
		CodexOAuthAdmission:  runtimeCfg.CodexOAuthAdmission,
		OAuthExcludedModels:  runtimeCfg.OAuthExcludedModels,
		OAuthModelAlias:      runtimeCfg.OAuthModelAlias,
		Payload:              runtimeCfg.Payload,
	}
	// Platform super-admins often switch into a business tenant for ops. The
	// tenant-scoped provider view must not leak other tenants' secrets, but
	// process-global runtime toggles (request-log, logging-to-file, …) still
	// apply to the host. Omitting them made the management UI default those
	// booleans to false while the process kept writing full request files.
	if principal, ok := principalFromContext(c); ok && principal.PlatformAdmin {
		copyProcessGlobalRuntimeToggles(h.cfg, tenantView)
	}
	c.JSON(200, newConfigResponse(sanitizeConfigForAPI(tenantView), runtimeCfg.RuntimeSettingState().Versions()))
}

// copyProcessGlobalRuntimeToggles copies host-wide runtime switches that the
// config panel reads/writes. Provider credentials stay tenant-scoped.
func copyProcessGlobalRuntimeToggles(src, dst *config.Config) {
	if src == nil || dst == nil {
		return
	}
	dst.SDKConfig.RequestLog = src.SDKConfig.RequestLog
	dst.SDKConfig.RequestLogStorage = src.SDKConfig.RequestLogStorage
	dst.Debug = src.Debug
	dst.LoggingToFile = src.LoggingToFile
	dst.LogsMaxTotalSizeMB = src.LogsMaxTotalSizeMB
	dst.ErrorLogsMaxFiles = src.ErrorLogsMaxFiles
	dst.UsageStatisticsEnabled = src.UsageStatisticsEnabled
	dst.SystemStatsCacheSeconds = src.SystemStatsCacheSeconds
	dst.SystemStatsWebSocketMaxAgeSeconds = src.SystemStatsWebSocketMaxAgeSeconds
	dst.WebsocketAuth = src.WebsocketAuth
	dst.RequestRetry = src.RequestRetry
	dst.MaxRetryInterval = src.MaxRetryInterval
	dst.QuotaExceeded = src.QuotaExceeded
	dst.ForceModelPrefix = src.ForceModelPrefix
	dst.ProxyURL = src.ProxyURL
}

// maskKey masks an API key / secret, preserving first 6 and last 4 characters.
func maskKey(key string) string {
	if key == "" {
		return ""
	}
	if len(key) <= 12 {
		return "****"
	}
	return key[:6] + "****" + key[len(key)-4:]
}

// maskName masks a person's or channel's name, keeping the first rune + "***".
func maskName(name string) string {
	if name == "" {
		return ""
	}
	runes := []rune(name)
	if len(runes) <= 1 {
		return "***"
	}
	return string(runes[0:1]) + "***"
}

// maskBaseURL masks a URL, preserving the scheme + host but replacing the path with /***.
func maskBaseURL(rawURL string) string {
	if rawURL == "" {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return "***"
	}
	return u.Scheme + "://" + u.Host + "/***"
}

// sanitizeConfigForAPI creates a sanitized copy of the config suitable for the management API.
// It masks provider API keys, Redis passwords, user names, provider URLs/models, and other sensitive fields.
func sanitizeConfigForAPI(cfg *config.Config) *config.Config {
	// Deep copy via JSON round-trip to avoid mutating the live config.
	data, err := json.Marshal(cfg)
	if err != nil {
		return cfg // fallback to original on error
	}
	var copy config.Config
	if err := json.Unmarshal(data, &copy); err != nil {
		return cfg
	}

	// ── Infrastructure ──────────────────────────────────────────────────────

	// Mask Redis password and address
	if copy.Redis.Password != "" {
		copy.Redis.Password = "***"
	}
	if copy.Redis.Addr != "" {
		copy.Redis.Addr = "***"
	}

	// Mask pprof address
	copy.Pprof.Addr = "***"

	// Mask TLS cert/key paths
	if copy.TLS.Cert != "" {
		copy.TLS.Cert = "***"
	}
	if copy.TLS.Key != "" {
		copy.TLS.Key = "***"
	}

	// ── Provider channels ──────────────────────────────────────────────────

	// Mask Gemini API keys, names, URLs, and models
	for i := range copy.GeminiKey {
		copy.GeminiKey[i].APIKey = maskKey(copy.GeminiKey[i].APIKey)
		maskHeaders(copy.GeminiKey[i].Headers)
		copy.GeminiKey[i].Name = maskName(copy.GeminiKey[i].Name)
		copy.GeminiKey[i].BaseURL = maskBaseURL(copy.GeminiKey[i].BaseURL)
		copy.GeminiKey[i].ProxyURL = maskBaseURL(copy.GeminiKey[i].ProxyURL)
		copy.GeminiKey[i].Models = nil
		copy.GeminiKey[i].ExcludedModels = nil
	}

	// Mask Claude API keys, names, URLs, and models
	for i := range copy.ClaudeKey {
		copy.ClaudeKey[i].APIKey = maskKey(copy.ClaudeKey[i].APIKey)
		maskHeaders(copy.ClaudeKey[i].Headers)
		copy.ClaudeKey[i].Name = maskName(copy.ClaudeKey[i].Name)
		copy.ClaudeKey[i].BaseURL = maskBaseURL(copy.ClaudeKey[i].BaseURL)
		copy.ClaudeKey[i].ProxyURL = maskBaseURL(copy.ClaudeKey[i].ProxyURL)
		copy.ClaudeKey[i].Models = nil
		copy.ClaudeKey[i].ExcludedModels = nil
	}

	// Mask Codex API keys, names, URLs, and models
	for i := range copy.CodexKey {
		copy.CodexKey[i].APIKey = maskKey(copy.CodexKey[i].APIKey)
		maskHeaders(copy.CodexKey[i].Headers)
		copy.CodexKey[i].Name = maskName(copy.CodexKey[i].Name)
		copy.CodexKey[i].BaseURL = maskBaseURL(copy.CodexKey[i].BaseURL)
		copy.CodexKey[i].ProxyURL = maskBaseURL(copy.CodexKey[i].ProxyURL)
		copy.CodexKey[i].Models = nil
		copy.CodexKey[i].ExcludedModels = nil
	}

	// Mask Bedrock credentials, names, URLs, and models
	for i := range copy.BedrockKey {
		copy.BedrockKey[i].APIKey = maskKey(copy.BedrockKey[i].APIKey)
		copy.BedrockKey[i].AccessKeyID = maskKey(copy.BedrockKey[i].AccessKeyID)
		copy.BedrockKey[i].SecretAccessKey = maskKey(copy.BedrockKey[i].SecretAccessKey)
		copy.BedrockKey[i].SessionToken = maskKey(copy.BedrockKey[i].SessionToken)
		maskHeaders(copy.BedrockKey[i].Headers)
		copy.BedrockKey[i].Name = maskName(copy.BedrockKey[i].Name)
		copy.BedrockKey[i].BaseURL = maskBaseURL(copy.BedrockKey[i].BaseURL)
		copy.BedrockKey[i].ProxyURL = maskBaseURL(copy.BedrockKey[i].ProxyURL)
		copy.BedrockKey[i].Models = nil
		copy.BedrockKey[i].ExcludedModels = nil
	}

	// Mask OpenCode Go API keys, names, proxy URLs, and exclusions
	for i := range copy.OpenCodeGoKey {
		copy.OpenCodeGoKey[i].APIKey = maskKey(copy.OpenCodeGoKey[i].APIKey)
		maskHeaders(copy.OpenCodeGoKey[i].Headers)
		copy.OpenCodeGoKey[i].Name = maskName(copy.OpenCodeGoKey[i].Name)
		copy.OpenCodeGoKey[i].ProxyURL = maskBaseURL(copy.OpenCodeGoKey[i].ProxyURL)
		copy.OpenCodeGoKey[i].ExcludedModels = nil
	}

	// Mask Cline API keys, names, URLs, and exclusions
	for i := range copy.ClineKey {
		copy.ClineKey[i].APIKey = maskKey(copy.ClineKey[i].APIKey)
		maskHeaders(copy.ClineKey[i].Headers)
		copy.ClineKey[i].Name = maskName(copy.ClineKey[i].Name)
		copy.ClineKey[i].BaseURL = maskBaseURL(copy.ClineKey[i].BaseURL)
		copy.ClineKey[i].ProxyURL = maskBaseURL(copy.ClineKey[i].ProxyURL)
		copy.ClineKey[i].AuthCookie = maskKey(copy.ClineKey[i].AuthCookie)
		copy.ClineKey[i].ExcludedModels = nil
	}

	// Mask Ollama Cloud API keys, names, URLs, and exclusions
	for i := range copy.OllamaCloudKey {
		copy.OllamaCloudKey[i].APIKey = maskKey(copy.OllamaCloudKey[i].APIKey)
		maskHeaders(copy.OllamaCloudKey[i].Headers)
		copy.OllamaCloudKey[i].Name = maskName(copy.OllamaCloudKey[i].Name)
		copy.OllamaCloudKey[i].BaseURL = maskBaseURL(copy.OllamaCloudKey[i].BaseURL)
		copy.OllamaCloudKey[i].ProxyURL = maskBaseURL(copy.OllamaCloudKey[i].ProxyURL)
		copy.OllamaCloudKey[i].AuthCookie = maskKey(copy.OllamaCloudKey[i].AuthCookie)
		copy.OllamaCloudKey[i].ExcludedModels = nil
	}

	// Mask Command Code API keys, names, URLs, and exclusions
	for i := range copy.CommandCodeKey {
		copy.CommandCodeKey[i].APIKey = maskKey(copy.CommandCodeKey[i].APIKey)
		maskHeaders(copy.CommandCodeKey[i].Headers)
		copy.CommandCodeKey[i].Name = maskName(copy.CommandCodeKey[i].Name)
		copy.CommandCodeKey[i].BaseURL = maskBaseURL(copy.CommandCodeKey[i].BaseURL)
		copy.CommandCodeKey[i].ProxyURL = maskBaseURL(copy.CommandCodeKey[i].ProxyURL)
		copy.CommandCodeKey[i].ExcludedModels = nil
	}

	// Mask OpenAI compatibility API keys, names, URLs, and models
	for i := range copy.OpenAICompatibility {
		copy.OpenAICompatibility[i].Name = maskName(copy.OpenAICompatibility[i].Name)
		maskHeaders(copy.OpenAICompatibility[i].Headers)
		copy.OpenAICompatibility[i].BaseURL = maskBaseURL(copy.OpenAICompatibility[i].BaseURL)
		copy.OpenAICompatibility[i].Models = nil
		for j := range copy.OpenAICompatibility[i].APIKeyEntries {
			copy.OpenAICompatibility[i].APIKeyEntries[j].APIKey = maskKey(copy.OpenAICompatibility[i].APIKeyEntries[j].APIKey)
			copy.OpenAICompatibility[i].APIKeyEntries[j].ProxyURL = maskBaseURL(copy.OpenAICompatibility[i].APIKeyEntries[j].ProxyURL)
		}
	}

	// Mask Vertex API keys, URLs, and models
	for i := range copy.VertexCompatAPIKey {
		copy.VertexCompatAPIKey[i].APIKey = maskKey(copy.VertexCompatAPIKey[i].APIKey)
		maskHeaders(copy.VertexCompatAPIKey[i].Headers)
		copy.VertexCompatAPIKey[i].BaseURL = maskBaseURL(copy.VertexCompatAPIKey[i].BaseURL)
		copy.VertexCompatAPIKey[i].ProxyURL = maskBaseURL(copy.VertexCompatAPIKey[i].ProxyURL)
		copy.VertexCompatAPIKey[i].Models = nil
	}

	// ── Amp module ──────────────────────────────────────────────────────────

	copy.AmpCode.UpstreamURL = maskBaseURL(copy.AmpCode.UpstreamURL)
	copy.AmpCode.UpstreamAPIKey = maskKey(copy.AmpCode.UpstreamAPIKey)
	for i := range copy.AmpCode.UpstreamAPIKeys {
		copy.AmpCode.UpstreamAPIKeys[i].UpstreamAPIKey = maskKey(copy.AmpCode.UpstreamAPIKeys[i].UpstreamAPIKey)
		copy.AmpCode.UpstreamAPIKeys[i].APIKeys = maskAPIKeys(copy.AmpCode.UpstreamAPIKeys[i].APIKeys)
	}
	copy.AmpCode.ModelMappings = nil

	// ── User-facing API keys ────────────────────────────────────────────────

	for i := range copy.APIKeys {
		copy.APIKeys[i] = maskKey(copy.APIKeys[i])
	}
	for i := range copy.APIKeyEntries {
		copy.APIKeyEntries[i].Key = maskKey(copy.APIKeyEntries[i].Key)
		copy.APIKeyEntries[i].Name = maskName(copy.APIKeyEntries[i].Name)
	}

	// ── OAuth model alias & excluded models (internal mapping, no reason to expose) ──
	copy.OAuthModelAlias = nil
	copy.OAuthExcludedModels = nil

	// ── Global proxy URL ────────────────────────────────────────────────────
	copy.ProxyURL = maskBaseURL(copy.ProxyURL)
	for i := range copy.ProxyPool {
		copy.ProxyPool[i].URL = maskProxyPoolURL(copy.ProxyPool[i].URL)
	}

	return &copy
}

type releaseInfo struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
	PublishedAt time.Time `json:"published_at"`
}

// GetLatestVersion returns the latest release version from GitHub without downloading assets.
func (h *Handler) GetLatestVersion(c *gin.Context) {
	client := &http.Client{Timeout: 10 * time.Second}
	proxyURL := ""
	if h != nil && h.cfg != nil {
		proxyURL = strings.TrimSpace(h.cfg.ProxyURL)
	}
	if proxyURL != "" {
		sdkCfg := &sdkconfig.SDKConfig{ProxyURL: proxyURL}
		if h != nil && h.cfg != nil {
			sdkCfg.InsecureSkipVerify = h.cfg.InsecureSkipVerify
			sdkCfg.CACert = h.cfg.CACert
		}
		util.SetProxy(sdkCfg, client)
	}

	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, latestReleaseURL, nil)
	if err != nil {
		writeInternalErrorWithCode(c, "request_create_failed", "构造 GitHub 最新版本请求", err)
		return
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", latestReleaseUserAgent)

	resp, err := client.Do(req)
	if err != nil {
		classified := errclassify.Classify(err, errclassify.Context{
			ProxyEndpoint: errclassify.MaskURL(proxyURL),
			UsingProxy:    proxyURL != "",
		})
		c.JSON(http.StatusBadGateway, gin.H{
			"error":         classified.Code,
			"code":          classified.Code,
			"message":       "查询 GitHub 最新版本失败：" + classified.Summary,
			"error_summary": classified.Summary,
			"detail":        classified.Detail,
		})
		return
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.WithError(errClose).Debug("failed to close latest version response body")
		}
	}()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		classified := errclassify.Classify(&errclassify.HTTPStatusError{
			StatusCode: resp.StatusCode,
			Summary:    errclassify.SanitizeText(string(body)),
		}, errclassify.Context{HTTPStatus: resp.StatusCode})
		c.JSON(http.StatusBadGateway, gin.H{
			"error":         classified.Code,
			"code":          classified.Code,
			"message":       "查询 GitHub 最新版本失败：" + classified.Summary,
			"error_summary": classified.Summary,
			"detail":        classified.Detail,
		})
		return
	}

	var info releaseInfo
	if errDecode := json.NewDecoder(resp.Body).Decode(&info); errDecode != nil {
		detail := errclassify.SanitizeText(errDecode.Error())
		c.JSON(http.StatusBadGateway, gin.H{
			"error":   "decode_failed",
			"code":    "decode_failed",
			"message": "解析 GitHub 版本响应 JSON 失败：" + detail,
			"detail":  detail,
		})
		return
	}

	version := strings.TrimSpace(info.TagName)
	if version == "" {
		version = strings.TrimSpace(info.Name)
	}
	if version == "" {
		c.JSON(http.StatusBadGateway, gin.H{
			"error":   "invalid_response",
			"code":    "invalid_response",
			"message": "GitHub 最新版本接口响应中缺少版本号字段（tag_name/name）",
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{"latest-version": version})
}

// WriteConfig replaces config.yaml with data. It shares the atomic write and the
// process-wide write lock with every other config.yaml writer; an in-place truncating
// write here could splice the file against a concurrent save.
func WriteConfig(path string, data []byte) error {
	normalized := config.NormalizeCommentIndentation(data)
	return config.WithConfigFileWriteLock(func() error {
		return config.WriteYAMLFileAtomic(path, normalized)
	})
}

func (h *Handler) PutConfigYAML(c *gin.Context) {
	body, err := bodyutil.ReadRequestBody(c, bodyutil.ConfigYAMLBodyLimit)
	if err != nil {
		if bodyutil.IsTooLarge(err) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{
				"error":   "request_body_too_large",
				"code":    "request_body_too_large",
				"message": fmt.Sprintf("配置文件内容过大（request body exceeds limit，最大允许 %s），请精简后重试", formatByteLimit(bodyutil.ConfigYAMLBodyLimit)),
			})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{
			"error":   "invalid_yaml",
			"code":    "read_body_failed",
			"message": "读取配置文件请求体失败，可能是客户端连接被提前中断，请重试",
		})
		return
	}
	var cfg config.Config
	if err = yaml.Unmarshal(body, &cfg); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_yaml", "message": err.Error()})
		return
	}
	// Validate config using LoadConfigOptional with optional=false to enforce parsing
	tmpDir := filepath.Dir(h.configFilePath)
	tmpFile, err := os.CreateTemp(tmpDir, "config-validate-*.yaml")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "write_failed", "message": err.Error()})
		return
	}
	tempFile := tmpFile.Name()
	if _, errWrite := tmpFile.Write(body); errWrite != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tempFile)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "write_failed", "message": errWrite.Error()})
		return
	}
	if errClose := tmpFile.Close(); errClose != nil {
		_ = os.Remove(tempFile)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "write_failed", "message": errClose.Error()})
		return
	}
	defer func() {
		_ = os.Remove(tempFile)
	}()
	validated, err := config.LoadConfigOptional(tempFile, false)
	if err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "invalid_config", "message": err.Error()})
		return
	}
	// Ahead of the routing checks: a database-owned section is rejected
	// whether or not it is valid, and the operator learns where to edit it.
	if h.rejectDatabaseOwnedSectionChanges(c, validated, body) {
		return
	}
	var auths []*coreauth.Auth
	if h != nil && h.authManager != nil {
		auths = h.authManager.List()
	}
	if err = validateRoutingAndAPIKeyRestrictions(&cfg, auths); err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "invalid_config", "message": err.Error()})
		return
	}
	h.mu.Lock()
	// Store the runtime settings the YAML spells out before writing the file,
	// all in one transaction. The database owns them: the reload after this
	// save, the watcher and a restart all apply the stored value and strip the
	// key from config.yaml, so a value that failed to store would be gone while
	// the save reported success. Failing here rejects the save instead, with
	// the database and config.yaml untouched. A client hanging up must not
	// cancel the write mid-commit, where it may be stored all the same.
	stored, err := settingsstore.PersistRuntimeSettingsFromYAML(context.WithoutCancel(c.Request.Context()), validated, body)
	if err != nil {
		h.mu.Unlock()
		log.WithError(err).Warn("management: config.yaml save rejected: storing its runtime settings failed")
		writeConfigSaveError(c, "config.yaml was not saved: failed to store its runtime settings", err)
		return
	}
	if errWrite := WriteConfig(h.configFilePath, body); errWrite != nil {
		live, mutated := h.adoptStoredRuntimeSettingsLocked(validated, stored)
		h.mu.Unlock()
		log.WithError(errWrite).WithField("stored_runtime_settings", stored).Error("management: failed to write config.yaml")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "write_failed", "message": withStoredRuntimeSettings("failed to write config", stored)})
		if mutated != nil {
			mutated(live)
		}
		return
	}
	// Reload into handler to keep memory in sync
	newCfg, err := config.LoadConfig(h.configFilePath)
	if err != nil {
		live, mutated := h.adoptStoredRuntimeSettingsLocked(validated, stored)
		h.mu.Unlock()
		log.WithError(err).WithField("stored_runtime_settings", stored).Error("management: failed to reload config.yaml after writing it")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "reload_failed", "message": withStoredRuntimeSettings(err.Error(), stored)})
		if mutated != nil {
			mutated(live)
		}
		return
	}
	settingsstore.SyncReloadedConfigAfterYAMLSave(newCfg, h.configFilePath)
	h.cfg = newCfg
	mutated := h.onConfigMutated
	h.mu.Unlock()
	c.JSON(http.StatusOK, gin.H{"ok": true, "changed": []string{"config"}})
	if mutated != nil {
		mutated(newCfg)
	}
}

// adoptStoredRuntimeSettingsLocked is for a config.yaml save that stored keys
// from src but then failed to write or reload the file. The other nodes apply
// the stored values from the event the write published; a node never receives
// its own events, so the keys are copied into this node's live config, as a
// successful settings write does, instead of waiting for some later reload.
// It returns the live config and the hook to notify, both nil when nothing was
// stored. h.mu must be held.
func (h *Handler) adoptStoredRuntimeSettingsLocked(src *config.Config, keys []string) (*config.Config, func(*config.Config)) {
	if len(keys) == 0 {
		return nil, nil
	}
	if h.cfg == nil {
		h.cfg = &config.Config{}
	}
	settingsstore.AdoptKeys(h.cfg, src, keys...)
	return h.cfg, h.onConfigMutated
}

// withStoredRuntimeSettings tells the operator of a failed config.yaml save
// which of its settings took effect regardless.
func withStoredRuntimeSettings(message string, stored []string) string {
	if len(stored) == 0 {
		return message
	}
	return message + "; its runtime settings were stored and are in effect: " + strings.Join(stored, ", ")
}

// GetConfigYAML returns the raw config.yaml file bytes without re-encoding.
// It preserves comments and original formatting/styles.
func (h *Handler) GetConfigYAML(c *gin.Context) {
	data, err := os.ReadFile(h.configFilePath)
	if err != nil {
		if os.IsNotExist(err) {
			c.JSON(http.StatusNotFound, gin.H{"error": "not_found", "message": "config file not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "read_failed", "message": err.Error()})
		return
	}
	c.Header("Content-Type", "application/yaml; charset=utf-8")
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	// Write raw bytes as-is
	_, _ = c.Writer.Write(data)
}

// Debug
func (h *Handler) GetDebug(c *gin.Context) {
	h.jsonWithLiveVersion(c, runtimeconfig.RuntimeSettingDebug, gin.H{"debug": h.cfg.Debug})
}
func (h *Handler) PutDebug(c *gin.Context) {
	h.updateBoolField(c, func(cfg *config.Config, v bool) { cfg.Debug = v })
}

// UsageStatisticsEnabled
func (h *Handler) GetUsageStatisticsEnabled(c *gin.Context) {
	h.jsonWithLiveVersion(c, runtimeconfig.RuntimeSettingUsageStatistics, gin.H{"usage-statistics-enabled": h.cfg.UsageStatisticsEnabled})
}
func (h *Handler) PutUsageStatisticsEnabled(c *gin.Context) {
	h.updateBoolField(c, func(cfg *config.Config, v bool) { cfg.UsageStatisticsEnabled = v })
}

// UsageStatisticsEnabled
func (h *Handler) GetLoggingToFile(c *gin.Context) {
	h.jsonWithLiveVersion(c, runtimeconfig.RuntimeSettingLoggingToFile, gin.H{"logging-to-file": h.cfg.LoggingToFile})
}
func (h *Handler) PutLoggingToFile(c *gin.Context) {
	h.updateBoolField(c, func(cfg *config.Config, v bool) { cfg.LoggingToFile = v })
}

// LogsMaxTotalSizeMB
func (h *Handler) GetLogsMaxTotalSizeMB(c *gin.Context) {
	h.jsonWithLiveVersion(c, runtimeconfig.RuntimeSettingLogsMaxTotalSizeMB, gin.H{"logs-max-total-size-mb": h.cfg.LogsMaxTotalSizeMB})
}
func (h *Handler) PutLogsMaxTotalSizeMB(c *gin.Context) {
	var body struct {
		Value *int `json:"value"`
	}
	if errBindJSON := c.ShouldBindJSON(&body); errBindJSON != nil {
		writeInvalidBodyError(c, errBindJSON)
		return
	}
	if body.Value == nil {
		writeMissingFieldError(c, "value", "请提供整数类型的日志总大小上限（单位 MB）")
		return
	}
	value := *body.Value
	if value < 0 {
		value = 0
	}
	h.mutateSystemConfig(c, func(cfg *config.Config) error { cfg.LogsMaxTotalSizeMB = value; return nil })
}

// ErrorLogsMaxFiles
func (h *Handler) GetErrorLogsMaxFiles(c *gin.Context) {
	h.jsonWithLiveVersion(c, runtimeconfig.RuntimeSettingErrorLogsMaxFiles, gin.H{"error-logs-max-files": h.cfg.ErrorLogsMaxFiles})
}
func (h *Handler) PutErrorLogsMaxFiles(c *gin.Context) {
	var body struct {
		Value *int `json:"value"`
	}
	if errBindJSON := c.ShouldBindJSON(&body); errBindJSON != nil {
		writeInvalidBodyError(c, errBindJSON)
		return
	}
	if body.Value == nil {
		writeMissingFieldError(c, "value", "请提供整数类型的错误日志文件保留上限")
		return
	}
	value := *body.Value
	if value < 0 {
		value = 10
	}
	h.mutateSystemConfig(c, func(cfg *config.Config) error { cfg.ErrorLogsMaxFiles = value; return nil })
}

// Request log
func (h *Handler) GetRequestLog(c *gin.Context) {
	h.jsonWithLiveVersion(c, runtimeconfig.RuntimeSettingRequestLog, gin.H{"request-log": h.cfg.RequestLog})
}
func (h *Handler) PutRequestLog(c *gin.Context) {
	h.updateBoolField(c, func(cfg *config.Config, v bool) { cfg.RequestLog = v })
}

// Websocket auth
func (h *Handler) GetWebsocketAuth(c *gin.Context) {
	h.jsonWithLiveVersion(c, runtimeconfig.RuntimeSettingWebsocketAuth, gin.H{"ws-auth": h.cfg.WebsocketAuth})
}
func (h *Handler) PutWebsocketAuth(c *gin.Context) {
	h.updateBoolField(c, func(cfg *config.Config, v bool) { cfg.WebsocketAuth = v })
}

// Request retry
func (h *Handler) GetRequestRetry(c *gin.Context) {
	h.jsonWithLiveVersion(c, runtimeconfig.RuntimeSettingRequestRetry, gin.H{"request-retry": h.cfg.RequestRetry})
}
func (h *Handler) PutRequestRetry(c *gin.Context) {
	h.updateIntField(c, func(cfg *config.Config, v int) { cfg.RequestRetry = v })
}

// Max retry interval
func (h *Handler) GetMaxRetryInterval(c *gin.Context) {
	h.jsonWithLiveVersion(c, runtimeconfig.RuntimeSettingMaxRetryInterval, gin.H{"max-retry-interval": h.cfg.MaxRetryInterval})
}
func (h *Handler) PutMaxRetryInterval(c *gin.Context) {
	h.updateIntField(c, func(cfg *config.Config, v int) { cfg.MaxRetryInterval = v })
}

// ForceModelPrefix
func (h *Handler) GetForceModelPrefix(c *gin.Context) {
	h.jsonWithLiveVersion(c, runtimeconfig.RuntimeSettingForceModelPrefix, gin.H{"force-model-prefix": h.cfg.ForceModelPrefix})
}
func (h *Handler) PutForceModelPrefix(c *gin.Context) {
	h.updateBoolField(c, func(cfg *config.Config, v bool) { cfg.ForceModelPrefix = v })
}

func normalizeRoutingStrategy(strategy string) (string, bool) {
	normalized := strings.ToLower(strings.TrimSpace(strategy))
	switch normalized {
	case "", "round-robin", "roundrobin", "rr":
		return "round-robin", true
	case "session-sticky", "sessionsticky", "sticky", "ss":
		return "session-sticky", true
	case "fill-first", "fillfirst", "ff":
		return "fill-first", true
	default:
		return "", false
	}
}

// RoutingStrategy
func (h *Handler) GetRoutingStrategy(c *gin.Context) {
	_, version := usage.GetRoutingConfigWithVersionForTenant(identity.SystemTenantID)
	setVersionHeader(c, version)
	strategy, ok := normalizeRoutingStrategy(h.cfg.Routing.Strategy)
	if !ok {
		c.JSON(200, gin.H{"strategy": strings.TrimSpace(h.cfg.Routing.Strategy)})
		return
	}
	c.JSON(200, gin.H{"strategy": strategy})
}
func (h *Handler) PutRoutingStrategy(c *gin.Context) {
	var body struct {
		Value *string `json:"value"`
	}
	if errBindJSON := c.ShouldBindJSON(&body); errBindJSON != nil {
		writeInvalidBodyError(c, errBindJSON)
		return
	}
	if body.Value == nil {
		writeMissingFieldError(c, "value", "请提供路由策略 value（round-robin、session-sticky 或 fill-first）")
		return
	}
	normalized, ok := normalizeRoutingStrategy(*body.Value)
	if !ok {
		writeInvalidFieldError(c, "value", "不支持的路由策略，仅支持 round-robin、session-sticky 或 fill-first")
		return
	}
	h.putRoutingStrategy(c, normalized)
}

// Proxy URL
func (h *Handler) GetProxyURL(c *gin.Context) {
	proxyURL := h.cfg.ProxyURL
	if redactsFor(c, "tenant_settings.write") {
		proxyURL = maskProxyPoolURL(proxyURL)
	}
	h.jsonWithLiveVersion(c, runtimeconfig.RuntimeSettingProxyURL, gin.H{"proxy-url": proxyURL})
}
func (h *Handler) PutProxyURL(c *gin.Context) {
	var body struct {
		Value *string `json:"value"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	if body.Value == nil {
		writeMissingFieldError(c, "value", "请提供字符串类型的全局代理地址（传空字符串表示关闭全局代理）")
		return
	}
	trimmed := strings.TrimSpace(*body.Value)
	if trimmed != "" {
		if urlErr := errclassify.ValidateProxyURL(trimmed); urlErr != nil {
			urlErr.Field = "value"
			writeURLValidationError(c, urlErr)
			return
		}
	}
	h.mutateSystemConfig(c, func(cfg *config.Config) error { cfg.ProxyURL = trimmed; return nil })
}
func (h *Handler) DeleteProxyURL(c *gin.Context) {
	h.mutateSystemConfig(c, func(cfg *config.Config) error { cfg.ProxyURL = ""; return nil })
}
