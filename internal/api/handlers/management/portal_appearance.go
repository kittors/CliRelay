package management

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/store"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalappearance"
	log "github.com/sirupsen/logrus"
)

// How a tenant's portal looks (package portalappearance):
//
//	GET /portal-appearance    every choice, and under key those of the key lookup
//	PUT /portal-appearance    a partial change of either
//
// The portal reads it as portal_appearance of GET /v0/portal/auth/me and as
// appearance of the public usage summary, which it asks again every minute.

func (h *Handler) GetPortalAppearance(c *gin.Context) {
	settings, _, err := store.PortalAppearanceSettings{}.Load(c.Request.Context(), strings.TrimSpace(effectiveTenantID(c)))
	if err != nil {
		writeInternalError(c, "读取门户外观", err)
		return
	}
	c.JSON(http.StatusOK, settings)
}

func (h *Handler) PutPortalAppearance(c *gin.Context) {
	var change portalappearance.Change
	if err := c.ShouldBindJSON(&change); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	saved, err := store.PortalAppearanceSettings{}.Update(c.Request.Context(), strings.TrimSpace(effectiveTenantID(c)), change)
	var invalid *portalappearance.InvalidChoiceError
	switch {
	case errors.As(err, &invalid):
		writeError(c, http.StatusBadRequest, "invalid_portal_appearance", "门户外观没有这个选项："+invalid.Error())
	case errors.Is(err, store.ErrPortalAccessNotPersistent):
		writeError(c, http.StatusServiceUnavailable, "portal_access_not_persistent", "没有可用的数据库，设置无法保存")
	case err != nil:
		writeInternalError(c, "保存门户外观", err)
	default:
		c.JSON(http.StatusOK, saved)
	}
}

// portalAppearance is the look for somebody who opens the portal, or looks a key
// up. Not being able to read it is no reason to withhold the page: nil keeps the
// look it has.
func portalAppearance(ctx context.Context, tenantID string, byKey bool) *portalappearance.Settings {
	settings, _, err := store.PortalAppearanceSettings{}.Load(ctx, tenantID)
	if err != nil {
		log.WithError(err).Warn("portal appearance: could not read the settings")
		return nil
	}
	look := settings.ForAccount()
	if byKey {
		look = settings.ForKey()
	}
	return &look
}
