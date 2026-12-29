package management

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/billing"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/enduser"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/store"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalaccess"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	log "github.com/sirupsen/logrus"
)

// Which parts of the portal a tenant's users get (package portalaccess):
//
//	GET /portal-access    the switches, for everyone
//	PUT /portal-access    a partial change
//	GET, PUT /end-users/:id/portal-access        one user's own, and what decides
//	GET, PUT /api-key-entries/:id/portal-access  the same for the lookup of one key
//
// A permission profile's exceptions travel with the profile, as portal-features
// of GET and PUT /api-key-permission-profiles, so that whoever may edit a profile
// may edit them. A portal session reads its own answer from
// GET /v0/portal/auth/me (portal_features), and every route behind a feature
// checks it again.

// portalAccessResponse is the body of GET and PUT /portal-access. Profiles,
// UnboundAccounts and the exceptions are for a panel from before 2026-12-29,
// which edited the exceptions here.
type portalAccessResponse struct {
	Features []portalFeatureView `json:"features"`
	Profiles []portalProfileView `json:"profiles"`
	// UnboundAccounts counts the portal users without a profile, who always get
	// the default.
	UnboundAccounts int `json:"unbound_accounts"`
}

type portalFeatureView struct {
	portalFeatureSwitch
	// Ready is false while the tenant still has to set the feature up elsewhere:
	// allowing it then shows nothing yet.
	Ready bool `json:"ready"`
	// Missing is the first step of that.
	Missing billing.MissingStep `json:"missing,omitempty"`
	// Exceptions holds the profiles that differ from the default.
	Exceptions map[string]bool `json:"exceptions"`
	// Accounts and Keys count the portal accounts and the API keys with a switch
	// of their own for it, which a change here does not reach.
	Accounts int `json:"accounts,omitempty"`
	Keys     int `json:"keys,omitempty"`
}

// portalFeatureSwitch is a feature's switch for everyone.
type portalFeatureSwitch struct {
	ID      portalaccess.Feature `json:"id"`
	Default bool                 `json:"default"`
	// Requires is the feature this one is a part of.
	Requires portalaccess.Feature `json:"requires,omitempty"`
}

type portalProfileView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Accounts int    `json:"accounts"`
}

func portalFeatureSwitches(settings portalaccess.Settings) []portalFeatureSwitch {
	out := make([]portalFeatureSwitch, 0, len(portalaccess.Features()))
	for _, feature := range portalaccess.Features() {
		on, _ := settings.On(portalaccess.Scope{}, feature)
		out = append(out, portalFeatureSwitch{ID: feature, Default: on, Requires: portalaccess.Requires(feature)})
	}
	return out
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
	keep, err := h.portalSubjects(c.Request.Context(), tenantID)
	if err != nil {
		return portalAccessResponse{}, err
	}
	missing := h.portalBillingMissing(c, tenantID, "")
	for _, feature := range portalFeatureSwitches(settings) {
		view := portalFeatureView{portalFeatureSwitch: feature, Ready: true, Exceptions: map[string]bool{}}
		if feature.ID == portalaccess.Billing {
			view.Missing, view.Ready = missing, missing != billing.MissingSwitch
		}
		for profileID, features := range settings.Profiles {
			if on, ok := features[feature.ID]; ok && known[profileID] {
				view.Exceptions[profileID] = on
			}
		}
		view.Accounts = countPortalExceptions(settings.Accounts, feature.ID, keep.Account)
		view.Keys = countPortalExceptions(settings.Keys, feature.ID, keep.Key)
		out.Features = append(out.Features, view)
	}
	return out, nil
}

// portalBillingMissing is billing.Service.PortalMissing. Not being able to tell
// counts as nothing missing: it only picks a hint.
func (h *Handler) portalBillingMissing(c *gin.Context, tenantID, endUserID string) billing.MissingStep {
	service := h.billingService()
	if service == nil {
		return billing.MissingSwitch
	}
	missing, err := service.PortalMissing(c.Request.Context(), tenantID, endUserID)
	if err != nil {
		log.WithError(err).Warn("portal access: could not tell what billing still needs")
		return ""
	}
	return missing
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
	saved, err := h.savePortalAccess(c.Request.Context(), tenantID, change)
	if err != nil {
		writePortalAccessError(c, err)
		return
	}
	h.answerPortalAccess(c, tenantID, saved)
}

func countPortalExceptions(by map[string]map[portalaccess.Feature]bool, feature portalaccess.Feature, exists func(string) bool) int {
	count := 0
	for id, features := range by {
		if _, own := features[feature]; own && exists(id) {
			count++
		}
	}
	return count
}

// portalSubjects tells which profiles, accounts and keys a tenant still has.
func (h *Handler) portalSubjects(ctx context.Context, tenantID string) (portalaccess.Keep, error) {
	accounts, keys := map[string]bool{}, map[string]bool{}
	users, err := h.endUserService().ListUserBriefs(ctx, tenantID)
	if err != nil {
		return portalaccess.Keep{}, err
	}
	for _, user := range users {
		accounts[user.ID] = true
	}
	for _, key := range usage.ListAPIKeysForTenant(tenantID) {
		keys[key.ID] = true
	}
	return portalaccess.Keep{
		Profile: keepProfiles(tenantID),
		Account: func(id string) bool { return accounts[id] },
		Key:     func(id string) bool { return keys[id] },
	}, nil
}

func keepProfiles(tenantID string) func(profileID string) bool {
	known := map[string]bool{}
	for _, profile := range usage.ListAPIKeyPermissionProfilesForTenant(tenantID) {
		known[profile.ID] = true
	}
	return func(profileID string) bool { return known[profileID] }
}

// savePortalAccess applies change, and drops the exceptions of profiles that are
// gone.
func (h *Handler) savePortalAccess(ctx context.Context, tenantID string, change portalaccess.Change) (portalaccess.Settings, error) {
	return updatePortalAccess(ctx, tenantID, change, portalaccess.Keep{Profile: keepProfiles(tenantID)})
}

func updatePortalAccess(ctx context.Context, tenantID string, change portalaccess.Change, keep portalaccess.Keep) (portalaccess.Settings, error) {
	return store.PortalAccessSettings{}.Update(ctx, tenantID, func(s portalaccess.Settings) (portalaccess.Settings, error) {
		return s.Apply(change, keep)
	})
}

// portalChangeOfProfiles is the change the profiles' portal-features ask for. A
// profile without the field, as a panel from before it sends, keeps what it has.
func portalChangeOfProfiles(items []permissionProfileDTO) (portalaccess.Change, error) {
	var change portalaccess.Change
	for _, item := range items {
		if item.PortalFeatures != nil {
			change.SetExceptions(strings.TrimSpace(item.ID), *item.PortalFeatures)
		}
	}
	_, err := portalaccess.Settings{}.Apply(change, portalaccess.Keep{})
	return change, err
}

// savePortalFeaturesOfProfiles saves that change once the profiles are saved.
// Most saves of the profiles leave the portal alone, and then so does this; a
// deleted profile takes its exceptions with it.
func (h *Handler) savePortalFeaturesOfProfiles(ctx context.Context, tenantID string, change portalaccess.Change) error {
	current, _, err := store.PortalAccessSettings{}.Load(ctx, tenantID)
	if err != nil {
		return err
	}
	next, err := current.Apply(change, portalaccess.Keep{Profile: keepProfiles(tenantID)})
	if err != nil || maps.EqualFunc(current.Profiles, next.Profiles, maps.Equal) {
		return err
	}
	_, err = h.savePortalAccess(ctx, tenantID, change)
	return err
}

func writePortalAccessError(c *gin.Context, err error) {
	var unknown portalaccess.UnknownFeatureError
	switch {
	case errors.As(err, &unknown):
		writeError(c, http.StatusBadRequest, "unknown_portal_feature", "没有这项门户功能："+string(unknown.Feature))
	case errors.Is(err, store.ErrPortalAccessNotPersistent):
		writeError(c, http.StatusServiceUnavailable, "portal_access_not_persistent", "没有可用的数据库，设置无法保存")
	default:
		writeInternalError(c, "保存门户功能权限", err)
	}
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
	if !ok || !h.portalFeatureGiven(c, user, feature) {
		return enduser.User{}, false
	}
	return user, true
}

// portalFeatureGiven reports whether the tenant gives the user that feature, and
// answers the request if it does not.
func (h *Handler) portalFeatureGiven(c *gin.Context, user enduser.User, feature portalaccess.Feature) bool {
	settings, _, err := store.PortalAccessSettings{}.Load(c.Request.Context(), user.TenantID)
	if err != nil {
		writeInternalError(c, "读取门户功能权限", err)
		return false
	}
	if !settings.Allowed(accountPortalScope(user), feature) {
		writeError(c, http.StatusForbidden, "portal_feature_off", "管理员没有为你的账号开放这项功能")
		return false
	}
	return true
}

func accountPortalScope(user enduser.User) portalaccess.Scope {
	return portalaccess.Scope{AccountID: strings.TrimSpace(user.ID), ProfileID: strings.TrimSpace(user.PermissionProfileID)}
}

// publicSubjectAllowed answers the same for the lookups that also accept a bare
// API key.
func (h *Handler) publicSubjectAllowed(c *gin.Context, subject publicUsageSubject, feature portalaccess.Feature) (bool, error) {
	settings, scope, err := h.publicSubjectAccess(c, subject)
	return err == nil && settings.Allowed(scope, feature), err
}

// publicSubjectAccess returns the tenant's settings and whose switches apply to
// the subject: a portal session has the account's, a key its own and then those
// of the account it belongs to. A key without an account follows the profile it
// is bound to itself.
func (h *Handler) publicSubjectAccess(c *gin.Context, subject publicUsageSubject) (portalaccess.Settings, portalaccess.Scope, error) {
	ctx := c.Request.Context()
	settings, _, err := store.PortalAccessSettings{}.Load(ctx, subject.TenantID)
	if err != nil {
		return portalaccess.Settings{}, portalaccess.Scope{}, err
	}
	if row := subject.APIKeyRow; row != nil {
		scope, err := keyPortalScope(*row)
		return settings, scope, err
	}
	if subject.EndUserID == "" {
		return settings, portalaccess.Scope{}, nil
	}
	user, err := h.endUserService().GetUser(ctx, subject.TenantID, subject.EndUserID)
	return settings, accountPortalScope(user), err
}

func keyPortalScope(row usage.APIKeyRow) (portalaccess.Scope, error) {
	scope := portalaccess.Scope{ProfileID: strings.TrimSpace(row.PermissionProfileID)}
	if ownerID := strings.TrimSpace(row.EndUserID); ownerID != "" {
		// Without the account nobody can tell what its profile withholds.
		account := usage.GetEndUserQuota(ownerID)
		if account == nil {
			return portalaccess.Scope{}, enduser.ErrNotFound
		}
		scope = portalaccess.Scope{AccountID: ownerID, ProfileID: strings.TrimSpace(account.PermissionProfileID)}
	}
	scope.KeyID = strings.TrimSpace(row.ID)
	return scope, nil
}
