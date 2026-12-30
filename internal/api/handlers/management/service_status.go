package management

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/announcement"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/store"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalaccess"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/servicestatus"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	log "github.com/sirupsen/logrus"
)

// The service status has two sides:
//
//	GET/PUT /service-status                    whether the tenant publishes it
//	POST    /v0/management/public/service-status   what its users read
//
// Whether it is published is a switch of package portalaccess; the first pair is
// for a panel from before 2026-12-29, which knows no other place for it. Both
// sides also carry a notice, for panels from before 2026-12-30: what the tenant
// has to say is an announcement now (announcements.go).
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
	// What the tenant says needs no permission, whatever else the user may see.
	live, err := h.liveAnnouncements(c.Request.Context(), subject)
	if err != nil {
		writeInternalError(c, "读取公告", err)
		return
	}
	notice, noticeAt := noticeOf(live)
	response := serviceStatusResponse{Notice: notice, NoticeAt: noticeAt}
	if access.Allowed(scope, portalaccess.ServiceStatus) {
		pools := access.Allowed(scope, portalaccess.AccountPools)
		status, err := h.serviceStatus(c.Request.Context(), subject.TenantID, pools)
		switch {
		case err == nil:
			response.Enabled, response.Pools, response.Status = true, pools, &status
		case notice != "":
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

// noticeOf is the first of the live announcements as the one notice an older
// panel has room for.
func noticeOf(live []announcement.Announcement) (string, *time.Time) {
	if len(live) == 0 {
		return "", nil
	}
	first := live[0]
	if first.Title == "" {
		return first.Body, &first.RevisedAt
	}
	return first.Title + "\n" + first.Body, &first.RevisedAt
}

// serviceStatusSettingsResponse is the body of GET and PUT /service-status.
// Its enabled and show_pools are the switches of portalaccess.ServiceStatus and
// portalaccess.AccountPools, under the names a panel from before 2026-12-29 knows
// them by.
type serviceStatusSettingsResponse struct {
	Enabled         bool       `json:"enabled"`
	ShowPools       bool       `json:"show_pools"`
	Notice          string     `json:"notice"`
	NoticeAt        *time.Time `json:"notice_at,omitempty"`
	NoticeMaxLength int        `json:"notice_max_length"`
}

func (h *Handler) answerServiceStatusSettings(c *gin.Context, tenantID string) {
	ctx := c.Request.Context()
	access, _, err := store.PortalAccessSettings{}.Load(ctx, tenantID)
	if err != nil {
		writeInternalError(c, "读取门户功能权限", err)
		return
	}
	// Without a reader, only what is said to everyone.
	live, err := announcements().LiveFor(ctx, tenantID, announcement.Reader{}, time.Now())
	if err != nil {
		writeInternalError(c, "读取公告", err)
		return
	}
	response := serviceStatusSettingsResponse{NoticeMaxLength: announcement.MaxBodyRunes}
	response.Enabled, _ = access.On(portalaccess.Scope{}, portalaccess.ServiceStatus)
	response.ShowPools, _ = access.On(portalaccess.Scope{}, portalaccess.AccountPools)
	response.Notice, response.NoticeAt = noticeOf(live)
	c.JSON(http.StatusOK, response)
}

// GetServiceStatusSettings returns what the effective tenant publishes.
func (h *Handler) GetServiceStatusSettings(c *gin.Context) {
	h.answerServiceStatusSettings(c, strings.TrimSpace(effectiveTenantID(c)))
}

// PutServiceStatusSettings changes the switches the body names.
func (h *Handler) PutServiceStatusSettings(c *gin.Context) {
	var change struct {
		Enabled   *bool   `json:"enabled"`
		ShowPools *bool   `json:"show_pools"`
		Notice    *string `json:"notice"`
	}
	if err := c.ShouldBindJSON(&change); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	if change.Notice != nil {
		// One notice cannot stand for a list of announcements, so an older panel
		// is told instead of having its text dropped.
		writeError(c, http.StatusConflict, "notice_moved", "公告已经搬到「公告」页，刷新页面后在那里发布")
		return
	}
	switches := map[portalaccess.Feature]bool{}
	if change.Enabled != nil {
		switches[portalaccess.ServiceStatus] = *change.Enabled
	}
	if change.ShowPools != nil {
		switches[portalaccess.AccountPools] = *change.ShowPools
	}
	tenantID := strings.TrimSpace(effectiveTenantID(c))
	if len(switches) > 0 {
		// These switches are from when there was one portal, so they still mean both.
		if _, err := h.savePortalAccess(c.Request.Context(), tenantID, portalaccess.Change{Default: switches, KeyDefault: switches}); err != nil {
			writePortalAccessError(c, err)
			return
		}
	}
	h.answerServiceStatusSettings(c, tenantID)
}
