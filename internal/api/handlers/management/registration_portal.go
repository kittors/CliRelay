package management

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/enduser"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/mailer"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/signup"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	log "github.com/sirupsen/logrus"
)

// Opening a portal account oneself (package signup). Nobody is signed in here:
//
//	GET  /v0/portal/registration               whether it is open, and what the form asks for
//	POST /v0/portal/registration/code          mail a code to an address
//	POST /v0/portal/registration/code/verify   exchange the code for a ticket
//	POST /v0/portal/registration/invite        what an invite code is worth
//	POST /v0/portal/registration               open the account and sign in
//
// Every one names the tenant by its slug, which comes with the link somebody was
// given. Without one they refuse, whatever the system tenant allows: the
// portal's plain address is where the users of every tenant sign in.
// Each refuses on its own while registration is closed: that the page hides its
// link keeps nobody from calling.

// SetSignupService overrides the registration service (used by unit tests).
func (h *Handler) SetSignupService(svc *signup.Service) {
	h.mu.Lock()
	h.signupSvc = svc
	h.mu.Unlock()
}

func (h *Handler) signupService() *signup.Service {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.signupSvc != nil {
		return h.signupSvc
	}
	db := usage.RuntimeDB()
	if db == nil {
		// Closed for everybody. Not kept: the database may still be starting.
		return nil
	}
	h.signupSvc = signup.NewService(signup.Options{DB: db, Users: h.endUserService(), OnAccountChanged: func() {
		if err := h.refreshAPIKeyCache(); err != nil {
			log.WithError(err).Warn("registration: a new account or a raised limit is not live on this node yet")
		}
	}})
	return h.signupSvc
}

// registrationErrors are the answers the panel has words for.
var registrationErrors = []struct {
	err     error
	status  int
	code    string
	message string
}{
	{signup.ErrClosed, http.StatusForbidden, "registration_closed", "当前没有开放注册"},
	{signup.ErrEmailInvalid, http.StatusBadRequest, "email_invalid", "邮箱地址格式不对"},
	{signup.ErrEmailDomain, http.StatusBadRequest, "email_domain_not_allowed", "不支持用这个邮箱注册"},
	{signup.ErrEmailTaken, http.StatusConflict, "email_taken", "这个邮箱已经注册过了"},
	{signup.ErrCodeWrong, http.StatusBadRequest, "email_code_wrong", "验证码不对"},
	{signup.ErrCodeExpired, http.StatusBadRequest, "email_code_expired", "验证码已过期，请重新获取"},
	{signup.ErrCodeExhausted, http.StatusBadRequest, "email_code_exhausted", "验证码输错太多次，请重新获取"},
	{signup.ErrNotVerified, http.StatusBadRequest, "email_not_verified", "邮箱验证已失效，请重新验证"},
	{signup.ErrDailyLimit, http.StatusForbidden, "registration_daily_limit", "今天的注册名额已满，请明天再来"},
	{signup.ErrInviteRequired, http.StatusBadRequest, "invite_required", "注册需要邀请码"},
	{signup.ErrInviteInvalid, http.StatusBadRequest, "invite_invalid", "邀请码不存在"},
	{signup.ErrInviteDisabled, http.StatusBadRequest, "invite_disabled", "邀请码已停用"},
	{signup.ErrInviteExpired, http.StatusBadRequest, "invite_expired", "邀请码已过期"},
	{signup.ErrInviteUsedUp, http.StatusBadRequest, "invite_used_up", "邀请码已被用完"},
	{signup.ErrInviteRepeated, http.StatusConflict, "invite_repeated", "这个邮箱已经用过这个邀请码"},
	{signup.ErrInviteTaken, http.StatusConflict, "invite_taken", "已经有这个邀请码了"},
	{signup.ErrRewardMeaningless, http.StatusBadRequest, "invite_reward_without_limit", "新账号没有总额度上限，奖励无处可加"},
	{signup.ErrInvitePersonal, http.StatusConflict, "invite_personal", "这是用户自己的邀请码，只能改备注、停用或启用"},
	{signup.ErrInvitesClosed, http.StatusForbidden, "invites_closed", "当前没有开放邀请"},
	{signup.ErrTemplateInUse, http.StatusConflict, "invite_rules_in_use", "这个规则模板正在使用，换一个再删除"},
	{signup.ErrTemplateNotFound, http.StatusNotFound, "not_found", "规则模板不存在，可能已被删除"},
	{signup.ErrNotFound, http.StatusNotFound, "not_found", "邀请码不存在，可能已被删除"},
	{signup.ErrUnavailable, http.StatusServiceUnavailable, "registration_not_persistent", "没有可用的数据库，注册无法使用"},
	{signup.ErrNotPersistent, http.StatusServiceUnavailable, "registration_not_persistent", "没有可用的数据库，注册设置无法保存"},
}

// respondRegistrationError answers both the visitor and the operator. What a
// mail server said goes to the operator only, who asked for a test.
func respondRegistrationError(c *gin.Context, err error) {
	var wait *signup.WaitError
	var wrong *signup.CodeWrongError
	var send *mailer.SendError
	switch {
	case writePasswordPolicyError(c, err):
		return
	case errors.As(err, &wait):
		code, message := "email_code_wait", "验证码刚发过，请稍后再试"
		if wait.Daily {
			code, message = "email_code_daily_limit", "这个邮箱今天收到的验证码太多了，请明天再试"
		}
		abortLoginLocked(c, code, message, wait.Wait)
		return
	case errors.As(err, &wrong):
		abortError(c, http.StatusBadRequest, "email_code_wrong", "验证码不对", map[string]any{"remaining": wrong.Remaining})
		return
	case errors.As(err, &send):
		// 424 rather than 502: Cloudflare replaces a 502 with a page of its own.
		abortError(c, http.StatusFailedDependency, "mail_send_failed", "验证码没能发出去，请稍后再试")
		return
	}
	for _, known := range registrationErrors {
		if errors.Is(err, known.err) {
			abortError(c, known.status, known.code, known.message)
			return
		}
	}
	endUserError(c, err)
}

// registrationTenant resolves who the visitor wants an account with.
func (h *Handler) registrationTenant(c *gin.Context, slug string) (*signup.Service, string, bool) {
	svc := h.signupService()
	if svc == nil {
		respondRegistrationError(c, signup.ErrClosed)
		return nil, "", false
	}
	tenant, err := svc.Tenant(c.Request.Context(), slug)
	if err != nil {
		respondRegistrationError(c, err)
		return nil, "", false
	}
	return svc, tenant.ID, true
}

// signupAllowed turns away a client that got too much wrong lately.
func (h *Handler) signupAllowed(c *gin.Context, key throttleKey) bool {
	d := h.throttleEvaluate(c, key, time.Now())
	if d.Outcome == outcomeAllow {
		return true
	}
	h.noteThrottledAttempt(c, key, "")
	abortThrottled(c, d)
	return false
}

// signupMistake counts a wrong code against the client. It proves nothing about
// any account's secret, so it never leads to a ban.
func (h *Handler) signupMistake(c *gin.Context, key throttleKey, err error) {
	for _, mistake := range []error{
		signup.ErrCodeWrong, signup.ErrCodeExhausted, signup.ErrNotVerified, signup.ErrEmailTaken,
		signup.ErrInviteInvalid, signup.ErrInviteDisabled, signup.ErrInviteExpired, signup.ErrInviteUsedUp,
	} {
		if errors.Is(err, mistake) {
			h.noteNonCredentialFailure(c, key, h.throttleCharge(c, key, time.Now()), mistake.Error())
			return
		}
	}
}

func (h *Handler) GetPortalRegistration(c *gin.Context) {
	closed := gin.H{"open": false}
	svc := h.signupService()
	if svc == nil {
		c.JSON(http.StatusOK, closed)
		return
	}
	tenant, err := svc.Tenant(c.Request.Context(), c.Query("tenant"))
	if errors.Is(err, signup.ErrClosed) {
		c.JSON(http.StatusOK, closed)
		return
	}
	var status signup.Status
	if err == nil {
		status, err = svc.Status(c.Request.Context(), tenant.ID)
	}
	if err != nil {
		respondRegistrationError(c, err)
		return
	}
	if !status.Open {
		c.JSON(http.StatusOK, closed)
		return
	}
	settings := status.Settings
	// Only an allow list is worth telling: it says what to type. A deny list would
	// just say which addresses somebody has had trouble with.
	domains := []string{}
	if settings.DomainMode == signup.DomainsAllow {
		domains = settings.Domains
	}
	// The system tenant is the gateway itself. Its name is a label for the console
	// and would tell a visitor nothing.
	name := tenant.Name
	if tenant.ID == identity.SystemTenantID {
		name = ""
	}
	c.JSON(http.StatusOK, gin.H{
		"open":               true,
		"tenant_name":        name,
		"email_verification": settings.EmailVerification,
		"invite_codes":       settings.InviteField(),
		"invite_required":    settings.InviteNeeded(),
		"email_domains":      domains,
		"initial_credit_usd": settings.InitialCreditUSD,
	})
}

func (h *Handler) PostPortalRegistrationCode(c *gin.Context) {
	// Charged whatever comes of it: every call costs a hash, and most of them a mail.
	key := h.clientThrottleKey(c, scopeSignupMail)
	if d := h.throttleCharge(c, key, time.Now()); d.Outcome != outcomeAllow {
		h.noteNonCredentialFailure(c, key, d, "verification mail rate limit")
		abortThrottled(c, d)
		return
	}
	var body struct {
		Tenant string `json:"tenant"`
		Email  string `json:"email"`
		Locale string `json:"locale"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	svc, tenantID, ok := h.registrationTenant(c, body.Tenant)
	if !ok {
		return
	}
	tenantKey := throttleKey{Scope: scopeSignupTenant, Value: tenantID}
	if !h.signupAllowed(c, tenantKey) {
		return
	}
	sent, err := svc.SendCode(c.Request.Context(), tenantID, body.Email, body.Locale)
	var failed *mailer.SendError
	if err == nil || errors.As(err, &failed) {
		h.throttleCharge(c, tenantKey, time.Now())
	}
	if err != nil {
		respondRegistrationError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"resend_after_seconds": int(sent.ResendAfter.Seconds()),
		"expires_in_seconds":   int(sent.ExpiresIn.Seconds()),
	})
}

func (h *Handler) PostPortalRegistrationCodeVerify(c *gin.Context) {
	key := h.clientThrottleKey(c, scopeSignup)
	if !h.signupAllowed(c, key) {
		return
	}
	var body struct {
		Tenant string `json:"tenant"`
		Email  string `json:"email"`
		Code   string `json:"code"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	svc, tenantID, ok := h.registrationTenant(c, body.Tenant)
	if !ok {
		return
	}
	ticket, lifetime, err := svc.VerifyCode(c.Request.Context(), tenantID, body.Email, body.Code)
	if err != nil {
		h.signupMistake(c, key, err)
		respondRegistrationError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ticket": ticket, "expires_in_seconds": int(lifetime.Seconds())})
}

func (h *Handler) PostPortalRegistrationInvite(c *gin.Context) {
	key := h.clientThrottleKey(c, scopeSignup)
	if !h.signupAllowed(c, key) {
		return
	}
	var body struct {
		Tenant string `json:"tenant"`
		Code   string `json:"invite_code"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	svc, tenantID, ok := h.registrationTenant(c, body.Tenant)
	if !ok {
		return
	}
	preview, err := svc.PreviewInvite(c.Request.Context(), tenantID, body.Code)
	if err != nil {
		h.signupMistake(c, key, err)
		respondRegistrationError(c, err)
		return
	}
	c.JSON(http.StatusOK, preview)
}

func (h *Handler) PostPortalRegistration(c *gin.Context) {
	key := h.clientThrottleKey(c, scopeSignup)
	if !h.signupAllowed(c, key) {
		return
	}
	var body struct {
		Tenant     string `json:"tenant"`
		Email      string `json:"email"`
		Ticket     string `json:"ticket"`
		Password   string `json:"password"`
		InviteCode string `json:"invite_code"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	svc, tenantID, ok := h.registrationTenant(c, body.Tenant)
	if !ok {
		return
	}
	result, err := svc.Register(c.Request.Context(), tenantID, signup.Request{
		Email: body.Email, Ticket: body.Ticket, Password: body.Password,
		InviteCode: strings.TrimSpace(body.InviteCode), UserAgent: c.GetHeader("User-Agent"),
	})
	if err != nil {
		h.signupMistake(c, key, err)
		respondRegistrationError(c, err)
		return
	}
	// Opened accounts count as well, or one client could open any number.
	h.throttleCharge(c, key, time.Now())
	h.noteAuthSuccess(c, key, result.Session.User.Username)
	session := result.Session
	display, err := accountPortalDisplay(c.Request.Context(), session.User)
	if err != nil {
		log.WithError(err).Warn("portal: could not read which figures the account may see")
	}
	session.User = portalUserView(session.User, display)
	c.JSON(http.StatusOK, struct {
		enduser.LoginResult
		InitialCreditUSD float64 `json:"initial_credit_usd"`
		RewardUSD        float64 `json:"reward_usd"`
	}{session, result.InitialCreditUSD, result.RewardUSD})
}
