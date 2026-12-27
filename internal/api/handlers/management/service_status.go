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
//	GET/PUT /service-status                    what the tenant publishes
//	POST    /v0/management/public/service-status   what its users read
//
// The public side answers whoever proves to be one of the tenant's users the way
// the other public lookups do (a portal session, or the key itself), and says
// {"enabled": false} until the tenant turns it on. See package servicestatus for
// what it does and does not reveal.

// serviceStatusResponse is the body of the public route. Status is absent while
// the tenant publishes nothing.
type serviceStatusResponse struct {
	Enabled bool `json:"enabled"`
	// Pools says whether the tenant publishes its account pools, so the panel can
	// tell "not published" from "nothing to add up".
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
	allowed, err := h.publicSubjectAllowed(c, subject, portalaccess.ServiceStatus)
	if err != nil {
		writeInternalError(c, "读取门户功能权限", err)
		return
	}
	response, err := h.serviceStatus(c.Request.Context(), subject.TenantID)
	if err != nil {
		log.WithError(err).Warn("service status: could not be computed")
		// The notice needs none of the figures, and this is when it matters most.
		if settings, _, loadErr := (store.ServiceStatusSettings{}).Load(c.Request.Context(), subject.TenantID); loadErr == nil && settings.Notice != "" {
			c.JSON(http.StatusOK, serviceStatusResponse{Notice: settings.Notice, NoticeAt: settings.NoticeAt})
			return
		}
		writeError(c, http.StatusInternalServerError, "service_status_failed", "服务状态暂时无法计算，请稍后重试")
		return
	}
	if !allowed {
		// The notice is addressed to everyone, whatever else they may see.
		response = serviceStatusResponse{Notice: response.Notice, NoticeAt: response.NoticeAt}
	}
	c.JSON(http.StatusOK, response)
}

func (h *Handler) serviceStatus(ctx context.Context, tenantID string) (serviceStatusResponse, error) {
	return h.statusCache.get(ctx, tenantID, usage.NowInUsageZone(), func(ctx context.Context, now time.Time) (serviceStatusResponse, error) {
		return h.computeServiceStatus(ctx, tenantID, now)
	})
}

func (h *Handler) computeServiceStatus(ctx context.Context, tenantID string, now time.Time) (serviceStatusResponse, error) {
	settings, _, err := store.ServiceStatusSettings{}.Load(ctx, tenantID)
	if err != nil {
		return serviceStatusResponse{}, err
	}
	// The notice stands on its own: "we are migrating tonight" is worth saying
	// even by a tenant that does not publish its health.
	response := serviceStatusResponse{Enabled: settings.Enabled, Notice: settings.Notice, NoticeAt: settings.NoticeAt}
	if !settings.Enabled {
		return response, nil
	}
	in := servicestatus.Input{Now: now}
	end := now.Add(time.Minute)
	if in.Minutes, err = usage.ServiceHealthByMinute(tenantID, now.Add(-servicestatus.RecentWindow), end); err != nil {
		return serviceStatusResponse{}, err
	}
	if in.ByHour, err = usage.ServiceHealthByHour(tenantID, servicestatus.FirstHour(now), now.Add(time.Hour)); err != nil {
		return serviceStatusResponse{}, err
	}
	if in.PerMinute, err = usage.RequestsPerMinute(tenantID, now.Add(-24*time.Hour), end); err != nil {
		return serviceStatusResponse{}, err
	}
	if settings.ShowPools {
		response.Pools = true
		if in.Accounts, err = (alertSources{authManager: h.currentAuthManager}).Accounts(ctx, tenantID, now); err != nil {
			return serviceStatusResponse{}, err
		}
		if in.History, err = loadPoolHistory(in.Accounts, readPoolReadings, now); err != nil {
			return serviceStatusResponse{}, err
		}
	}
	status := servicestatus.Build(in)
	response.Status = &status
	return response, nil
}

// serviceStatusSettingsResponse is the body of GET and PUT /service-status.
type serviceStatusSettingsResponse struct {
	servicestatus.Settings
	NoticeMaxLength int `json:"notice_max_length"`
	// NoticeEdits says that notice_base and notice_quiet are understood, so the
	// panel offers a quiet edit only where it does something.
	NoticeEdits bool `json:"notice_edits"`
}

func serviceStatusSettingsView(settings servicestatus.Settings) serviceStatusSettingsResponse {
	return serviceStatusSettingsResponse{Settings: settings, NoticeMaxLength: servicestatus.MaxNoticeRunes, NoticeEdits: true}
}

// GetServiceStatusSettings returns what the effective tenant publishes.
func (h *Handler) GetServiceStatusSettings(c *gin.Context) {
	settings, _, err := store.ServiceStatusSettings{}.Load(c.Request.Context(), effectiveTenantID(c))
	if err != nil {
		writeInternalError(c, "读取服务状态公开设置", err)
		return
	}
	c.JSON(http.StatusOK, serviceStatusSettingsView(settings))
}

// PutServiceStatusSettings changes the fields the body names and keeps the rest.
func (h *Handler) PutServiceStatusSettings(c *gin.Context) {
	var change servicestatus.Change
	if err := c.ShouldBindJSON(&change); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	tenantID := strings.TrimSpace(effectiveTenantID(c))
	saved, err := store.ServiceStatusSettings{}.Update(c.Request.Context(), tenantID, func(s servicestatus.Settings) (servicestatus.Settings, error) {
		return s.Apply(change, time.Now())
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
		writeInternalError(c, "保存服务状态公开设置", err)
		return
	}
	// The other nodes catch up within the cache's lifetime.
	h.statusCache.forget(tenantID)
	c.JSON(http.StatusOK, serviceStatusSettingsView(saved))
}
