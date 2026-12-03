package management

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/errclassify"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	managementauthfiles "github.com/router-for-me/CLIProxyAPI/v6/internal/management/authfiles"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const (
	oauthCodeBoundProxyUnavailable = "bound_proxy_unavailable"
	reauthProxyMismatchMetadataKey = "reauth_proxy_mismatch"
)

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

// resolveEffectiveOAuthExchangeProxy returns the actual egress proxy URL that
// the token exchange HTTP client will use (explicit/inherited proxyURL, or the
// tenant's fallback ProxyURL when left empty).
func resolveEffectiveOAuthExchangeProxy(cfg *config.Config, pinnedProxyURL string) string {
	if trimmed := strings.TrimSpace(pinnedProxyURL); trimmed != "" {
		return trimmed
	}
	if cfg != nil {
		return strings.TrimSpace(cfg.ProxyURL)
	}
	return ""
}

// recordReauthProxyMismatch checks whether an OAuth login replaced an existing
// account whose inherited operational proxy differs from the egress proxy that
// actually exchanged the authorization code. Credentials are always masked
// before logging or persisting in metadata.
func (h *Handler) recordReauthProxyMismatch(tenantID string, record *coreauth.Auth, replacementPlan managementauthfiles.ReauthReplacementPlan, exchangeProxyURL string) {
	if record == nil {
		return
	}
	if record.Metadata != nil {
		delete(record.Metadata, reauthProxyMismatchMetadataKey)
	}
	if !strings.EqualFold(strings.TrimSpace(record.Provider), "codex") ||
		(replacementPlan.SameID == nil && len(replacementPlan.SupersededAliases) == 0) {
		return
	}
	tenantCfg := h.tenantRuntimeConfig(tenantID)
	boundProxyURL := ""
	if tenantCfg != nil {
		resolved, err := tenantCfg.ResolveBoundProxyURL(record.ProxyID, record.ProxyURL)
		if err == nil {
			boundProxyURL = strings.TrimSpace(resolved)
		}
		if boundProxyURL == "" {
			boundProxyURL = strings.TrimSpace(tenantCfg.ProxyURL)
		}
	} else {
		boundProxyURL = strings.TrimSpace(record.ProxyURL)
	}
	actualExchange := strings.TrimSpace(exchangeProxyURL)
	if strings.EqualFold(actualExchange, boundProxyURL) {
		return
	}
	maskedExchange := maskProxyForAudit(actualExchange)
	maskedBound := maskProxyForAudit(boundProxyURL)
	log.WithFields(log.Fields{
		"tenant_id":      tenantID,
		"auth_id":        record.ID,
		"proxy_id":       record.ProxyID,
		"exchange_proxy": maskedExchange,
		"bound_proxy":    maskedBound,
	}).Warn("codex oauth re-authorization exchanged token through a different egress proxy than the account's bound proxy; use the account card's re-authorize action to prevent cross-IP session invalidation")
	if record.Metadata == nil {
		record.Metadata = make(map[string]any)
	}
	record.Metadata[reauthProxyMismatchMetadataKey] = map[string]any{
		"detected_at":    time.Now().UTC().Format(time.RFC3339),
		"exchange_proxy": maskedExchange,
		"bound_proxy":    maskedBound,
	}
}

func maskProxyForAudit(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "direct"
	}
	if masked := strings.TrimSpace(errclassify.MaskURL(raw)); masked != "" {
		return masked
	}
	return "configured"
}
