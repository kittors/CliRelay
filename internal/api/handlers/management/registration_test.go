package management

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/billing"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/enduser"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/mailer"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/signup"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/testutil/portalaccounts"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

type registrationFixture struct {
	t      *testing.T
	router *gin.Engine
	// token is the session call sends along, if any.
	token string
	// sent is what left, newest last; fail makes the mail server refuse.
	sent []mailer.Message
	fail error
}

func newRegistrationFixture(t *testing.T) *registrationFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	usage.CloseDB()
	t.Cleanup(usage.CloseDB)
	if err := usage.InitDB(filepath.Join(t.TempDir(), "usage.db"), config.RequestLogStorageConfig{}, time.UTC); err != nil {
		t.Fatal(err)
	}
	db := usage.RuntimeDB()
	portalaccounts.CreateSQLiteTables(t, db)
	if err := errors.Join(signup.InitSQLiteTables(db), mailer.InitSQLiteTable(db), billing.InitSQLiteTables(db)); err != nil {
		t.Fatal(err)
	}
	for _, tenant := range [][3]string{{identity.SystemTenantID, "system", "system"}, {"00000000-0000-0000-0000-0000000000d1", "acme", "standard"}} {
		if _, err := db.Exec(`INSERT INTO tenants (id, slug, name, type, status) VALUES (?, ?, ?, ?, 'active')`, tenant[0], tenant[1], tenant[1], tenant[2]); err != nil {
			t.Fatal(err)
		}
	}
	previous := enduser.Default()
	enduser.SetDefault(enduser.NewService(db))
	t.Cleanup(func() { enduser.SetDefault(previous) })

	f := &registrationFixture{t: t, router: gin.New()}
	h := &Handler{cfg: &config.Config{}, loginThrottle: newLoginThrottle(defaultThrottlePolicies())}
	h.SetSignupService(signup.NewService(signup.Options{DB: db, Users: enduser.Default(), Send: func(_ context.Context, _ string, _ mailer.Settings, msg mailer.Message) error {
		if f.fail != nil {
			return f.fail
		}
		f.sent = append(f.sent, msg)
		return nil
	}}))
	portal := f.router.Group("/portal")
	portal.GET("/registration", h.GetPortalRegistration)
	portal.POST("/registration", h.PostPortalRegistration)
	portal.POST("/registration/code", h.PostPortalRegistrationCode)
	portal.POST("/registration/code/verify", h.PostPortalRegistrationCodeVerify)
	portal.POST("/registration/invite", h.PostPortalRegistrationInvite)
	portal.GET("/auth/me", h.GetPortalMe)
	portal.GET("/invites", h.GetPortalInvites)
	// The platform's operator, and the same one working in a business tenant.
	for prefix, tenant := range map[string]identity.Tenant{
		"/admin": {ID: identity.SystemTenantID, Slug: "system"},
		"/acme":  {ID: "00000000-0000-0000-0000-0000000000d1", Slug: "acme"},
	} {
		admin := f.router.Group(prefix, func(c *gin.Context) {
			c.Set(managementPrincipalKey, identity.Principal{EffectiveTenant: tenant, Permissions: map[string]bool{
				"end_users.write": true, "end_users.read": true,
			}})
		})
		admin.GET("", h.GetRegistration)
		admin.PUT("/settings", h.PutRegistrationSettings)
		admin.PUT("/mail", h.PutRegistrationMail)
		admin.POST("/mail/test", h.PostRegistrationMailTest)
		admin.GET("/invite-codes", h.GetRegistrationInviteCodes)
		admin.POST("/invite-codes", h.PostRegistrationInviteCodes)
		admin.POST("/invite-codes/batch", h.PostRegistrationInviteCodesBatch)
		admin.PATCH("/invite-codes/:id", h.PatchRegistrationInviteCode)
		admin.DELETE("/invite-codes/:id", h.DeleteRegistrationInviteCode)
		admin.GET("/records", h.GetRegistrationRecords)
		admin.GET("/invite-rules", h.GetRegistrationInviteRules)
		admin.POST("/invite-rules", h.PostRegistrationInviteRules)
		admin.PUT("/invite-rules/:id", h.PutRegistrationInviteRules)
		admin.DELETE("/invite-rules/:id", h.DeleteRegistrationInviteRules)
	}
	return f
}

// call fails the test unless the answer has the status and, for an error, the code.
func (f *registrationFixture) call(method, path, body string, status int, code string) map[string]any {
	f.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if f.token != "" {
		req.Header.Set("Authorization", "Bearer "+f.token)
	}
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	out := map[string]any{}
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			f.t.Fatalf("%s %s: %v in %s", method, path, err, rec.Body)
		}
	}
	if got, _ := at(out, "error", "code").(string); rec.Code != status || got != code {
		f.t.Fatalf("%s %s = %d %s, want %d %q", method, path, rec.Code, rec.Body, status, code)
	}
	return out
}

var sixDigits = regexp.MustCompile(`(?m)^\d{6}$`)

func (f *registrationFixture) code() string {
	f.t.Helper()
	if len(f.sent) == 0 {
		f.t.Fatal("no mail was sent")
	}
	return sixDigits.FindString(f.sent[len(f.sent)-1].Text)
}

const mailForm = `{"provider":"smtp","from_address":"no-reply@relay.example","smtp_host":"smtp.relay.example","smtp_username":"relay","smtp_password":"s3cret-mail"}`

// open does what an operator does: mail, a test of it, a credit, the switch.
func (f *registrationFixture) open() {
	f.t.Helper()
	f.call(http.MethodPut, "/admin/mail", mailForm, 200, "")
	f.call(http.MethodPost, "/admin/mail/test", `{"to":"me@relay.example","locale":"en"}`, 200, "")
	f.call(http.MethodPut, "/admin/settings", `{"enabled":true,"invite_codes":true,"initial_credit_usd":2}`, 200, "")
}

// expectClosed wants a visitor to find nothing, whichever way they ask.
func (f *registrationFixture) expectClosed(step, tenant string) {
	f.t.Helper()
	if got := f.call(http.MethodGet, "/portal/registration?tenant="+url.QueryEscape(tenant), "", 200, ""); len(got) != 1 || got["open"] != false {
		f.t.Fatalf("%s: a visitor is told %v", step, got)
	}
	for path, body := range map[string]string{
		"/portal/registration/code":        `"email":"alice@example.test"}`,
		"/portal/registration/code/verify": `"email":"alice@example.test","code":"123456"}`,
		"/portal/registration/invite":      `"invite_code":"WELCOME"}`,
		"/portal/registration":             `"email":"alice@example.test","password":"Correct-Horse-42"}`,
	} {
		f.call(http.MethodPost, path, `{"tenant":"`+tenant+`",`+body, 403, "registration_closed")
	}
}

// signUp goes from the mail to the account and returns its session.
func (f *registrationFixture) signUp(tenant, email, invite string) (token string) {
	f.t.Helper()
	who := `{"tenant":"` + tenant + `","email":"` + email + `"`
	f.call(http.MethodPost, "/portal/registration/code", who+`}`, 200, "")
	ticket, _ := f.call(http.MethodPost, "/portal/registration/code/verify", who+`,"code":"`+f.code()+`"}`, 200, "")["ticket"].(string)
	session := f.call(http.MethodPost, "/portal/registration", who+`,"ticket":"`+ticket+`","password":"Correct-Horse-42","invite_code":"`+invite+`"}`, 200, "")
	token, _ = session["access_token"].(string)
	return token
}

// as reads something with a user's session.
func (f *registrationFixture) as(token, path string, status int, code string) map[string]any {
	f.t.Helper()
	f.token = token
	defer func() { f.token = "" }()
	return f.call(http.MethodGet, path, "", status, code)
}

func TestRegistrationStaysShutUntilItCanWork(t *testing.T) {
	f := newRegistrationFixture(t)
	closed := func(step string) { t.Helper(); f.expectClosed(step, "system") }
	closed("out of the box")
	got := f.call(http.MethodPut, "/admin/settings", `{"enabled":true}`, 200, "")
	if missing, _ := json.Marshal(got["missing"]); got["open"] != false || string(missing) != `["mail","limits"]` {
		t.Fatalf("switched on with nothing set up = %v", got)
	}
	closed("switched on with nothing set up")
	got = f.call(http.MethodPut, "/admin/mail", mailForm, 200, "")
	if strings.Contains(string(mustJSON(got)), "s3cret-mail") || at(got, "mail", "configured") != true || at(got, "mail", "ready") != false {
		t.Fatalf("after saving the mail channel: %v", got["mail"])
	}
	f.fail = &mailer.SendError{Reason: mailer.ReasonAuth, Detail: "535 wrong password"}
	refused := f.call(http.MethodPost, "/admin/mail/test", `{"to":"me@relay.example"}`, 424, "mail_send_failed")
	if at(refused, "error", "details", "reason") != "auth_failed" || at(refused, "error", "details", "detail") != "535 wrong password" {
		t.Fatalf("a failed test says %v", refused)
	}
	f.fail = nil
	f.call(http.MethodPut, "/admin/settings", `{"initial_credit_usd":2}`, 200, "")
	closed("mail never tried")
	if got = f.call(http.MethodPost, "/admin/mail/test", `{"to":"me@relay.example"}`, 200, ""); got["open"] != true {
		t.Fatalf("after a mail that arrived: %v", got)
	}
	if got = f.call(http.MethodGet, "/portal/registration?tenant=system", "", 200, ""); got["open"] != true || got["initial_credit_usd"] != 2.0 {
		t.Fatalf("a visitor is told %v", got)
	}
	// Another tenant did not ask for any of it.
	f.expectClosed("another tenant", "acme")
	f.call(http.MethodPut, "/admin/settings", `{"enabled":false}`, 200, "")
	closed("switched off again")
}

// Only the link says whose account it is. The portal's plain address, where the
// users of every tenant sign in, opens none, whatever the system tenant allows.
func TestRegistrationGoesByTheLink(t *testing.T) {
	f := newRegistrationFixture(t)
	f.open()
	f.call(http.MethodPut, "/acme/mail", mailForm, 200, "")
	f.call(http.MethodPost, "/acme/mail/test", `{"to":"me@relay.example","locale":"en"}`, 200, "")
	if got := f.call(http.MethodPut, "/acme/settings", `{"enabled":true,"invite_codes":true,"initial_credit_usd":3}`, 200, ""); got["open"] != true || got["tenant_slug"] != "acme" || got["tenant_name"] != "acme" {
		t.Fatalf("acme: %v", got)
	}
	if got := f.call(http.MethodGet, "/admin", "", 200, ""); got["open"] != true || got["tenant_slug"] != "system" {
		t.Fatalf("the system tenant: %v", got)
	}
	for _, tenant := range []string{"", " ", "nobody"} {
		f.expectClosed("tenant "+tenant, tenant)
	}
	for _, want := range []struct {
		tenant, name string
		credit       float64
	}{{"system", "", 2}, {"acme", "acme", 3}} {
		if got := f.call(http.MethodGet, "/portal/registration?tenant="+want.tenant, "", 200, ""); got["open"] != true || got["tenant_name"] != want.name || got["initial_credit_usd"] != want.credit {
			t.Fatalf("a visitor with the link of %s is told %v", want.tenant, got)
		}
	}
	// The codes of one are nothing to the other.
	f.call(http.MethodPost, "/admin/invite-codes", `{"code":"ONLYSYSTEM"}`, 201, "")
	f.call(http.MethodPost, "/portal/registration/invite", `{"tenant":"system","invite_code":"ONLYSYSTEM"}`, 200, "")
	f.call(http.MethodPost, "/portal/registration/invite", `{"tenant":"acme","invite_code":"ONLYSYSTEM"}`, 400, "invite_invalid")
	f.signUp("acme", "alice@example.test", "")
	if got := f.call(http.MethodGet, "/acme/records", "", 200, ""); got["total"] != 1.0 {
		t.Fatalf("the account went elsewhere: %v", got)
	}
	if got := f.call(http.MethodGet, "/admin/records", "", 200, ""); got["total"] != 0.0 {
		t.Fatalf("the system tenant sees %v", got)
	}
}

// What the operator sets up is what the users' codes give, and a user sees it on
// a page of their own.
func TestRegistrationInvitesOfUsers(t *testing.T) {
	f := newRegistrationFixture(t)
	f.open()
	book := f.call(http.MethodGet, "/admin/invite-rules", "", 200, "")
	if templates, _ := book["templates"].([]any); len(templates) != 5 || book["selected"] != "spend_first" {
		t.Fatalf("out of the box: %v", book)
	}
	ann := f.signUp("system", "ann@example.test", "")
	me := f.as(ann, "/portal/auth/me", 200, "")
	page := f.as(ann, "/portal/invites", 200, "")
	code, _ := page["code"].(string)
	if me["invites_enabled"] != true || code == "" || page["tenant_slug"] != "system" || page["enabled"] != true || page["reward_applies"] != true || page["total"] != 0.0 {
		t.Fatalf("ann is told %v and %v", me["invites_enabled"], page)
	}

	refused := f.call(http.MethodPost, "/admin/invite-rules", `{"name":"Mine","terms":{"rules":[{"to":"inviter","when":"signup","give":"credit","give_params":{"usd":-1}}]}}`, 400, "invalid_field")
	if at(refused, "error", "details", "field") != "rules[0].give_params.usd" {
		t.Fatalf("a wrong amount = %v", refused)
	}
	book = f.call(http.MethodPost, "/admin/invite-rules", `{"name":"Mine","terms":{"rules":[{"to":"inviter","when":"signup","give":"credit","give_params":{"usd":4}},{"to":"invitee","when":"signup","give":"credit","give_params":{"usd":1}}]}}`, 201, "")
	templates, _ := book["templates"].([]any)
	id, _ := at(templates[5], "id").(string)
	f.call(http.MethodPut, "/admin/settings", `{"invite_template":"nope"}`, 404, "not_found")
	f.call(http.MethodPut, "/admin/settings", `{"invite_template":"`+id+`"}`, 200, "")
	f.call(http.MethodDelete, "/admin/invite-rules/"+id, "", 409, "invite_rules_in_use")
	f.call(http.MethodDelete, "/admin/invite-rules/nope", "", 404, "not_found")
	if book = f.call(http.MethodPut, "/admin/invite-rules/"+id, `{"name":"Ours","terms":{"rules":[]}}`, 200, ""); book["selected"] != id {
		t.Fatalf("after a change: %v", book)
	}
	f.call(http.MethodPut, "/admin/invite-rules/"+id, `{"name":"Ours","terms":{"rules":[{"to":"inviter","when":"signup","give":"credit","give_params":{"usd":4}},{"to":"invitee","when":"signup","give":"credit","give_params":{"usd":1}}]}}`, 200, "")

	offer := f.call(http.MethodPost, "/portal/registration/invite", `{"tenant":"system","invite_code":"`+code+`"}`, 200, "")
	if rules, _ := offer["rules"].([]any); offer["reward_usd"] != 1.0 || len(rules) != 1 {
		t.Fatalf("ann's friend is told %v", offer)
	}
	f.signUp("system", "bob@example.test", code)
	page = f.as(ann, "/portal/invites", 200, "")
	people, _ := page["people"].([]any)
	if at(page, "summary", "earned_usd") != 4.0 || len(people) != 1 || at(people[0], "email") != "b***@example.test" {
		t.Fatalf("ann's page after bob came: %v", page)
	}

	list := f.call(http.MethodGet, "/admin/invite-codes?kind=personal&search=ann", "", 200, "")
	items, _ := list["items"].([]any)
	if list["total"] != 1.0 || at(items[0], "owner", "username") != "ann@example.test" {
		t.Fatalf("the users' codes: %v", list)
	}
	own, _ := at(items[0], "id").(string)
	f.call(http.MethodPatch, "/admin/invite-codes/"+own, `{"max_uses":1}`, 409, "invite_personal")
	f.call(http.MethodDelete, "/admin/invite-codes/"+own, "", 409, "invite_personal")
	records := f.call(http.MethodGet, "/admin/records?search=bob", "", 200, "")
	items, _ = records["items"].([]any)
	if at(items[0], "inviter", "username") != "ann@example.test" || len(at(items[0], "rewards").([]any)) != 2 {
		t.Fatalf("the record says %v", items[0])
	}

	for _, change := range []string{`{"user_invites":false}`, `{"user_invites":true,"invite_codes":false}`, `{"invite_codes":true,"enabled":false}`} {
		f.call(http.MethodPut, "/admin/settings", change, 200, "")
		f.as(ann, "/portal/invites", 403, "invites_closed")
		if me = f.as(ann, "/portal/auth/me", 200, ""); me["invites_enabled"] != false {
			t.Fatalf("after %s ann is told %v", change, me["invites_enabled"])
		}
	}
	f.call(http.MethodGet, "/portal/invites", "", 401, "session_revoked")
}

func TestRegistrationFromMailToSession(t *testing.T) {
	f := newRegistrationFixture(t)
	f.open()
	created := f.call(http.MethodPost, "/admin/invite-codes", `{"code":"WELCOME","terms":{"rules":[{"to":"invitee","when":"signup","give":"credit","give_params":{"usd":5}}]},"max_uses":1,"note":"launch"}`, 201, "")
	items, _ := created["items"].([]any)
	inviteID, _ := at(items[0], "id").(string)

	const email = `"tenant":"system","email":"Alice@Example.test"`
	f.call(http.MethodPost, "/portal/registration/code", `{"tenant":"system","email":"alice"}`, 400, "email_invalid")
	sent := f.call(http.MethodPost, "/portal/registration/code", `{`+email+`,"locale":"ru"}`, 200, "")
	if sent["resend_after_seconds"] != 60.0 || sent["expires_in_seconds"] != 600.0 {
		t.Fatalf("code sent = %v", sent)
	}
	wait := f.call(http.MethodPost, "/portal/registration/code", `{`+email+`}`, 429, "email_code_wait")
	if seconds, _ := at(wait, "error", "details", "retry_after_seconds").(float64); seconds < 1 || seconds > 60 {
		t.Fatalf("a second code at once = %v", wait)
	}
	code := f.code()
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	refused := f.call(http.MethodPost, "/portal/registration/code/verify", `{`+email+`,"code":"`+wrong+`"}`, 400, "email_code_wrong")
	if at(refused, "error", "details", "remaining") != 4.0 {
		t.Fatalf("a wrong code = %v", refused)
	}
	ticket, _ := f.call(http.MethodPost, "/portal/registration/code/verify", `{`+email+`,"code":"`+code+`"}`, 200, "")["ticket"].(string)

	if got := f.call(http.MethodPost, "/portal/registration/invite", `{"tenant":"system","invite_code":" welcome "}`, 200, ""); got["reward_usd"] != 5.0 {
		t.Fatalf("the code is worth %v", got)
	}
	f.call(http.MethodPost, "/portal/registration/invite", `{"tenant":"system","invite_code":"WELCOMES"}`, 400, "invite_invalid")
	form := func(password, invite string) string {
		return `{` + email + `,"ticket":"` + ticket + `","password":"` + password + `","invite_code":"` + invite + `"}`
	}
	f.call(http.MethodPost, "/portal/registration", form("short", "WELCOME"), 400, "password_too_short")
	f.call(http.MethodPost, "/portal/registration", form("Correct-Horse-42", "NOPE"), 400, "invite_invalid")
	session := f.call(http.MethodPost, "/portal/registration", form("Correct-Horse-42", "welcome"), 200, "")
	if session["initial_credit_usd"] != 2.0 || session["reward_usd"] != 5.0 || at(session, "user", "username") == "" {
		t.Fatalf("the new account = %v", session)
	}
	token, _ := session["access_token"].(string)
	req := httptest.NewRequest(http.MethodGet, "/portal/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("the session does not work: %d %s", rec.Code, rec.Body)
	}

	overview := f.call(http.MethodGet, "/admin", "", 200, "")
	if at(overview, "stats", "total") != 1.0 || at(overview, "stats", "reward_usd") != 5.0 {
		t.Fatalf("overview = %v", overview["stats"])
	}
	records := f.call(http.MethodGet, "/admin/records?invite_code_id="+inviteID, "", 200, "")
	rows, _ := records["items"].([]any)
	if records["total"] != 1.0 || at(rows[0], "email") != "alice@example.test" || at(rows[0], "invite_code") != "WELCOME" || at(rows[0], "email_verified") != true {
		t.Fatalf("records = %v", records)
	}
	used := f.call(http.MethodGet, "/admin/invite-codes?status=used_up", "", 200, "")
	if used["total"] != 1.0 {
		t.Fatalf("a code with its one use gone = %v", used)
	}
	f.call(http.MethodPatch, "/admin/invite-codes/"+inviteID, `{"max_uses":5}`, 200, "")
	f.call(http.MethodPost, "/admin/invite-codes/batch", `{"action":"disable","ids":["`+inviteID+`"]}`, 200, "")
	f.call(http.MethodPost, "/portal/registration/invite", `{"tenant":"system","invite_code":"WELCOME"}`, 400, "invite_disabled")
	f.call(http.MethodDelete, "/admin/invite-codes/"+inviteID, "", 204, "")
	for _, method := range []string{http.MethodDelete, http.MethodPatch} {
		f.call(method, "/admin/invite-codes/"+inviteID, `{}`, 404, "not_found")
	}
}

// What the mail server said is for the operator, not for a visitor.
func TestRegistrationHidesWhyMailFailed(t *testing.T) {
	f := newRegistrationFixture(t)
	f.open()
	f.fail = &mailer.SendError{Reason: mailer.ReasonAuth, Detail: "535 account relay suspended"}
	got := f.call(http.MethodPost, "/portal/registration/code", `{"tenant":"system","email":"alice@example.test"}`, 424, "mail_send_failed")
	if strings.Contains(string(mustJSON(got)), "suspended") {
		t.Fatalf("a visitor is told %v", got)
	}
	if overview := f.call(http.MethodGet, "/admin", "", 200, ""); !strings.Contains(at(overview, "mail", "last_error").(string), "suspended") {
		t.Fatalf("the operator is told %v", overview["mail"])
	}
	// The address is not made to wait for a mail that never came.
	f.fail = nil
	f.call(http.MethodPost, "/portal/registration/code", `{"tenant":"system","email":"alice@example.test"}`, 200, "")
}

func TestRegistrationThrottlesOneClient(t *testing.T) {
	f := newRegistrationFixture(t)
	f.open()
	limit := defaultThrottlePolicies()[scopeSignup].Short.Limit
	for range limit {
		f.call(http.MethodPost, "/portal/registration/invite", `{"tenant":"system","invite_code":"GUESS-ING"}`, 400, "invite_invalid")
	}
	blocked := f.call(http.MethodPost, "/portal/registration/invite", `{"tenant":"system","invite_code":"GUESS-ING"}`, 429, "too_many_requests")
	if seconds, _ := at(blocked, "error", "details", "retry_after_seconds").(float64); seconds <= 0 {
		t.Fatalf("blocked = %v", blocked)
	}
	f.call(http.MethodPost, "/portal/registration", `{}`, 429, "too_many_requests")

	// Mails have a budget of their own, and it holds for any address.
	limit = defaultThrottlePolicies()[scopeSignupMail].Short.Limit
	for i := range limit - 1 {
		f.call(http.MethodPost, "/portal/registration/code", `{"tenant":"system","email":"user`+strings.Repeat("x", i)+`@example.test"}`, 200, "")
	}
	f.call(http.MethodPost, "/portal/registration/code", `{"tenant":"system","email":"onemore@example.test"}`, 429, "too_many_requests")
}
