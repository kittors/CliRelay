package management

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/errclassify"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	managementauthfiles "github.com/router-for-me/CLIProxyAPI/v6/internal/management/authfiles"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

const oauthCodeBoundProxyUnavailable = "bound_proxy_unavailable"

// oauthReauthFileFromRequest reads an optional existing auth-file name supplied
// when re-authorising a specific account, allowing the OAuth token exchange
// itself to inherit that account's bound proxy when proxy_id was left blank.
func oauthReauthFileFromRequest(c *gin.Context) string {
	if c == nil {
		return ""
	}
	for _, key := range []string{"reauth_file", "auth_file"} {
		if raw := strings.TrimSpace(c.Query(key)); raw != "" {
			return raw
		}
	}
	return ""
}

func (h *Handler) tenantRuntimeConfig(tenantID string) *config.Config {
	if h == nil || h.cfg == nil {
		return nil
	}
	tenantID = managementauthfiles.NormalizeTenantID(tenantID)
	if tenantID == identity.SystemTenantID {
		return h.cfg
	}
	tenantCfg := usage.BuildTenantRuntimeConfig(h.cfg, tenantID)
	return &tenantCfg
}

func (h *Handler) findTenantAuthByFileName(tenantID, rawName string) *coreauth.Auth {
	if h == nil || h.authManager == nil {
		return nil
	}
	name, err := managementauthfiles.ValidateFileQueryName(filepath.Base(strings.TrimSpace(rawName)), true)
	if err != nil || name == "" {
		return nil
	}
	tenantID = managementauthfiles.NormalizeTenantID(tenantID)
	authID := filepath.ToSlash(filepath.Join(tenantID, name))
	if existing, ok := h.authManager.GetByID(authID); ok && existing != nil {
		return existing
	}
	for _, candidate := range h.authManager.ListForTenant(tenantID) {
		if candidate != nil && strings.EqualFold(filepath.Base(strings.TrimSpace(candidate.FileName)), name) {
			return candidate
		}
	}
	return nil
}

func (h *Handler) resolveTenantBoundProxyURLStrict(tenantID, proxyID, fallbackURL string) (string, error) {
	proxyID = strings.TrimSpace(proxyID)
	fallbackURL = strings.TrimSpace(fallbackURL)
	if proxyID == "" && fallbackURL == "" {
		return "", nil
	}
	tenantCfg := h.tenantRuntimeConfig(tenantID)
	if tenantCfg == nil {
		if fallbackURL != "" {
			return fallbackURL, nil
		}
		return "", fmt.Errorf("%w: proxy_id %q (config unavailable)", config.ErrBoundProxyUnavailable, proxyID)
	}
	return tenantCfg.ResolveBoundProxyURL(proxyID, fallbackURL)
}

// resolveOAuthProxyStrict resolves the outbound proxy for an OAuth token
// exchange, preferring an explicit proxy_id and otherwise inheriting the
// re-authorized account's bound proxy. Any unavailable/disabled bound proxy
// fails closed rather than silently falling back to the global default proxy,
// which would mint the OAuth session from a different egress IP than inference
// and refresh traffic.
func (h *Handler) resolveOAuthProxyStrict(c *gin.Context) (string, error) {
	tenantID := effectiveTenantID(c)
	if proxyID := oauthProxyIDFromRequest(c); proxyID != "" {
		return h.resolveTenantBoundProxyURLStrict(tenantID, proxyID, "")
	}
	existing := h.findTenantAuthByFileName(tenantID, oauthReauthFileFromRequest(c))
	if existing == nil {
		return "", nil
	}
	existingProxyID := strings.TrimSpace(existing.ProxyID)
	if existingProxyID == "" && existing.Metadata != nil {
		existingProxyID = managementauthfiles.MetadataString(existing.Metadata, "proxy_id", "proxy-id", "proxyId")
	}
	existingProxyURL := strings.TrimSpace(existing.ProxyURL)
	if existingProxyURL == "" && existing.Metadata != nil {
		existingProxyURL = managementauthfiles.MetadataString(existing.Metadata, "proxy_url", "proxy-url", "proxyUrl")
	}
	if existingProxyID == "" && existingProxyURL == "" {
		return "", nil
	}
	return h.resolveTenantBoundProxyURLStrict(tenantID, existingProxyID, existingProxyURL)
}

func respondOAuthProxyUnavailable(c *gin.Context, err error) {
	detail := ""
	if err != nil {
		detail = errclassify.SanitizeText(err.Error())
	}
	msg := "所选或原账号绑定的出口代理已禁用或不存在，已阻止回退到全局代理以防跨区风控；请先启用原代理或在弹窗中重新选择可用代理"
	if detail != "" {
		msg = msg + "（" + detail + "）"
	}
	c.JSON(http.StatusBadRequest, gin.H{
		"status":        "error",
		"code":          oauthCodeBoundProxyUnavailable,
		"error":         msg,
		"error_summary": "绑定的授权代理不可用",
		"detail":        detail,
		"suggestion":    "请检查代理池状态并启用原代理，或在授权弹窗中显式选择新的可用代理",
	})
}
