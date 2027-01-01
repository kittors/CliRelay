package management

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/enduser"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/store"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalaccess"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	log "github.com/sirupsen/logrus"
)

// Portal auth + key management

const portalPrincipalKey = "portalEndUser"
const portalSessionKey = "portalSessionID"

// isPortalGuessFailure reports whether a portal login error means a stored
// password was actually compared and did not match.
//
// The throttle used to infer this from the HTTP status instead, charging the
// guess budget for any 401 the route produced. That swept in the refresh
// endpoint returning 401 for a session the server itself had just revoked: a
// user whose password an admin had reset arrived at the login form having
// already spent one attempt on a failure that was not theirs. A cooldown that
// turned the request away, a disabled account and an infrastructure error carry
// no information about the password either, so none of them may consume the
// budget. The failure that arms a cooldown is different: its password was
// compared, so it arrives as a *loginlockout.FailureError and is charged — it
// used to arrive as a bare cooldown and was the one guess never counted.
func isPortalGuessFailure(err error) bool {
	return errors.Is(err, enduser.ErrInvalidCredentials)
}

func (h *Handler) PostPortalLogin(c *gin.Context) {
	now := time.Now()
	// Evaluated before the body is even parsed: Login runs an unconditional
	// bcrypt compare (cost 10) for every request, including ones naming a user
	// that does not exist, so a throttled caller must never reach it.
	ipKey := h.clientThrottleKey(c, scopePortalPassword)
	if d := h.throttleEvaluate(c, ipKey, now); d.Outcome != outcomeAllow {
		h.noteThrottledAttempt(c, ipKey, "")
		abortLoginThrottled(c, d)
		return
	}
	svc := h.endUserService()
	if svc == nil {
		writeServiceUnavailableError(c, "终端用户门户服务")
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || strings.TrimSpace(body.Username) == "" || body.Password == "" {
		endUserError(c, enduser.ErrInvalidCredentials)
		return
	}
	// The account bucket is the layer that actually stops guessing: it survives
	// an attacker rotating source addresses, which the per-IP bucket cannot.
	// Behind a reverse proxy with no trusted-proxies configured every client
	// shares one IP bucket, which makes this the only bucket that discriminates.
	acctKey := accountThrottleKey(scopePortalAccount, enduser.NormalizeUsername(body.Username))
	if d := h.throttleEvaluate(c, acctKey, now); d.Outcome != outcomeAllow {
		h.noteThrottledAttempt(c, acctKey, body.Username)
		abortLoginThrottled(c, d)
		return
	}
	result, err := svc.Login(c.Request.Context(), body.Username, body.Password, c.GetHeader("User-Agent"))
	if err != nil {
		if isPortalGuessFailure(err) {
			ipDecision := h.throttleCharge(c, ipKey, now)
			d := h.throttleCharge(c, acctKey, now)
			h.logAuthFailure(c, acctKey, d)
			// One attempt, one record: the two charges above are two views of
			// the same failure. The username is passed through so an operator
			// can answer "why can this person not log in" from the attempt log
			// instead of correlating web-server access logs by timestamp.
			h.noteCredentialFailure(c, acctKey, d, body.Username, "invalid portal credentials")
			h.respondCredentialFailure(c, err, acctKey, ipDecision, d)
			return
		}
		endUserError(c, err)
		return
	}
	// NIST SP 800-63B 5.2.2: a success clears that account's failures, never the
	// per-IP quota.
	h.loginThrottle.recordSuccess(acctKey)
	h.noteAuthSuccess(c, acctKey, body.Username)
	h.answerPortalSession(c, result)
}

func (h *Handler) PostPortalRefresh(c *gin.Context) {
	// Its own bucket, never the password bucket. Refresh tokens are 256-bit
	// random values, so a failure here is almost always an expired or revoked
	// session rather than a guess; charging it against the login budget meant
	// routine session expiry ate into the attempts a user needed to sign in.
	refreshKey := h.clientThrottleKey(c, scopeRefresh)
	if d := h.throttleCharge(c, refreshKey, time.Now()); d.Outcome != outcomeAllow {
		h.noteNonCredentialFailure(c, refreshKey, d, "portal refresh endpoint rate limit")
		abortThrottled(c, d)
		return
	}
	svc := h.endUserService()
	if svc == nil {
		writeServiceUnavailableError(c, "终端用户门户服务")
		return
	}
	var body struct {
		RefreshToken string `json:"refresh_token"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || strings.TrimSpace(body.RefreshToken) == "" {
		endUserError(c, enduser.ErrSessionRevoked)
		return
	}
	result, err := svc.Refresh(c.Request.Context(), body.RefreshToken, c.GetHeader("User-Agent"))
	if err != nil {
		endUserError(c, err)
		return
	}
	h.answerPortalSession(c, result)
}

// answerPortalSession hands out a session. Not knowing what the account may see
// is no reason to keep its user out: they get the session without the figures,
// and the page asks GetPortalMe for them.
func (h *Handler) answerPortalSession(c *gin.Context, result enduser.LoginResult) {
	display, err := accountPortalDisplay(c.Request.Context(), result.User)
	if err != nil {
		log.WithError(err).Warn("portal: could not read which figures the account may see")
	}
	result.User = portalUserView(result.User, display)
	c.JSON(http.StatusOK, result)
}

func (h *Handler) authenticatePortal(c *gin.Context) (enduser.User, string, bool) {
	svc := h.endUserService()
	if svc == nil {
		writeServiceUnavailableError(c, "终端用户门户服务")
		return enduser.User{}, "", false
	}
	token := bearerToken(c)
	user, sessionID, err := svc.Authenticate(c.Request.Context(), token)
	if err != nil {
		endUserError(c, err)
		return enduser.User{}, "", false
	}
	c.Set(portalPrincipalKey, user)
	c.Set(portalSessionKey, sessionID)
	return user, sessionID, true
}

// PortalOwnsKey reports whether token is the session of the portal user apiKey
// belongs to. The portal reads its price list with the key, like anybody who
// holds it, and says so this way: its own user is shown what the account pays.
func (h *Handler) PortalOwnsKey(ctx context.Context, token, apiKey string) bool {
	token = strings.TrimSpace(token)
	if h == nil || !strings.HasPrefix(token, "cpt_") {
		return false
	}
	row := usage.GetAPIKey(strings.TrimSpace(apiKey))
	svc := h.endUserService()
	if svc == nil || row == nil || strings.TrimSpace(row.EndUserID) == "" {
		return false
	}
	user, _, err := svc.Authenticate(ctx, token)
	return err == nil && user.ID == strings.TrimSpace(row.EndUserID)
}

// portalKeyAccess requires an active portal session that is allowed to manage keys.
func (h *Handler) portalKeyAccess(c *gin.Context) (enduser.User, bool) {
	user, _, ok := h.authenticatePortal(c)
	if !ok {
		return enduser.User{}, false
	}
	if user.MustChangePassword {
		endUserError(c, enduser.ErrMustChangePassword)
		return enduser.User{}, false
	}
	return user, true
}

func (h *Handler) PostPortalLogout(c *gin.Context) {
	_, sessionID, ok := h.authenticatePortal(c)
	if !ok {
		return
	}
	_ = h.endUserService().Logout(c.Request.Context(), sessionID)
	c.Status(http.StatusNoContent)
}

func (h *Handler) GetPortalMe(c *gin.Context) {
	user, _, ok := h.authenticatePortal(c)
	if !ok {
		return
	}
	// The portal shows the limits its keys run under, so it must see the
	// profile-applied values, not the raw account row: a bound account used to
	// read "unlimited" here while the gateway enforced its profile.
	if err := decorateEndUser(&user); err != nil {
		writeInternalError(c, "获取当前门户账号详情", err)
		return
	}
	settings, _, err := store.PortalAccessSettings{}.Load(c.Request.Context(), user.TenantID)
	if err != nil {
		writeInternalError(c, "读取门户功能权限", err)
		return
	}
	features := settings.For(accountPortalScope(user))
	display := newPortalDisplay(settings, accountPortalScope(user))
	// word_policy_allowed says whether the portal offers the user sensitive
	// words of their own; an older backend does not send it and the portal
	// then offers none.
	capabilities := accessPolicyCapabilities()
	// the portal's privacy masking tab, read only: the rules that apply and the
	// user's own records (privacy_masking_portal.go)
	capabilities["privacy-masking"] = true
	capabilities["billing"] = true
	c.JSON(http.StatusOK, gin.H{
		"user":                portalUserView(user, display),
		"capabilities":        capabilities,
		"word_policy_allowed": h.portalWordAllowed(c, user),
		"billing_enabled":     features[portalaccess.Billing] && h.portalBillingEnabled(c, user),
		// Whether there is a page for inviting others (invite_rules.go).
		"invites_enabled": h.portalInvitesEnabled(c.Request.Context(), user.TenantID),
		// Which parts of the portal this user gets (portal_access.go). An older
		// backend does not send it, and everything it has is on then.
		"portal_features": features,
		// How the tenant wants the portal to look (portal_appearance.go).
		"portal_appearance": portalAppearance(c.Request.Context(), user.TenantID, false),
	})
}

func (h *Handler) PutPortalPassword(c *gin.Context) {
	user, sessionID, ok := h.authenticatePortal(c)
	if !ok {
		return
	}
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	if err := h.endUserService().ChangePassword(c.Request.Context(), user, sessionID, body.CurrentPassword, body.NewPassword); err != nil {
		endUserError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
