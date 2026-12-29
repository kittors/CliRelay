package management

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/store"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalaccess"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/servicestatus"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	log "github.com/sirupsen/logrus"
)

// The service status has two sides:
//
//	GET/PUT /service-status                    the tenant's notice to its users
//	POST    /v0/management/public/service-status   what its users read
//
// The public side answers whoever proves to be one of the tenant's users the way
// the other public lookups do (a portal session, or the key itself), and says
// {"enabled": false} to a user who does not get portalaccess.ServiceStatus. See
// package servicestatus for what it does and does not reveal.

// serviceStatusResponse is the body of the public route. Status is absent for a
// user who does not get it.
type serviceStatusResponse struct {
	Enabled bool `json:"enabled"`
	// Pools says whether the user is shown the account pools, so the panel can
	// tell "not shown" from "nothing to add up".
	Pools    bool       `json:"pools"`
	Notice   string     `json:"notice,omitempty"`
	NoticeAt *time.Time `json:"notice_at,omitempty"`
	*servicestatus.Status
}

// PostPublicServiceStatus tells a portal user, or the holder of an API key, how
// the upstreams behind their tenant are doing.
func (h *Handler) PostPublicServiceStatus(c *gin.Context) {
	req, status, message := readPublicLookupRequest(c)
	if message != "" {
		writePublicLookupError(c, status, message)
		return
	}
	subject, ok := h.resolvePublicUsageSubject(c, req.APIKey)
	if !ok {
		return
	}
	if !subject.known() {
		writeError(c, http.StatusUnauthorized, "invalid_api_key", "Invalid API key：该密钥不存在或已停用")
		return
	}
	access, scope, err := h.publicSubjectAccess(c, subject)
	if err != nil {
		writeInternalError(c, "读取门户功能权限", err)
		return
	}
	// The notice is addressed to everyone, whatever else they may see.
	settings, _, err := store.ServiceStatusSettings{}.Load(c.Request.Context(), subject.TenantID)
	if err != nil {
		writeInternalError(c, "读取公告", err)
		return
	}
	response := serviceStatusResponse{Notice: settings.Notice, NoticeAt: settings.NoticeAt}
	if access.Allowed(scope, portalaccess.ServiceStatus) {
		pools := access.Allowed(scope, portalaccess.AccountPools)
		status, err := h.serviceStatus(c.Request.Context(), subject.TenantID, pools)
		switch {
		case err == nil:
			response.Enabled, response.Pools, response.Status = true, pools, &status
		case settings.Notice != "":
			// The notice needs none of the figures, and this is when it matters most.
			log.WithError(err).Warn("service status: could not be computed")
		default:
			log.WithError(err).Warn("service status: could not be computed")
			writeError(c, http.StatusInternalServerError, "service_status_failed", "服务状态暂时无法计算，请稍后重试")
			return
		}
	}
	c.JSON(http.StatusOK, response)
}

// serviceStatus is the tenant's status, with or without its account pools: a
// profile may withhold them from its users, so the two are kept apart.
func (h *Handler) serviceStatus(ctx context.Context, tenantID string, pools bool) (servicestatus.Status, error) {
	key := tenantID
	if pools {
		key += "/pools"
	}
	return h.statusCache.get(ctx, key, usage.NowInUsageZone(), func(ctx context.Context, now time.Time) (servicestatus.Status, error) {
		return h.computeServiceStatus(ctx, tenantID, pools, now)
	})
}

func (h *Handler) computeServiceStatus(ctx context.Context, tenantID string, pools bool, now time.Time) (servicestatus.Status, error) {
	in := servicestatus.Input{Now: now}
	end := now.Add(time.Minute)
	var err error
	if in.Minutes, err = usage.ServiceHealthByMinute(tenantID, now.Add(-servicestatus.RecentWindow), end); err != nil {
		return servicestatus.Status{}, err
	}
	if in.ByHour, err = usage.ServiceHealthByHour(tenantID, servicestatus.FirstHour(now), now.Add(time.Hour)); err != nil {
		return servicestatus.Status{}, err
	}
	if in.PerMinute, err = usage.RequestsPerMinute(tenantID, now.Add(-24*time.Hour), end); err != nil {
		return servicestatus.Status{}, err
	}
	if pools {
		if in.Accounts, err = (alertSources{authManager: h.currentAuthManager}).Accounts(ctx, tenantID, now); err != nil {
			return servicestatus.Status{}, err
		}
		if in.History, err = loadPoolHistory(in.Accounts, readPoolReadings, now); err != nil {
			return servicestatus.Status{}, err
		}
	}
	return servicestatus.Build(in), nil
}

// serviceStatusSettingsResponse is the body of GET and PUT /service-status.
// Its enabled and show_pools are the switches of portalaccess.ServiceStatus and
// portalaccess.AccountPools, under the names a panel from before 2026-12-29 knows
// them by.
type serviceStatusSettingsResponse struct {
	servicestatus.Settings
	NoticeMaxLength int `json:"notice_max_length"`
	// NoticeEdits says that notice_base and notice_quiet are understood, so the
	// panel offers a quiet edit only where it does something.
	NoticeEdits bool `json:"notice_edits"`
}

func (h *Handler) answerServiceStatusSettings(c *gin.Context, tenantID string, settings servicestatus.Settings) {
	access, _, err := store.PortalAccessSettings{}.Load(c.Request.Context(), tenantID)
	if err != nil {
		writeInternalError(c, "读取门户功能权限", err)
		return
	}
	settings.Enabled, _ = access.On(portalaccess.Scope{}, portalaccess.ServiceStatus)
	settings.ShowPools, _ = access.On(portalaccess.Scope{}, portalaccess.AccountPools)
	c.JSON(http.StatusOK, serviceStatusSettingsResponse{Settings: settings, NoticeMaxLength: servicestatus.MaxNoticeRunes, NoticeEdits: true})
}

// GetServiceStatusSettings returns the effective tenant's notice.
func (h *Handler) GetServiceStatusSettings(c *gin.Context) {
	tenantID := strings.TrimSpace(effectiveTenantID(c))
	settings, _, err := store.ServiceStatusSettings{}.Load(c.Request.Context(), tenantID)
	if err != nil {
		writeInternalError(c, "读取公告", err)
		return
	}
	h.answerServiceStatusSettings(c, tenantID, settings)
}

// PutServiceStatusSettings changes the fields the body names and keeps the rest.
func (h *Handler) PutServiceStatusSettings(c *gin.Context) {
	var change struct {
		servicestatus.Change
		Enabled   *bool `json:"enabled"`
		ShowPools *bool `json:"show_pools"`
	}
	if err := c.ShouldBindJSON(&change); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	tenantID := strings.TrimSpace(effectiveTenantID(c))
	saved, err := store.ServiceStatusSettings{}.Update(c.Request.Context(), tenantID, func(s servicestatus.Settings) (servicestatus.Settings, error) {
		return s.Apply(change.Change, time.Now())
	})
	switch {
	case errors.Is(err, servicestatus.ErrNoticeTooLong):
		writeError(c, http.StatusBadRequest, "notice_too_long", "公告不能超过 500 个字")
		return
	case errors.Is(err, servicestatus.ErrNoticeChanged):
		writeError(c, http.StatusConflict, "notice_changed", "公告刚被别人改过，先看看现在的内容再改")
		return
	case errors.Is(err, store.ErrServiceStatusNotPersistent):
		writeError(c, http.StatusServiceUnavailable, "service_status_not_persistent", "没有可用的数据库，设置无法保存")
		return
	case err != nil:
		writeInternalError(c, "保存公告", err)
		return
	}
	switches := map[portalaccess.Feature]bool{}
	if change.Enabled != nil {
		switches[portalaccess.ServiceStatus] = *change.Enabled
	}
	if change.ShowPools != nil {
		switches[portalaccess.AccountPools] = *change.ShowPools
	}
	if len(switches) > 0 {
		if _, err := h.savePortalAccess(c.Request.Context(), tenantID, portalaccess.Change{Default: switches}); err != nil {
			writePortalAccessError(c, err)
			return
		}
	}
	h.answerServiceStatusSettings(c, tenantID, saved)
}
