package management

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/cluster"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/signup"
	log "github.com/sirupsen/logrus"
)

// What users' own invite codes give, for whoever runs the tenant:
//
//	GET    /registration/invite-rules       the templates, and the kinds of rules there are
//	POST   /registration/invite-rules       add a template
//	PUT    /registration/invite-rules/:id   change one
//	DELETE /registration/invite-rules/:id   remove one, or put a built-in one back
//
// Every one answers with all of it, so the page never has to work out what a
// change did to the rest. And for the signed-in user of the portal:
//
//	GET /v0/portal/invites   their code, what it gives, who came and what it brought

func (h *Handler) respondRulebook(c *gin.Context, svc *signup.Service, tenantID string, status int) {
	book, err := svc.Rulebook(c.Request.Context(), tenantID)
	if err != nil {
		respondRegistrationAdminError(c, err)
		return
	}
	c.JSON(status, book)
}

func (h *Handler) GetRegistrationInviteRules(c *gin.Context) {
	if svc, tenantID, ok := h.registrationAdmin(c); ok {
		h.respondRulebook(c, svc, tenantID, http.StatusOK)
	}
}

func (h *Handler) PostRegistrationInviteRules(c *gin.Context) {
	h.saveInviteRules(c, "", http.StatusCreated)
}

func (h *Handler) PutRegistrationInviteRules(c *gin.Context) {
	h.saveInviteRules(c, c.Param("id"), http.StatusOK)
}

func (h *Handler) saveInviteRules(c *gin.Context, id string, status int) {
	svc, tenantID, ok := h.registrationAdmin(c)
	if !ok {
		return
	}
	var body struct {
		Name  string       `json:"name"`
		Terms signup.Terms `json:"terms"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	saved, err := svc.SaveTemplate(c.Request.Context(), tenantID, id, body.Name, body.Terms)
	if err != nil {
		respondRegistrationAdminError(c, err)
		return
	}
	auditRegistration(c, "registration.invite_rules.save", "invite_rules", saved, map[string]any{"name": body.Name, "terms": body.Terms})
	h.respondRulebook(c, svc, tenantID, status)
}

func (h *Handler) DeleteRegistrationInviteRules(c *gin.Context) {
	svc, tenantID, ok := h.registrationAdmin(c)
	if !ok {
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	if err := svc.RemoveTemplate(c.Request.Context(), tenantID, id); err != nil {
		respondRegistrationAdminError(c, err)
		return
	}
	auditRegistration(c, "registration.invite_rules.delete", "invite_rules", id, nil)
	h.respondRulebook(c, svc, tenantID, http.StatusOK)
}

func (h *Handler) GetPortalInvites(c *gin.Context) {
	user, _, ok := h.authenticatePortal(c)
	if !ok {
		return
	}
	svc := h.signupService()
	if svc == nil {
		respondRegistrationError(c, signup.ErrInvitesClosed)
		return
	}
	// The limit it runs under, a template's share included.
	if err := decorateEndUser(&user); err != nil {
		writeInternalError(c, "获取当前门户账号详情", err)
		return
	}
	limited := user.SpendingLimit+user.ProfileSpendingLimit > 0
	page, err := svc.InvitePage(c.Request.Context(), user.TenantID, user.ID, limited, registrationPage(c))
	if err != nil {
		respondRegistrationError(c, err)
		return
	}
	c.JSON(http.StatusOK, page)
}

// portalInvitesEnabled reports whether the portal shows the page for inviting.
// Everybody's portal asks on the way in, so trouble here hides the page and no
// more than that.
func (h *Handler) portalInvitesEnabled(ctx context.Context, tenantID string) bool {
	svc := h.signupService()
	if svc == nil {
		return false
	}
	enabled, err := svc.UsersInvite(ctx, tenantID)
	if err != nil {
		log.WithError(err).Warn("portal: could not read whether users may invite")
	}
	return enabled
}

const (
	inviteRewardInterval = time.Minute
	// inviteRewardDelay lets a starting process settle first.
	inviteRewardDelay = 45 * time.Second
)

// StartInviteRewards starts (or restarts) giving the rewards whose moment has
// come. Like the alert engine it runs on the cluster leader only and costs one
// query a minute while nobody waits for anything. What was promised is given
// whatever the tenant has switched off since.
func (h *Handler) StartInviteRewards() {
	if h == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.mu.Lock()
	previous := h.stopRewards
	h.stopRewards = cancel
	h.mu.Unlock()
	if previous != nil {
		previous()
	}
	go func() {
		timer := time.NewTimer(inviteRewardDelay)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			if cluster.Default().IsLeader() {
				h.settleInviteRewards(ctx)
			}
			timer.Reset(inviteRewardInterval)
		}
	}()
}

func (h *Handler) stopInviteRewards() {
	h.mu.Lock()
	stop := h.stopRewards
	h.stopRewards = nil
	h.mu.Unlock()
	if stop != nil {
		stop()
	}
}

func (h *Handler) settleInviteRewards(ctx context.Context) {
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Errorf("invite rewards: round failed: %v", recovered)
		}
	}()
	svc := h.signupService()
	if svc == nil {
		return
	}
	given, err := svc.SettleDue(ctx)
	if err != nil && ctx.Err() == nil {
		log.WithError(err).Warn("invite rewards: round failed")
	}
	if given > 0 {
		log.Infof("invite rewards: gave %d", given)
	}
}
