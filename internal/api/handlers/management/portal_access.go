package management

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/enduser"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/store"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalaccess"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// Which parts of the portal a tenant's users get, by permission profile
// (package portalaccess):
//
//	GET /portal-access    the switches, with the profiles they can differ for
//	PUT /portal-access    a partial change
//
// A portal session reads its own answer from GET /v0/portal/auth/me
// (portal_features), and every route behind a feature checks it again.

// portalAccessResponse is the body of GET and PUT /portal-access.
type portalAccessResponse struct {
	Features []portalFeatureView `json:"features"`
	Profiles []portalProfileView `json:"profiles"`
	// UnboundAccounts counts the portal users without a profile, who always get
	// the default.
	UnboundAccounts int `json:"unbound_accounts"`
}

type portalFeatureView struct {
	ID      portalaccess.Feature `json:"id"`
	Default bool                 `json:"default"`
	// Ready is false while the tenant still has to set the feature up elsewhere:
	// allowing it then shows nothing yet.
	Ready bool `json:"ready"`
	// Exceptions holds the profiles that differ from the default.
	Exceptions map[string]bool `json:"exceptions"`
}

type portalProfileView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Accounts int    `json:"accounts"`
}

func (h *Handler) portalAccessView(c *gin.Context, tenantID string, settings portalaccess.Settings) (portalAccessResponse, error) {
	bound, err := h.endUserService().CountUsersByProfile(c.Request.Context(), tenantID)
	if err != nil {
		return portalAccessResponse{}, err
	}
	out := portalAccessResponse{Features: []portalFeatureView{}, Profiles: []portalProfileView{}}
	known := map[string]bool{}
	for _, profile := range usage.ListAPIKeyPermissionProfilesForTenant(tenantID) {
		known[profile.ID] = true
		out.Profiles = append(out.Profiles, portalProfileView{ID: profile.ID, Name: profile.Name, Accounts: bound[profile.ID]})
	}
	for profileID, accounts := range bound {
		// An account can outlive its profile; the default is what it gets then.
		if !known[profileID] {
			out.UnboundAccounts += accounts
		}
	}
	for _, feature := range portalaccess.Features() {
		view := portalFeatureView{ID: feature, Default: settings.DefaultAllowed(feature), Ready: h.portalFeatureReady(c, tenantID, feature), Exceptions: map[string]bool{}}
		for profileID, features := range settings.Profiles {
			if allowed, ok := features[feature]; ok && known[profileID] {
				view.Exceptions[profileID] = allowed
			}
		}
		out.Features = append(out.Features, view)
	}
	return out, nil
}

// portalFeatureReady reports whether the tenant has set up what the feature
// shows. Not being able to tell counts as ready: it only picks a hint.
func (h *Handler) portalFeatureReady(c *gin.Context, tenantID string, feature portalaccess.Feature) bool {
	switch feature {
	case portalaccess.ServiceStatus:
		settings, _, err := store.ServiceStatusSettings{}.Load(c.Request.Context(), tenantID)
		return err != nil || settings.Enabled
	case portalaccess.Billing:
		service := h.billingService()
		if service == nil {
			return false
		}
		settings, err := service.GetSettingsView(c.Request.Context(), tenantID, "")
		return err != nil || settings.Enabled
	default:
		return true
	}
}

// GetPortalAccess returns the effective tenant's switches.
func (h *Handler) GetPortalAccess(c *gin.Context) {
	tenantID := strings.TrimSpace(effectiveTenantID(c))
	settings, _, err := store.PortalAccessSettings{}.Load(c.Request.Context(), tenantID)
	if err != nil {
		writeInternalError(c, "读取门户功能权限", err)
		return
	}
	h.answerPortalAccess(c, tenantID, settings)
}

// PutPortalAccess changes the switches the body names and keeps the rest.
func (h *Handler) PutPortalAccess(c *gin.Context) {
	var change portalaccess.Change
	if err := c.ShouldBindJSON(&change); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	tenantID := strings.TrimSpace(effectiveTenantID(c))
	known := map[string]bool{}
	for _, profile := range usage.ListAPIKeyPermissionProfilesForTenant(tenantID) {
		known[profile.ID] = true
	}
	saved, err := store.PortalAccessSettings{}.Update(c.Request.Context(), tenantID, func(s portalaccess.Settings) (portalaccess.Settings, error) {
		return s.Apply(change, func(profileID string) bool { return known[profileID] })
	})
	var unknown portalaccess.UnknownFeatureError
	switch {
	case errors.As(err, &unknown):
		writeError(c, http.StatusBadRequest, "unknown_portal_feature", "没有这项门户功能："+string(unknown.Feature))
		return
	case errors.Is(err, store.ErrPortalAccessNotPersistent):
		writeError(c, http.StatusServiceUnavailable, "portal_access_not_persistent", "没有可用的数据库，设置无法保存")
		return
	case err != nil:
		writeInternalError(c, "保存门户功能权限", err)
		return
	}
	h.answerPortalAccess(c, tenantID, saved)
}

func (h *Handler) answerPortalAccess(c *gin.Context, tenantID string, settings portalaccess.Settings) {
	view, err := h.portalAccessView(c, tenantID, settings)
	if err != nil {
		writeInternalError(c, "读取门户账号与权限模板", err)
		return
	}
	c.JSON(http.StatusOK, view)
}

// portalFeatureAccess is portalKeyAccess for a route behind a feature: the
// tenant must also give that feature to the user.
func (h *Handler) portalFeatureAccess(c *gin.Context, feature portalaccess.Feature) (enduser.User, bool) {
	user, ok := h.portalKeyAccess(c)
	if !ok {
		return enduser.User{}, false
	}
	settings, _, err := store.PortalAccessSettings{}.Load(c.Request.Context(), user.TenantID)
	if err != nil {
		writeInternalError(c, "读取门户功能权限", err)
		return enduser.User{}, false
	}
	if !settings.Allowed(strings.TrimSpace(user.PermissionProfileID), feature) {
		writeError(c, http.StatusForbidden, "portal_feature_off", "管理员没有为你的账号开放这项功能")
		return enduser.User{}, false
	}
	return user, true
}

// publicSubjectAllowed answers the same for the lookups that also accept a bare
// API key: a key of a portal user follows that user, any other key the profile
// it is bound to itself.
func (h *Handler) publicSubjectAllowed(c *gin.Context, subject publicUsageSubject, feature portalaccess.Feature) (bool, error) {
	settings, _, err := store.PortalAccessSettings{}.Load(c.Request.Context(), subject.TenantID)
	if err != nil {
		return false, err
	}
	endUserID, profileID := subject.EndUserID, ""
	if row := subject.APIKeyRow; row != nil {
		endUserID, profileID = strings.TrimSpace(row.EndUserID), strings.TrimSpace(row.PermissionProfileID)
	}
	if endUserID != "" {
		user, err := h.endUserService().GetUser(c.Request.Context(), subject.TenantID, endUserID)
		if err != nil {
			return false, err
		}
		profileID = strings.TrimSpace(user.PermissionProfileID)
	}
	return settings.Allowed(profileID, feature), nil
}
