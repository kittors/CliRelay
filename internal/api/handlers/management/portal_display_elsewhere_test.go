package management

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/billing"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/poolperiods"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

func postPortalPage(t *testing.T, router *gin.Engine, path, token, body string, into any) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), into) != nil {
		t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

// What the caller spent of the pools is their own amount like any other: billed
// at their rate, and gone with the costs of their requests.
func TestResetPeriodsShowTheBilledAmountUnlessWithheld(t *testing.T) {
	p := newPortalPages(t)
	db := usage.RuntimeDB()
	if _, err := db.Exec(`UPDATE api_keys SET pricing = '{"rate":0.6}' WHERE id = ?`, p.owned.ID); err != nil {
		t.Fatal(err)
	}
	manager := coreauth.NewManager(nil, nil, nil)
	auth := &coreauth.Auth{ID: "codex-pool", TenantID: p.tenant, Provider: "codex", Label: "pool", Status: coreauth.StatusActive,
		Metadata: map[string]any{"account_id": "acct-pool", "chatgpt_user_id": "user-pool"}}
	if _, err := manager.Register(context.Background(), auth); err != nil {
		t.Fatal(err)
	}
	subject := usage.ResolveAuthSubjectIdentity(auth).ID
	now := time.Now().UTC().Truncate(time.Second)
	reset, left := now.Add(48*time.Hour), 72.0
	if err := usage.RecordAIAccountSubjectQuotaPoints(subject, "codex", []usage.QuotaSnapshotPoint{{
		RecordedAt: now, Provider: "codex", QuotaKey: "code_week", QuotaLabel: "Weekly", Percent: &left, ResetAt: &reset, WindowSeconds: 604800,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := usage.UpsertAIAccountSubjectStatus(usage.AIAccountSubjectStatusRecord{AuthSubjectID: subject, Provider: "codex", UpstreamCheckedAt: &now,
		Quotas: []usage.QuotaWindowDTO{{QuotaKey: "code_week", QuotaLabel: "Weekly", Percent: &left, ResetAt: &reset, WindowSeconds: 604800}}}); err != nil {
		t.Fatal(err)
	}
	usage.InsertRequestLog(usage.RequestLogEntry{APIKey: p.owned.Key, AuthSubjectID: subject, Model: "dollar", Source: "codex", Timestamp: now,
		Tokens: usage.TokenStats{InputTokens: 1_000_000, TotalTokens: 1_000_000}})
	p.call(http.MethodPut, "/portal-access", `{"default":{"service-status":true,"account-pools":true,"reset-periods":true},"key_default":{"service-status":true,"account-pools":true,"reset-periods":true}}`, http.StatusOK)

	router := gin.New()
	router.POST("/periods", (&Handler{cfg: &config.Config{}, authManager: manager}).PostPublicResetPeriods)
	mine := func(token, body string) *poolperiods.Mine {
		t.Helper()
		var answer poolperiods.Answer
		text := postPortalPage(t, router, "/periods", token, body, &answer)
		if len(answer.Vendors) != 1 || answer.Vendors[0].Mine == nil {
			t.Fatalf("periods: %s", text)
		}
		return answer.Vendors[0].Mine
	}
	for who, ask := range map[string]struct{ token, body string }{"alice": {alicePortal, `{}`}, "her key": {"", `{"api_key":"` + p.owned.Key + `"}`}} {
		got := mine(ask.token, ask.body)
		if n := len(got.Cost); n == 0 || math.Abs(got.Cost[n-1]-0.6) > 1e-9 || got.Requests[n-1] != 1 {
			t.Fatalf("%s: %+v, want $0.60 for the $1 request", who, got)
		}
	}
	p.call(http.MethodPut, "/end-users/"+p.alice+"/portal-access", `{"features":{"request-costs":false}}`, http.StatusOK)
	if got := mine(alicePortal, `{}`); got.Cost == nil || len(got.Cost) != 0 || got.Requests[len(got.Requests)-1] != 1 {
		t.Fatalf("withheld: %+v, want the requests without a cost", got)
	}
}

// The recharge page names the remainder too, so it goes with the balance.
func TestRechargePagesFollowTheBalanceSwitch(t *testing.T) {
	p := newPortalPages(t)
	db, ctx := usage.RuntimeDB(), t.Context()
	if err := billing.InitSQLiteTables(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE end_users SET spending_limit = 25 WHERE id = ?`, p.alice); err != nil {
		t.Fatal(err)
	}
	svc := billing.NewService(billing.ServiceOptions{Store: billing.NewStore(db), UsageLookup: billingLifetimeUsageLookup})
	settings, _, err := svc.Store().GetSettings(ctx, p.tenant)
	if err != nil {
		t.Fatal(err)
	}
	settings.Enabled, settings.XunhuWeChatEnabled, settings.XunhuWeChatAppID, settings.XunhuWeChatSecret = true, true, "wx-app", "wx-secret"
	if _, err := svc.Store().UpsertSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	plan, err := svc.CreatePlan(ctx, p.tenant, billing.PlanInput{Name: "Monthly", Kind: billing.PlanKindSubscription, PriceCents: 3000, DurationDays: 30, QuotaAmountUSD: 5})
	if err != nil {
		t.Fatal(err)
	}
	for kind, id := range map[billing.TargetKind]string{billing.TargetKindEndUser: p.alice, billing.TargetKindAPIKey: p.loose.ID} {
		if _, err := svc.UpsertBinding(ctx, p.tenant, "", billing.BindingInput{TargetKind: kind, TargetID: id, Enabled: true, PlanIDs: []string{plan.ID}}); err != nil {
			t.Fatal(err)
		}
	}
	h := &Handler{cfg: &config.Config{}}
	h.SetBillingService(svc)
	router := gin.New()
	router.POST("/portal", h.GetPortalBillingOverview)
	router.POST("/key", h.PostPublicKeyBillingOverview)
	read := func() (account, key billing.PortalTargetView) {
		t.Helper()
		var portal billing.PortalOverview
		text := postPortalPage(t, router, "/portal", alicePortal, "", &portal)
		if len(portal.Targets) != 1 {
			t.Fatalf("alice has nothing to buy: %s", text)
		}
		var holder billing.APIKeyBillingOverview
		postPortalPage(t, router, "/key", "", `{"api_key":"`+p.loose.Key+`"}`, &holder)
		return portal.Targets[0], holder.Target
	}
	p.call(http.MethodPut, "/portal-access", `{"default":{"billing":true}}`, http.StatusOK)
	account, key := read()
	if account.LifetimeLimitUSD != 25 || account.LifetimeUsedUSD != 1 || key.LifetimeLimitUSD != 3 || key.LifetimeUsedUSD != 1 || account.BalanceHidden || key.BalanceHidden {
		t.Fatalf("by default: account %+v, key %+v", account, key)
	}
	p.call(http.MethodPut, "/portal-access", `{"default":{"billing":true,"balance":false},"key_default":{"balance":false}}`, http.StatusOK)
	for who, target := range map[string]func() billing.PortalTargetView{
		"account": func() billing.PortalTargetView { account, _ := read(); return account },
		"key":     func() billing.PortalTargetView { _, key := read(); return key },
	} {
		if got := target(); got.LifetimeLimitUSD != 0 || got.LifetimeUsedUSD != 0 || !got.BalanceHidden || len(got.Plans) != 1 {
			t.Errorf("%s with the balance withheld: %+v, want the plans alone", who, got)
		}
	}
}
