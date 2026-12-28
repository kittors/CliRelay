package management

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	serviceapp "github.com/router-for-me/CLIProxyAPI/v6/internal/app/service"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/configsync"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/errclassify"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	proxypoolsettings "github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/proxypool"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	log "github.com/sirupsen/logrus"
)

const (
	defaultProxyCheckFallbackURL = "https://www.gstatic.com/generate_204"
	defaultProxyCheckPublicPath  = "/v0/management/public/ping"
	defaultProxyCheckTimeout     = 8 * time.Second
	proxyCheckDNSPrecheckTimeout = 2 * time.Second
)

// proxyCheckLookupNetIP is overridable in tests so local DNS pre-resolution
// SSRF defenses (e.g. 127.0.0.1.nip.io) can be verified deterministically.
var proxyCheckLookupNetIP = func(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

type proxyPoolAPIEntry struct {
	config.ProxyPoolEntry
	MaskedURL string `json:"masked_url"`
	// Sharing and OverriddenBy describe a system tenant entry the platform
	// shares; see proxy_pool_sharing.go. Clients that write the pool back
	// send only the entry fields, so these never round-trip into storage.
	Sharing      *resourceSharing `json:"sharing,omitempty"`
	OverriddenBy []tenantRef      `json:"overridden_by,omitempty"`
}

// GetProxyPool returns reusable proxy entries for the management UI.
func (h *Handler) GetProxyPool(c *gin.Context) {
	tenantID := effectiveTenantID(c)
	entries := h.ownProxyPool(tenantID)

	setVersionHeader(c, usage.ConfigCollectionVersion(configsync.DomainProxyPool, tenantID))
	items := make([]proxyPoolAPIEntry, 0, len(entries))
	for _, entry := range entries {
		items = append(items, proxyPoolAPIEntry{
			ProxyPoolEntry: proxyPoolEntryFor(c, entry),
			MaskedURL:      maskProxyPoolURL(entry.URL),
		})
	}
	// items stays the tenant's own pool: clients save it back whole, and a
	// shared entry in it would be copied into the tenant's pool.
	body := gin.H{}
	decorateProxyPoolResponse(c, tenantID, items, body)
	body["items"] = items
	c.JSON(http.StatusOK, body)
}

// ownProxyPool returns the tenant's own proxy entries: the stored pool, or for
// the system tenant without a store the configured one.
func (h *Handler) ownProxyPool(tenantID string) []config.ProxyPoolEntry {
	if proxypoolsettings.StoreAvailableForTenant(tenantID) {
		return proxypoolsettings.ListForTenant(tenantID)
	}
	var entries []config.ProxyPoolEntry
	if h != nil && tenantID == identity.SystemTenantID {
		h.mu.Lock()
		if h.cfg != nil {
			entries = append(entries, h.cfg.ProxyPool...)
		}
		h.mu.Unlock()
	}
	return entries
}

// PutProxyPool replaces the reusable proxy list after normalization.
func (h *Handler) PutProxyPool(c *gin.Context) {
	tenantID := effectiveTenantID(c)
	var body struct {
		Items []config.ProxyPoolEntry `json:"items"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		var entries []config.ProxyPoolEntry
		if errArray := c.ShouldBindJSON(&entries); errArray != nil {
			writeInvalidBodyError(c, err)
			return
		}
		body.Items = entries
	}

	if dups := config.ProxyPoolDuplicateIDs(body.Items); len(dups) > 0 {
		writeError(c, http.StatusBadRequest, "duplicate_proxy_ids",
			fmt.Sprintf("代理池配置中存在重复的代理 ID：%s，请确保每个代理条目的 ID 唯一", strings.Join(dups, ", ")),
			map[string]any{"duplicate_ids": dups},
		)
		return
	}
	normalized := config.NormalizeProxyPool(body.Items)
	if len(body.Items) > 0 && len(normalized) == 0 {
		if urlErr := errclassify.ValidateProxyURL(body.Items[0].URL); urlErr != nil {
			details := urlErr.Details()
			details["field"] = "items[0].url"
			writeError(c, http.StatusBadRequest, errclassify.CodeProxyInvalidURL, "提交的代理池条目无效："+urlErr.Message, details)
			return
		}
		writeError(c, http.StatusBadRequest, errclassify.CodeProxyInvalidURL, "提交的代理池条目均无效，请确认每条代理都包含合法的代理协议与地址（http://、https://、socks5://、socks5h://）")
		return
	}
	if proxypoolsettings.StoreAvailableForTenant(tenantID) {
		version, err := proxypoolsettings.ReplaceForTenantExpect(c.Request.Context(), tenantID, normalized, requestExpectedVersion(c))
		if err != nil {
			writeConfigSaveError(c, "保存代理池配置失败", err)
			return
		}
		setVersionHeader(c, version)
		if tenantID == identity.SystemTenantID {
			h.mu.Lock()
			if h.cfg == nil {
				h.cfg = &config.Config{}
			}
			h.cfg.ProxyPool = proxypoolsettings.ListForTenant(tenantID)
			cfgRef := h.cfg
			h.mu.Unlock()
			h.notifyConfigMutated(cfgRef)
			// The system pool is the platform's shared pool too; replacing it
			// also drops the grants of entries it removed.
			h.refreshSharedProxyPools()
		} else {
			h.applyTenantProxyPoolConfig(tenantID)
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
		return
	}

	h.mu.Lock()
	if h.cfg == nil {
		h.cfg = &config.Config{}
	}
	h.cfg.ProxyPool = normalized
	h.mu.Unlock()

	h.persist(c)
}

// PatchProxyPoolEntry updates one reusable proxy entry identified by its stable ID.
func (h *Handler) PatchProxyPoolEntry(c *gin.Context) {
	tenantID := effectiveTenantID(c)
	originalID := config.NormalizeProxyID(c.Param("id"))
	if originalID == "" {
		writeInvalidFieldError(c, "id", "代理条目 ID 不能为空或包含非法字符")
		return
	}

	var body struct {
		Name        *string `json:"name"`
		URL         *string `json:"url"`
		Enabled     *bool   `json:"enabled"`
		Description *string `json:"description"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	if body.Name == nil || body.URL == nil || body.Enabled == nil {
		writeMissingFieldError(c, "name/url/enabled", "更新代理条目必须同时提供 name、url 和 enabled 字段")
		return
	}

	if urlErr := errclassify.ValidateProxyURL(*body.URL); urlErr != nil {
		writeURLValidationError(c, urlErr)
		return
	}

	normalized := config.NormalizeProxyPool([]config.ProxyPoolEntry{{
		ID:          originalID,
		Name:        *body.Name,
		URL:         *body.URL,
		Enabled:     *body.Enabled,
		Description: stringValue(body.Description),
	}})
	if len(normalized) != 1 {
		writeError(c, http.StatusBadRequest, errclassify.CodeProxyInvalidURL, "代理地址格式无效，请提供合法的 http://、https://、socks5:// 或 socks5h:// 代理地址", map[string]any{"field": "url"})
		return
	}
	updated := normalized[0]

	if proxypoolsettings.StoreAvailableForTenant(tenantID) {
		if err := proxypoolsettings.UpdateForTenant(tenantID, originalID, updated); err != nil {
			if errors.Is(err, proxypoolsettings.ErrItemNotFound) {
				writeNotFoundError(c, "代理条目", originalID)
				return
			}
			writeInternalError(c, "更新代理池条目", err)
			return
		}
		if tenantID == identity.SystemTenantID {
			h.mu.Lock()
			if h.cfg == nil {
				h.cfg = &config.Config{}
			}
			h.cfg.ProxyPool = proxypoolsettings.ListForTenant(tenantID)
			cfgRef := h.cfg
			h.mu.Unlock()
			h.notifyConfigMutated(cfgRef)
			h.refreshSharedProxyPools()
		} else {
			h.applyTenantProxyPoolConfig(tenantID)
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
		return
	}

	h.mu.Lock()
	if h.cfg == nil {
		h.cfg = &config.Config{}
	}
	found := false
	for i := range h.cfg.ProxyPool {
		if config.NormalizeProxyID(h.cfg.ProxyPool[i].ID) != originalID {
			continue
		}
		h.cfg.ProxyPool[i] = updated
		found = true
		break
	}
	if found {
		h.cfg.ProxyPool = config.NormalizeProxyPool(h.cfg.ProxyPool)
	}
	h.mu.Unlock()

	if !found {
		writeNotFoundError(c, "代理条目", originalID)
		return
	}
	h.persist(c)
}

func (h *Handler) applyTenantProxyPoolConfig(tenantID string) {
	if h == nil || h.authManager == nil || h.cfg == nil {
		return
	}
	// Executors capture a tenant cfg snapshot (including ProxyPool) at bind time.
	// SetConfig alone is not enough: rebind so auth ProxyID resolves to the new URL.
	tenantCfg := usage.BuildTenantRuntimeConfig(h.cfg, tenantID)
	h.authManager.SetConfigForTenant(tenantID, &tenantCfg)
	serviceapp.RebindTenantExecutors(h.cfg, h.authManager, tenantID, nil)
}

// GetPublicPing returns a lightweight public 204 endpoint for proxy latency probes.
func (h *Handler) GetPublicPing(c *gin.Context) {
	c.Status(http.StatusNoContent)
}

// PostProxyPoolCheck checks whether a proxy can reach the deployed server.
func (h *Handler) PostProxyPoolCheck(c *gin.Context) {
	tenantID := effectiveTenantID(c)
	var body struct {
		ID      string `json:"id"`
		URL     string `json:"url"`
		TestURL string `json:"test_url"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}

	proxyURL := strings.TrimSpace(body.URL)
	proxyID := config.NormalizeProxyID(body.ID)
	proxyName := ""
	sharedFromSystem := false
	if proxyURL == "" && proxypoolsettings.StoreAvailableForTenant(tenantID) {
		if entry := proxypoolsettings.GetForTenant(tenantID, body.ID); entry != nil {
			proxyURL = strings.TrimSpace(entry.URL)
			proxyName = strings.TrimSpace(entry.Name)
		}
	}
	if proxyURL == "" && tenantID != identity.SystemTenantID && strings.TrimSpace(body.ID) != "" {
		// A grantee checks a shared entry by ID; its address never leaves the
		// server, the check runs here.
		id := config.NormalizeProxyID(body.ID)
		for _, entry := range proxypoolsettings.SharedForTenant(tenantID) {
			if config.NormalizeProxyID(entry.ID) == id {
				proxyURL = strings.TrimSpace(entry.URL)
				proxyName = strings.TrimSpace(entry.Name)
				sharedFromSystem = true
				break
			}
		}
	}
	if proxyURL == "" && tenantID == identity.SystemTenantID && h != nil && h.cfg != nil {
		if entry := h.cfg.FindProxyPoolEntry(body.ID); entry != nil {
			proxyURL = strings.TrimSpace(entry.URL)
			proxyName = strings.TrimSpace(entry.Name)
		} else {
			proxyURL = h.cfg.ResolveProxyURL(body.ID, "")
		}
	}
	if proxyURL == "" && proxyID != "" {
		writeNotFoundError(c, "出站代理", proxyID)
		return
	}
	if urlErr := errclassify.ValidateProxyURL(proxyURL); urlErr != nil {
		writeURLValidationError(c, urlErr)
		return
	}
	guardProxyDial := tenantID != identity.SystemTenantID && !sharedFromSystem
	if guardProxyDial {
		if parsedProxy, parseErr := url.Parse(proxyURL); parseErr != nil || util.IsBlockedPrivateHost(parsedProxy.Host) {
			writeError(c, http.StatusBadRequest, "blocked_private_address", "出于安全策略，业务租户禁止探测指向本机或内网私网地址的代理")
			return
		}
	}

	testURL := strings.TrimSpace(body.TestURL)
	if testURL == "" {
		testURL = h.defaultProxyCheckURL(c.Request)
	}
	if testURLErr := errclassify.ValidateHTTPURL(testURL, "test_url", "探测目标地址（test_url）"); testURLErr != nil {
		writeURLValidationError(c, testURLErr)
		return
	}
	parsedTest, parseErr := url.Parse(testURL)
	if parseErr != nil || util.IsBlockedPrivateHost(parsedTest.Host) || hasBlockedResolvedIP(c.Request.Context(), parsedTest.Hostname()) {
		writeError(c, http.StatusBadRequest, "blocked_private_address", "出于安全策略，探测目标地址（test_url）禁止指向本机或内网私网地址")
		return
	}

	var sdkCfg *config.SDKConfig
	if h != nil && h.cfg != nil {
		sdkCfg = &h.cfg.SDKConfig
	}
	proxyCtx := errclassify.Context{
		ProxyID:       proxyID,
		ProxyName:     proxyName,
		ProxyEndpoint: errclassify.MaskURL(proxyURL),
		UsingProxy:    true,
	}
	started := time.Now()
	statusCode, err := checkProxyConnectivity(c.Request.Context(), proxyURL, testURL, sdkCfg, guardProxyDial)
	latencyMs := time.Since(started).Milliseconds()
	if err != nil {
		if errors.Is(err, util.ErrBlockedPrivateAddress) {
			writeError(c, http.StatusBadRequest, "blocked_private_address", "出于安全策略，业务租户禁止探测指向本机或内网私网地址的代理")
			return
		}
		classified := errclassify.Classify(err, proxyCtx)
		c.JSON(http.StatusOK, gin.H{
			"ok":            false,
			"code":          classified.Code,
			"error_code":    classified.Code,
			"error_summary": classified.Summary,
			"error_detail":  classified.Detail,
			"suggestion":    classified.Suggestion,
			"latencyMs":     latencyMs,
			"message":       classified.Summary,
			"details":       classified.Details,
		})
		return
	}

	ok := statusCode >= 200 && statusCode < 400
	payload := gin.H{
		"ok":         ok,
		"statusCode": statusCode,
		"latencyMs":  latencyMs,
	}
	if !ok {
		proxyCtx.HTTPStatus = statusCode
		classified := errclassify.Classify(nil, proxyCtx)
		payload["code"] = classified.Code
		payload["error_code"] = classified.Code
		payload["error_summary"] = classified.Summary
		payload["suggestion"] = classified.Suggestion
		payload["message"] = classified.Summary
		if classified.Details != nil {
			payload["details"] = classified.Details
		}
	}
	c.JSON(http.StatusOK, payload)
}

// proxyCheckFakeIPPrefix matches RFC 2544 Fake-IP space (198.18.0.0/15) used by
// local TUN resolvers (Clash/mihomo/Surge). Literal 198.18.x.x URLs are still
// rejected by util.IsBlockedPrivateHost, while domain pre-resolution ignores
// synthetic host Fake-IPs because the remote egress proxy resolves the domain.
var proxyCheckFakeIPPrefix = netip.MustParsePrefix("198.18.0.0/15")

// hasBlockedResolvedIP performs a bounded local DNS pre-check on host and
// returns true if any resolved address falls in a blocked private/reserved
// range (defending against nip.io / wildcard DNS pointing at loopback or cloud
// metadata). DNS lookup errors are ignored because egress probes often target
// hosts resolved remotely by the proxy itself.
func hasBlockedResolvedIP(ctx context.Context, host string) bool {
	host = strings.TrimSpace(host)
	if host == "" {
		return true
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	lookupCtx, cancel := context.WithTimeout(ctx, proxyCheckDNSPrecheckTimeout)
	defer cancel()
	addrs, err := proxyCheckLookupNetIP(lookupCtx, host)
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		unmapped := addr.WithZone("").Unmap()
		if proxyCheckFakeIPPrefix.Contains(unmapped) {
			continue
		}
		if util.IsBlockedPrivateAddr(unmapped) {
			return true
		}
	}
	return false
}

func checkProxyConnectivity(ctx context.Context, proxyURL string, testURL string, sdkCfg *config.SDKConfig, guardProxyDial bool) (int, error) {
	opts := util.ProxyTransportOptions{PreferIPv4: false}
	if guardProxyDial {
		opts.DialControl = util.PublicOnlyDialControl
	}
	transport, err := util.BuildProxyTransportWithOptions(proxyURL, opts)
	if err != nil || transport == nil {
		if err != nil {
			return 0, err
		}
		return 0, errclassify.ValidateProxyURL(proxyURL)
	}
	defer transport.CloseIdleConnections()
	util.ApplyTLSConfig(transport, sdkCfg)
	client := &http.Client{
		Timeout:   defaultProxyCheckTimeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, testURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "CLIProxyAPI proxy checker")
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.WithError(errClose).Debug("failed to close proxy check response body")
		}
	}()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	return resp.StatusCode, nil
}

func maskProxyPoolURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "***"
	}
	return strings.ToLower(parsed.Scheme) + "://" + parsed.Host
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func (h *Handler) notifyConfigMutated(cfg *config.Config) {
	if h == nil || h.onConfigMutated == nil {
		return
	}
	h.onConfigMutated(cfg)
}
