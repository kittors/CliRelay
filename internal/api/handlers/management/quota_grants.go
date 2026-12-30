package management

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/billing"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/enduser"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// Adding to what an account or a key may use in all, as buying a quota pack does
// but without an order:
//
//	GET, POST /end-users/:id/quota-grants        a portal account
//	GET, POST /api-key-entries/:id/quota-grants  one API key, of an account or without one
//
// The body says how much to add, not the new limit: the limit is worked out from
// what is stored, so that nobody has to, and two grants at once both count. GET
// says where the target stands now, and POST where it stands afterwards.

type quotaGrantBody struct {
	Cost     float64 `json:"cost"`
	Requests int64   `json:"requests"`
	Tokens   int64   `json:"tokens"`
}

// quotaStanding is the limits that apply and what was used of them.
type quotaStanding struct {
	Limits quota.Matrix `json:"limits"`
	Used   quota.Matrix `json:"used"`
}

// quotaGrantView is that for the target and, for a key of a portal account, for
// the account: its requests have to pass both.
type quotaGrantView struct {
	quotaStanding
	Account *quotaGrantAccount `json:"account,omitempty"`
}

type quotaGrantAccount struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	quotaStanding
}

func (q *publicQuota) standing() quotaStanding {
	if q == nil {
		return quotaStanding{}
	}
	return quotaStanding{Limits: q.limits, Used: q.usage.Total}
}

func (h *Handler) GetEndUserQuotaGrant(c *gin.Context) {
	if user, ok := h.portalAccount(c, strings.TrimSpace(effectiveTenantID(c))); ok {
		answerEndUserQuotaGrant(c, user)
	}
}

func answerEndUserQuotaGrant(c *gin.Context, user enduser.User) {
	quotas, err := loadPublicQuotas(publicUsageSubject{TenantID: strings.TrimSpace(user.TenantID), EndUserID: user.ID}, nil)
	if err != nil {
		writeInternalError(c, "读取额度", err)
		return
	}
	c.JSON(http.StatusOK, quotaGrantView{quotaStanding: quotas.account.standing()})
}

func (h *Handler) GetAPIKeyQuotaGrant(c *gin.Context) {
	if row, ok := portalKeyRow(c, strings.TrimSpace(effectiveTenantID(c))); ok {
		answerAPIKeyQuotaGrant(c, row)
	}
}

func answerAPIKeyQuotaGrant(c *gin.Context, row usage.APIKeyRow) {
	// A paused key has its limits all the same.
	row.Disabled = false
	quotas, err := loadPublicQuotas(publicUsageSubject{TenantID: strings.TrimSpace(row.TenantID), APIKey: row.Key}, &row)
	if err != nil {
		writeInternalError(c, "读取额度", err)
		return
	}
	view := quotaGrantView{quotaStanding: quotas.key.standing()}
	if quotas.account != nil {
		ownerID := strings.TrimSpace(row.EndUserID)
		view.Account = &quotaGrantAccount{ID: ownerID, Name: usage.DisplayNameForEndUser(ownerID), quotaStanding: quotas.account.standing()}
	}
	c.JSON(http.StatusOK, view)
}

func (h *Handler) PostEndUserQuotaGrant(c *gin.Context) {
	user, ok := h.portalAccount(c, strings.TrimSpace(effectiveTenantID(c)))
	if ok && h.grantQuota(c, billing.TargetKindEndUser, user.ID, "end_user") {
		answerEndUserQuotaGrant(c, user)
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
	if !h.grantQuota(c, billing.TargetKindAPIKey, row.ID, "api_key") {
		return
	}
	if fresh := usage.GetAPIKeyByIDForTenant(row.TenantID, row.ID); fresh != nil {
		row = *fresh
	}
	answerAPIKeyQuotaGrant(c, row)
}

// grantQuota makes the grant in the body, and reports whether it did after
// answering the request if not.
func (h *Handler) grantQuota(c *gin.Context, kind billing.TargetKind, targetID, resource string) bool {
	var body quotaGrantBody
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return false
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
		return false
	case errors.Is(err, billing.ErrNotFound):
		writeError(c, http.StatusNotFound, "not_found", "没有找到要加额度的用户或 API Key")
		return false
	case errors.Is(err, billing.ErrUnavailable):
		writeServiceUnavailableError(c, "额度")
		return false
	case err != nil:
		writeInternalError(c, "加额度", err)
		return false
	}
	if audit := identity.Default(); audit != nil {
		principal, _ := principalFromContext(c)
		audit.RecordAudit(c.Request.Context(), identity.AuditEvent{
			TenantID: tenantID, ActorKind: principal.Kind, ActorUserID: principal.User.ID, ActorSessionID: principal.SessionID,
			Action: resource + ".quota.grant", ResourceType: resource, ResourceID: targetID, Result: "success",
			Changes: map[string]any{"cost": body.Cost, "requests": body.Requests, "tokens": body.Tokens},
		})
	}
	return true
}
