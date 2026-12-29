package management

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/billing"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/store"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalaccess"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	log "github.com/sirupsen/logrus"
)

// sensitiveWordsFeature stands for a user's own sensitive words in what one user
// gets. It is no portalaccess.Feature: the tenant gives it per account (package
// contentmoderation).
const sensitiveWordsFeature portalaccess.Feature = "sensitive-words"

// portalAccessSource says which setting decides what a user gets.
type portalAccessSource string

const (
	portalAccessFromTenant  portalAccessSource = "tenant"
	portalAccessFromProfile portalAccessSource = "profile"
	portalAccessFromAccount portalAccessSource = "account"
)

type endUserPortalFeature struct {
	ID      portalaccess.Feature `json:"id"`
	Allowed bool                 `json:"allowed"`
	Source  portalAccessSource   `json:"source"`
	// BlockedBy is the feature this one is a part of, when that one is off. The
	// source is then the setting that turned that one off.
	BlockedBy portalaccess.Feature `json:"blocked_by,omitempty"`
	// Missing is what keeps an allowed feature from showing anything yet.
	Missing billing.MissingStep `json:"missing,omitempty"`
}

type endUserPortalAccess struct {
	Features []endUserPortalFeature `json:"features"`
	// ProfileID and ProfileName are the permission profile the user is bound to,
	// empty without one.
	ProfileID   string `json:"profile_id"`
	ProfileName string `json:"profile_name"`
}

// GetEndUserPortalAccess answers "why does this user not see that": what one
// portal user gets in the portal, and which setting decides it.
func (h *Handler) GetEndUserPortalAccess(c *gin.Context) {
	service := h.endUserService()
	if service == nil {
		writeServiceUnavailableError(c, "终端用户服务")
		return
	}
	ctx, tenantID := c.Request.Context(), strings.TrimSpace(effectiveTenantID(c))
	user, err := service.GetUser(ctx, tenantID, c.Param("id"))
	if err != nil {
		endUserError(c, err)
		return
	}
	settings, _, err := store.PortalAccessSettings{}.Load(ctx, tenantID)
	if err != nil {
		writeInternalError(c, "读取门户功能权限", err)
		return
	}
	out := endUserPortalAccess{Features: []endUserPortalFeature{}}
	boundID := strings.TrimSpace(user.PermissionProfileID)
	for _, profile := range usage.ListAPIKeyPermissionProfilesForTenant(tenantID) {
		if boundID != "" && profile.ID == boundID {
			out.ProfileID, out.ProfileName = profile.ID, profile.Name
		}
	}
	for _, feature := range portalaccess.Features() {
		view := endUserPortalFeature{ID: feature, Allowed: settings.Allowed(boundID, feature), Source: portalAccessFromTenant}
		view.BlockedBy = settings.BlockedBy(boundID, feature)
		decider := feature
		if on, _ := settings.On(boundID, feature); !on {
			// Off by its own switch: that is the one to change first.
			view.BlockedBy = ""
		} else if view.BlockedBy != "" {
			decider = view.BlockedBy
		}
		if _, exception := settings.On(boundID, decider); exception {
			view.Source = portalAccessFromProfile
		}
		if feature == portalaccess.Billing && view.Allowed {
			view.Missing = h.portalBillingMissing(c, tenantID, user.ID)
		}
		out.Features = append(out.Features, view)
	}
	words, err := h.contentModerationStore().GetWordPortalAccess(ctx, tenantID)
	if err != nil {
		log.WithError(err).Warn("portal access: could not read who may keep sensitive words")
	} else {
		view := endUserPortalFeature{ID: sensitiveWordsFeature, Allowed: words.Allowed(user.ID), Source: portalAccessFromTenant}
		if _, own := words.Overrides[user.ID]; own {
			view.Source = portalAccessFromAccount
		}
		out.Features = append(out.Features, view)
	}
	c.JSON(http.StatusOK, out)
}
