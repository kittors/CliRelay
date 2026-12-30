package management

import (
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

// sensitiveWordsFeature stands for a user's own sensitive words in what one user
// gets. It is no portalaccess.Feature: the tenant gives it per account (package
// contentmoderation).
const sensitiveWordsFeature portalaccess.Feature = "sensitive-words"

type subjectPortalFeature struct {
	ID      portalaccess.Feature `json:"id"`
	Allowed bool                 `json:"allowed"`
	Source  portalaccess.Source  `json:"source"`
	// BlockedBy is the feature this one is a part of, when that one is off. The
	// source is then the setting that turned that one off.
	BlockedBy portalaccess.Feature `json:"blocked_by,omitempty"`
	// Missing is what keeps an allowed feature from showing anything yet.
	Missing billing.MissingStep `json:"missing,omitempty"`
	// Own is this account's or key's own switch, absent while it follows what is
	// above it. Inherited is what that says, and InheritedFrom who says it.
	Own           *bool               `json:"own,omitempty"`
	Inherited     bool                `json:"inherited"`
	InheritedFrom portalaccess.Source `json:"inherited_from"`
	// Requires is the feature this one is a part of.
	Requires portalaccess.Feature `json:"requires,omitempty"`
}

// subjectPortalAccess is what one portal account, or whoever looks one API key
// up, gets.
type subjectPortalAccess struct {
	Features []subjectPortalFeature `json:"features"`
	// ProfileID and ProfileName are the permission profile that applies, empty
	// without one and for a key, which no profile decides about.
	ProfileID   string `json:"profile_id"`
	ProfileName string `json:"profile_name"`
	// AccountID and AccountName are the account a key belongs to.
	AccountID   string `json:"account_id,omitempty"`
	AccountName string `json:"account_name,omitempty"`
}

// subjectPortalChange is the body of the two PUTs: a switch of its own per
// feature, or null to follow what is above again. What it does not mention stays.
type subjectPortalChange struct {
	Features map[portalaccess.Feature]*bool `json:"features"`
}

func newSubjectPortalAccess(settings portalaccess.Settings, scope portalaccess.Scope, tenantID string, features []portalaccess.Feature) subjectPortalAccess {
	out := subjectPortalAccess{Features: []subjectPortalFeature{}}
	for _, profile := range usage.ListAPIKeyPermissionProfilesForTenant(tenantID) {
		if scope.ProfileID != "" && profile.ID == scope.ProfileID {
			out.ProfileID, out.ProfileName = profile.ID, profile.Name
		}
	}
	own, above := portalaccess.FromAccount, scope
	above.AccountID = ""
	if scope.ByKey {
		own, above = portalaccess.FromKey, portalaccess.KeyScope("")
	}
	for _, feature := range features {
		on, source := settings.On(scope, feature)
		view := subjectPortalFeature{ID: feature, Allowed: settings.Allowed(scope, feature), Source: source, Requires: portalaccess.Requires(feature)}
		view.Inherited, view.InheritedFrom = settings.On(above, feature)
		if source == own {
			view.Own = &on
		}
		// Off by its own switch: that is the one to change first.
		if blocker := settings.BlockedBy(scope, feature); on && blocker != "" {
			view.BlockedBy = blocker
			_, view.Source = settings.On(scope, blocker)
		}
		out.Features = append(out.Features, view)
	}
	return out
}

// portalAccount is the account the request names, or false after answering.
func (h *Handler) portalAccount(c *gin.Context, tenantID string) (enduser.User, bool) {
	service := h.endUserService()
	if service == nil {
		writeServiceUnavailableError(c, "终端用户服务")
		return enduser.User{}, false
	}
	user, err := service.GetUser(c.Request.Context(), tenantID, c.Param("id"))
	if err != nil {
		endUserError(c, err)
		return enduser.User{}, false
	}
	return user, true
}

// GetEndUserPortalAccess answers "why does this user not see that": what one
// portal user gets in the portal, and which setting decides it.
func (h *Handler) GetEndUserPortalAccess(c *gin.Context) {
	tenantID := strings.TrimSpace(effectiveTenantID(c))
	user, ok := h.portalAccount(c, tenantID)
	if !ok {
		return
	}
	settings, _, err := store.PortalAccessSettings{}.Load(c.Request.Context(), tenantID)
	if err != nil {
		writeInternalError(c, "读取门户功能权限", err)
		return
	}
	h.answerEndUserPortalAccess(c, tenantID, user, settings)
}

// PutEndUserPortalAccess changes the switches of one portal user.
func (h *Handler) PutEndUserPortalAccess(c *gin.Context) {
	tenantID := strings.TrimSpace(effectiveTenantID(c))
	user, ok := h.portalAccount(c, tenantID)
	if !ok {
		return
	}
	saved, ok := h.saveSubjectPortalAccess(c, tenantID, func(change map[portalaccess.Feature]*bool) portalaccess.Change {
		return portalaccess.Change{Accounts: map[string]map[portalaccess.Feature]*bool{user.ID: change}}
	})
	if ok {
		h.answerEndUserPortalAccess(c, tenantID, user, saved)
	}
}

// saveSubjectPortalAccess saves the switches in the body for the account or key
// that change puts them under, and drops those of what no longer exists.
func (h *Handler) saveSubjectPortalAccess(c *gin.Context, tenantID string, change func(map[portalaccess.Feature]*bool) portalaccess.Change) (portalaccess.Settings, bool) {
	var body subjectPortalChange
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return portalaccess.Settings{}, false
	}
	keep, err := h.portalSubjects(c.Request.Context(), tenantID)
	if err != nil {
		writeInternalError(c, "读取门户账号与 API Key", err)
		return portalaccess.Settings{}, false
	}
	saved, err := updatePortalAccess(c.Request.Context(), tenantID, change(body.Features), keep)
	if err != nil {
		writePortalAccessError(c, err)
		return portalaccess.Settings{}, false
	}
	return saved, true
}

func (h *Handler) answerEndUserPortalAccess(c *gin.Context, tenantID string, user enduser.User, settings portalaccess.Settings) {
	out := newSubjectPortalAccess(settings, accountPortalScope(user), tenantID, portalaccess.Features())
	for i := range out.Features {
		if feature := &out.Features[i]; feature.ID == portalaccess.Billing && feature.Allowed {
			feature.Missing = h.portalBillingMissing(c, tenantID, user.ID)
		}
	}
	words, err := h.contentModerationStore().GetWordPortalAccess(c.Request.Context(), tenantID)
	if err != nil {
		log.WithError(err).Warn("portal access: could not read who may keep sensitive words")
	} else {
		view := subjectPortalFeature{
			ID: sensitiveWordsFeature, Allowed: words.Allowed(user.ID), Source: portalaccess.FromTenant,
			Inherited: words.DefaultAllowed, InheritedFrom: portalaccess.FromTenant,
		}
		if own, exists := words.Overrides[user.ID]; exists {
			view.Source, view.Own = portalaccess.FromAccount, &own
		}
		out.Features = append(out.Features, view)
	}
	c.JSON(http.StatusOK, out)
}

// GetAPIKeyPortalAccess is GetEndUserPortalAccess for whoever looks up one API
// key, of a portal account or without one.
func (h *Handler) GetAPIKeyPortalAccess(c *gin.Context) {
	tenantID := strings.TrimSpace(effectiveTenantID(c))
	row, ok := portalKeyRow(c, tenantID)
	if !ok {
		return
	}
	settings, _, err := store.PortalAccessSettings{}.Load(c.Request.Context(), tenantID)
	if err != nil {
		writeInternalError(c, "读取门户功能权限", err)
		return
	}
	h.answerAPIKeyPortalAccess(c, tenantID, row, settings)
}

// PutAPIKeyPortalAccess changes the switches of one API key.
func (h *Handler) PutAPIKeyPortalAccess(c *gin.Context) {
	tenantID := strings.TrimSpace(effectiveTenantID(c))
	row, ok := portalKeyRow(c, tenantID)
	if !ok {
		return
	}
	saved, ok := h.saveSubjectPortalAccess(c, tenantID, func(change map[portalaccess.Feature]*bool) portalaccess.Change {
		return portalaccess.Change{Keys: map[string]map[portalaccess.Feature]*bool{row.ID: change}}
	})
	if ok {
		h.answerAPIKeyPortalAccess(c, tenantID, row, saved)
	}
}

func portalKeyRow(c *gin.Context, tenantID string) (usage.APIKeyRow, bool) {
	row := usage.GetAPIKeyByIDForTenant(tenantID, strings.TrimSpace(c.Param("id")))
	// A deleted key of a portal account stays as a row, for the request log.
	if row == nil || strings.HasPrefix(row.Key, "sk-deleted-") {
		writeError(c, http.StatusNotFound, "api_key_not_found", "API Key not found：该 API Key 不存在或已被删除")
		return usage.APIKeyRow{}, false
	}
	return *row, true
}

func (h *Handler) answerAPIKeyPortalAccess(c *gin.Context, tenantID string, row usage.APIKeyRow, settings portalaccess.Settings) {
	out := newSubjectPortalAccess(settings, portalaccess.KeyScope(strings.TrimSpace(row.ID)), tenantID, portalaccess.KeyFeatures())
	if ownerID := strings.TrimSpace(row.EndUserID); ownerID != "" {
		out.AccountID, out.AccountName = ownerID, usage.DisplayNameForEndUser(ownerID)
	}
	c.JSON(http.StatusOK, out)
}
