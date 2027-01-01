package management

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/mailer"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/signup"
)

// How a tenant takes sign-ups, and the mail they need (packages signup, mailer):
//
//	GET    /registration                       settings, what is still missing, mail channel, totals
//	PUT    /registration/settings              change some of the settings
//	PUT    /registration/home                  whether the portal's plain address signs up here (platform)
//	PUT    /registration/mail                  the mail channel, as a whole
//	POST   /registration/mail/test             send a mail through it
//	GET    /registration/invite-codes          list
//	POST   /registration/invite-codes          one of the operator's wording, or a batch
//	POST   /registration/invite-codes/batch    enable, disable or delete several
//	PATCH  /registration/invite-codes/:id      change one
//	DELETE /registration/invite-codes/:id      remove one; who used it stays on record
//	GET    /registration/records               who signed up, with which code, and what they got

func (h *Handler) registrationAdmin(c *gin.Context) (*signup.Service, string, bool) {
	svc := h.signupService()
	if svc == nil {
		respondRegistrationError(c, signup.ErrUnavailable)
		return nil, "", false
	}
	return svc, effectiveTenantID(c), true
}

func auditRegistration(c *gin.Context, action, resource, id string, changes map[string]any) {
	audit := identity.Default()
	if audit == nil {
		return
	}
	principal, _ := principalFromContext(c)
	audit.RecordAudit(c.Request.Context(), identity.AuditEvent{
		TenantID: effectiveTenantID(c), ActorKind: principal.Kind, ActorUserID: principal.User.ID, ActorSessionID: principal.SessionID,
		Action: action, ResourceType: resource, ResourceID: id, Result: "success", Changes: changes,
	})
}

func respondRegistrationAdminError(c *gin.Context, err error) {
	var setting *signup.FieldError
	var mail *mailer.FieldError
	var send *mailer.SendError
	switch {
	case errors.As(err, &setting):
		writeError(c, http.StatusBadRequest, "invalid_field", setting.Error(), map[string]any{"field": setting.Field, "reason": setting.Reason})
	case errors.As(err, &mail):
		writeError(c, http.StatusBadRequest, "invalid_field", mail.Error(), map[string]any{"field": mail.Field, "reason": mail.Reason})
	case errors.As(err, &send):
		writeError(c, http.StatusFailedDependency, "mail_send_failed", send.Error(), map[string]any{"reason": send.Reason, "detail": send.Detail})
	default:
		respondRegistrationError(c, err)
	}
}

func (h *Handler) respondRegistration(c *gin.Context, svc *signup.Service, tenantID string) {
	status, err := svc.Status(c.Request.Context(), tenantID)
	if err != nil {
		respondRegistrationAdminError(c, err)
		return
	}
	stats, err := svc.Stats(c.Request.Context(), tenantID)
	if err != nil {
		respondRegistrationAdminError(c, err)
		return
	}
	missing := status.Missing
	if missing == nil {
		missing = []signup.Missing{}
	}
	home, err := svc.Home(c.Request.Context())
	if err != nil && !errors.Is(err, signup.ErrClosed) {
		respondRegistrationAdminError(c, err)
		return
	}
	principal, _ := principalFromContext(c)
	here := home.ID == tenantID
	// The address names the tenant whenever the plain one leads elsewhere, and a
	// business tenant's always: it was handed out, and the home may move on.
	slug := ""
	if (tenantID != identity.SystemTenantID || !here) && principal.EffectiveTenant.ID == tenantID {
		slug = principal.EffectiveTenant.Slug
	}
	// Which other tenant has it is for those to know who can move it.
	elsewhere := ""
	if !here && home.ID != identity.SystemTenantID && principal.Has(permissionRegistrationHome) {
		elsewhere = home.Name
	}
	c.JSON(http.StatusOK, gin.H{
		"settings":       status.Settings,
		"open":           status.Open,
		"missing":        missing,
		"reward_applies": status.RewardApplies,
		"mail":           status.Mail.View(),
		"stats":          stats,
		"tenant_slug":    slug,
		"home":           here,
		"home_tenant":    elsewhere,
	})
}

func (h *Handler) GetRegistration(c *gin.Context) {
	if svc, tenantID, ok := h.registrationAdmin(c); ok {
		h.respondRegistration(c, svc, tenantID)
	}
}

func (h *Handler) PutRegistrationSettings(c *gin.Context) {
	svc, tenantID, ok := h.registrationAdmin(c)
	if !ok {
		return
	}
	var change signup.Change
	if err := c.ShouldBindJSON(&change); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	// Switching on what cannot work yet is allowed: the answer says what is
	// missing, and visitors see a closed form until it is there.
	settings, err := signup.UpdateSettings(c.Request.Context(), tenantID, change, nil)
	if err != nil {
		respondRegistrationAdminError(c, err)
		return
	}
	auditRegistration(c, "registration.settings.update", "portal_registration", tenantID, map[string]any{
		"enabled": settings.Enabled, "email_verification": settings.EmailVerification,
		"invite_codes": settings.InviteCodes, "invite_required": settings.InviteRequired,
		"permission_profile_id": settings.PermissionProfileID, "initial_credit_usd": settings.InitialCreditUSD,
		"daily_limit": settings.DailyLimit,
	})
	h.respondRegistration(c, svc, tenantID)
}

// permissionRegistrationHome: the portal's front page belongs to the platform,
// so a tenant's own administrators cannot claim it.
const permissionRegistrationHome = "platform.tenants.update"

func (h *Handler) PutRegistrationHome(c *gin.Context) {
	svc, tenantID, ok := h.registrationAdmin(c)
	if !ok {
		return
	}
	var body struct {
		Home *bool `json:"home"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Home == nil {
		writeInvalidBodyError(c, err)
		return
	}
	if err := svc.SetHome(c.Request.Context(), tenantID, *body.Home); err != nil {
		respondRegistrationAdminError(c, err)
		return
	}
	auditRegistration(c, "registration.home.update", "portal_registration", tenantID, map[string]any{"home": *body.Home})
	h.respondRegistration(c, svc, tenantID)
}

func (h *Handler) PutRegistrationMail(c *gin.Context) {
	svc, tenantID, ok := h.registrationAdmin(c)
	if !ok {
		return
	}
	var input mailer.Input
	if err := c.ShouldBindJSON(&input); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	principal, _ := principalFromContext(c)
	settings, err := svc.Mail().Save(c.Request.Context(), tenantID, input, principal.User.Username)
	if err != nil {
		respondRegistrationAdminError(c, err)
		return
	}
	auditRegistration(c, "registration.mail.update", "mail_settings", tenantID, map[string]any{
		"provider": settings.Provider, "from_address": settings.FromAddress, "smtp_host": settings.SMTPHost,
	})
	h.respondRegistration(c, svc, tenantID)
}

func (h *Handler) PostRegistrationMailTest(c *gin.Context) {
	svc, tenantID, ok := h.registrationAdmin(c)
	if !ok {
		return
	}
	var body struct {
		To     string `json:"to"`
		Locale string `json:"locale"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	// The same budget as the codes: a test is a mail to any address as well.
	key := throttleKey{Scope: scopeSignupTenant, Value: tenantID}
	if !h.signupAllowed(c, key) {
		return
	}
	h.throttleCharge(c, key, time.Now())
	if _, err := svc.TestMail(c.Request.Context(), tenantID, body.To, body.Locale); err != nil {
		respondRegistrationAdminError(c, err)
		return
	}
	h.respondRegistration(c, svc, tenantID)
}

func registrationPage(c *gin.Context) signup.Page {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "50"))
	return signup.PageOf(page, size)
}

func (h *Handler) GetRegistrationInviteCodes(c *gin.Context) {
	svc, tenantID, ok := h.registrationAdmin(c)
	if !ok {
		return
	}
	items, total, err := svc.Invites(c.Request.Context(), tenantID, signup.InviteFilter{
		Status: signup.InviteStatus(strings.TrimSpace(c.Query("status"))), Query: c.Query("search"), Page: registrationPage(c),
	})
	if err != nil {
		respondRegistrationAdminError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": total})
}

func (h *Handler) PostRegistrationInviteCodes(c *gin.Context) {
	svc, tenantID, ok := h.registrationAdmin(c)
	if !ok {
		return
	}
	var input signup.NewInvites
	if err := c.ShouldBindJSON(&input); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	principal, _ := principalFromContext(c)
	items, err := svc.CreateInvites(c.Request.Context(), tenantID, input, principal.User.Username)
	if err != nil {
		respondRegistrationAdminError(c, err)
		return
	}
	auditRegistration(c, "registration.invite.create", "invite_code", items[0].ID, map[string]any{
		"count": len(items), "reward_usd": items[0].RewardUSD, "max_uses": items[0].MaxUses, "expires_at": items[0].ExpiresAt,
	})
	c.JSON(http.StatusCreated, gin.H{"items": items})
}

func (h *Handler) PatchRegistrationInviteCode(c *gin.Context) {
	svc, tenantID, ok := h.registrationAdmin(c)
	if !ok {
		return
	}
	var patch signup.InvitePatch
	if err := c.ShouldBindJSON(&patch); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	invite, err := svc.UpdateInvite(c.Request.Context(), tenantID, c.Param("id"), patch)
	if err != nil {
		respondRegistrationAdminError(c, err)
		return
	}
	auditRegistration(c, "registration.invite.update", "invite_code", invite.ID, map[string]any{
		"enabled": invite.Enabled, "reward_usd": invite.RewardUSD, "max_uses": invite.MaxUses, "expires_at": invite.ExpiresAt,
	})
	c.JSON(http.StatusOK, invite)
}

func (h *Handler) DeleteRegistrationInviteCode(c *gin.Context) {
	svc, tenantID, ok := h.registrationAdmin(c)
	if !ok {
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	deleted, err := svc.BatchInvites(c.Request.Context(), tenantID, signup.InviteDelete, []string{id})
	if err == nil && deleted == 0 {
		err = signup.ErrNotFound
	}
	if err != nil {
		respondRegistrationAdminError(c, err)
		return
	}
	auditRegistration(c, "registration.invite.delete", "invite_code", id, nil)
	c.Status(http.StatusNoContent)
}

func (h *Handler) PostRegistrationInviteCodesBatch(c *gin.Context) {
	svc, tenantID, ok := h.registrationAdmin(c)
	if !ok {
		return
	}
	var body struct {
		Action signup.InviteAction `json:"action"`
		IDs    []string            `json:"ids"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	changed, err := svc.BatchInvites(c.Request.Context(), tenantID, body.Action, body.IDs)
	if err != nil {
		respondRegistrationAdminError(c, err)
		return
	}
	auditRegistration(c, "registration.invite."+string(body.Action), "invite_code", "", map[string]any{"ids": body.IDs, "count": changed})
	c.JSON(http.StatusOK, gin.H{"changed": changed})
}

func (h *Handler) GetRegistrationRecords(c *gin.Context) {
	svc, tenantID, ok := h.registrationAdmin(c)
	if !ok {
		return
	}
	items, total, err := svc.Records(c.Request.Context(), tenantID, signup.RecordFilter{
		InviteCodeID: c.Query("invite_code_id"), Query: c.Query("search"), Page: registrationPage(c),
	})
	if err != nil {
		respondRegistrationAdminError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": total})
}
