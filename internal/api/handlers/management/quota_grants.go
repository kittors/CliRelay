package management

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/billing"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
)

// Adding to what an account or a key may use in all, as buying a quota pack does
// but without an order:
//
//	POST /end-users/:id/quota-grants        a portal account
//	POST /api-key-entries/:id/quota-grants  one API key, of an account or without one
//
// The body says how much to add, not the new limit: the limit is worked out from
// what is stored, so that nobody has to, and two grants at once both count.

type quotaGrantBody struct {
	Cost     float64 `json:"cost"`
	Requests int64   `json:"requests"`
	Tokens   int64   `json:"tokens"`
}

func (h *Handler) PostEndUserQuotaGrant(c *gin.Context) {
	user, ok := h.portalAccount(c, strings.TrimSpace(effectiveTenantID(c)))
	if ok {
		h.grantQuota(c, billing.TargetKindEndUser, user.ID, "end_user")
	}
}

func (h *Handler) PostAPIKeyQuotaGrant(c *gin.Context) {
	row, ok := portalKeyRow(c, strings.TrimSpace(effectiveTenantID(c)))
	if !ok {
		return
	}
	// The limits of the account a key belongs to go up with the key's, and those
	// take the permission to change accounts.
	principal, _ := principalFromContext(c)
	if strings.TrimSpace(row.EndUserID) != "" && !principal.Has("end_users.write") && !principal.PlatformAdmin {
		identityError(c, identity.ErrPermissionDenied)
		return
	}
	h.grantQuota(c, billing.TargetKindAPIKey, row.ID, "api_key")
}

func (h *Handler) grantQuota(c *gin.Context, kind billing.TargetKind, targetID, resource string) {
	var body quotaGrantBody
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	tenantID := strings.TrimSpace(effectiveTenantID(c))
	grant := billing.QuotaGrant{CostUSD: body.Cost, Requests: body.Requests, Tokens: body.Tokens}
	err := h.billingService().GrantQuota(c.Request.Context(), tenantID, kind, targetID, grant)
	var invalid *billing.FieldError
	switch {
	case errors.As(err, &invalid):
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{
			"code": "invalid_quota_grant", "message": invalid.Error(), "details": gin.H{"field": invalid.Field},
		}})
		return
	case errors.Is(err, billing.ErrNotFound):
		writeError(c, http.StatusNotFound, "not_found", "没有找到要加额度的用户或 API Key")
		return
	case errors.Is(err, billing.ErrUnavailable):
		writeServiceUnavailableError(c, "额度")
		return
	case err != nil:
		writeInternalError(c, "加额度", err)
		return
	}
	if audit := identity.Default(); audit != nil {
		principal, _ := principalFromContext(c)
		audit.RecordAudit(c.Request.Context(), identity.AuditEvent{
			TenantID: tenantID, ActorKind: principal.Kind, ActorUserID: principal.User.ID, ActorSessionID: principal.SessionID,
			Action: resource + ".quota.grant", ResourceType: resource, ResourceID: targetID, Result: "success",
			Changes: map[string]any{"cost": body.Cost, "requests": body.Requests, "tokens": body.Tokens},
		})
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
