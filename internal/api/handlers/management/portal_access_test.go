package management

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/enduser"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quotareset"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// TestPortalFeaturesFollowThePermissionProfile walks the switches from the panel
// to the portal: what the tenant sets is what GET /auth/me says and what the
// routes behind a feature enforce, for a user with an exception and for one
// without.
func TestPortalFeaturesFollowThePermissionProfile(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupOwnedPublicUsageDB(t)
	db := usage.RuntimeDB()
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS quota_reset_feed (id TEXT PRIMARY KEY, payload TEXT NOT NULL, updated_at TIMESTAMP NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	previous := enduser.Default()
	enduser.SetDefault(enduser.NewService(db))
	t.Cleanup(func() { enduser.SetDefault(previous) })

	const tenant = "00000000-0000-0000-0000-0000000000cd"
	if _, err := db.Exec(`INSERT INTO tenants (id, status, type) VALUES (?, 'active', 'standard')`, tenant); err != nil {
		t.Fatal(err)
	}
	alice, bob := uuid.NewString(), uuid.NewString()
	insertPortalTestSession(t, tenant, alice, "alice", "cpt_alice-access")
	insertPortalTestSession(t, tenant, bob, "bob", "cpt_bob-access")
	if err := usage.ReplaceAllAPIKeyPermissionProfilesForTenant(tenant, []usage.APIKeyPermissionProfileRow{{ID: "gold", Name: "Gold"}, {ID: "idle", Name: "Idle"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE end_users SET permission_profile_id = 'gold' WHERE id = ?`, alice); err != nil {
		t.Fatal(err)
	}
	// Alice's key follows Alice, whatever it is bound to itself; a key without an
	// owner follows its own profile.
	for _, row := range []usage.APIKeyRow{
		{ID: "k-alice", Key: "sk-alice-access", Name: "a", EndUserID: alice},
		{ID: "k-loose", Key: "sk-loose-access", Name: "l", PermissionProfileID: "gold"},
		{ID: "k-plain", Key: "sk-plain-access", Name: "p"},
	} {
		if err := usage.UpsertAPIKeyForTenant(tenant, row); err != nil {
			t.Fatal(err)
		}
	}

	h := &Handler{cfg: &config.Config{}, authManager: coreauth.NewManager(nil, nil, nil)}
	router := gin.New()
	router.GET("/portal/auth/me", h.GetPortalMe)
	router.POST("/portal/api-keys", h.PostPortalAPIKey)
	router.GET("/portal/api-keys", h.GetPortalAPIKeys)
	router.DELETE("/portal/api-keys/:id", h.DeletePortalAPIKey)
	router.GET("/portal/privacy-masking/settings", h.GetPortalPrivacyMaskingSettings)
	router.GET("/portal/billing", h.GetPortalBillingOverview)
	router.POST("/public/quota-resets", h.PostPublicQuotaResets)
	router.POST("/public/service-status", h.PostPublicServiceStatus)
	router.POST("/public/reset-periods", h.PostPublicResetPeriods)
	admin := router.Group("", func(c *gin.Context) {
		c.Set(managementPrincipalKey, identity.Principal{EffectiveTenant: identity.Tenant{ID: tenant}})
	})
	admin.GET("/portal-access", h.GetPortalAccess)
	admin.PUT("/portal-access", h.PutPortalAccess)
	admin.GET("/quota-resets", h.GetQuotaResets)
	admin.POST("/announcements", h.PostAnnouncement)
	call := func(method, path, token, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	want := func(step string, code int, body string, wantCode int, fragments ...string) {
		t.Helper()
		if code != wantCode {
			t.Fatalf("%s: %d %s, want %d", step, code, body, wantCode)
		}
		for _, fragment := range fragments {
			if !strings.Contains(body, fragment) {
				t.Fatalf("%s: %s does not say %s", step, body, fragment)
			}
		}
	}

	// Nothing decided: a user has their own things, and nothing about the tenant's
	// accounts or from outside.
	code, body := call(http.MethodGet, "/portal/auth/me", "cpt_bob-access", "")
	want("me by default", code, body, http.StatusOK, `"manage-keys":true`, `"quota-resets":false`, `"service-status":false`, `"account-pools":false`)
	code, body = call(http.MethodPost, "/public/quota-resets", "cpt_alice-access", `{}`)
	want("resets by default", code, body, http.StatusOK, `{"enabled":false}`)
	code, body = call(http.MethodPost, "/public/quota-resets", "", `{"api_key":"sk-nobody-has-this"}`)
	want("resets for an unknown key", code, body, http.StatusUnauthorized)
	code, body = call(http.MethodPost, "/public/reset-periods", "cpt_alice-access", `{}`)
	want("periods by default", code, body, http.StatusOK, `{"enabled":false}`)
	code, body = call(http.MethodPost, "/public/reset-periods", "", `{"api_key":"sk-nobody-has-this"}`)
	want("periods for an unknown key", code, body, http.StatusUnauthorized)

	code, body = call(http.MethodPut, "/portal-access", "", `{"default":{"manage-keys":false,"privacy-masking":false,"billing":false},"profiles":{"gold":{"quota-resets":true,"reset-periods":true,"manage-keys":true},"gone":{"billing":true}}}`)
	want("save", code, body, http.StatusOK, `"requires":"account-pools"`)
	// How the pools renew gives away what is left of them, so it takes that.
	code, body = call(http.MethodPost, "/public/reset-periods", "cpt_alice-access", `{}`)
	want("periods without the pools", code, body, http.StatusOK, `{"enabled":false}`)
	code, body = call(http.MethodPut, "/portal-access", "", `{"profiles":{"gold":{"service-status":true,"account-pools":true}}}`)
	want("give gold the pools", code, body, http.StatusOK)
	var view portalAccessResponse
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Profiles) != 2 || view.Profiles[0].Accounts+view.Profiles[1].Accounts != 1 || view.UnboundAccounts != 1 {
		t.Fatalf("view = %+v, want Alice counted under gold and Bob under none", view)
	}
	for _, feature := range view.Features {
		if _, exists := feature.Exceptions["gone"]; exists {
			t.Fatalf("an exception for a profile that does not exist was kept: %+v", feature)
		}
	}
	code, body = call(http.MethodPut, "/portal-access", "", `{"default":{"teleport":true}}`)
	want("an unknown feature", code, body, http.StatusBadRequest, "unknown_portal_feature")

	// Bob follows the default: he sees his keys and changes nothing.
	code, body = call(http.MethodGet, "/portal/api-keys", "cpt_bob-access", "")
	want("bob lists keys", code, body, http.StatusOK)
	for step, request := range map[string][2]string{
		"create":  {http.MethodPost, "/portal/api-keys"},
		"delete":  {http.MethodDelete, "/portal/api-keys/k-alice"},
		"masking": {http.MethodGet, "/portal/privacy-masking/settings"},
		"billing": {http.MethodGet, "/portal/billing"},
	} {
		code, body = call(request[0], request[1], "cpt_bob-access", `{"name":"x"}`)
		want("bob: "+step, code, body, http.StatusForbidden, "portal_feature_off")
	}
	// Alice has the exception. Whoever holds a key gets what the tenant decided for
	// keys, whoever the key belongs to and whatever profile it has.
	code, body = call(http.MethodPost, "/portal/api-keys", "cpt_alice-access", `{"name":"laptop"}`)
	want("alice creates a key", code, body, http.StatusCreated)
	for _, allowed := range []string{"false", "true"} {
		if allowed == "true" {
			code, body = call(http.MethodPut, "/portal-access", "", `{"key_default":{"quota-resets":true,"reset-periods":true,"service-status":true,"account-pools":true}}`)
			want("give the keys the same", code, body, http.StatusOK, `"key_default":true`)
		}
		for _, key := range []string{"sk-alice-access", "sk-loose-access", "sk-plain-access"} {
			code, body = call(http.MethodPost, "/public/quota-resets", "", `{"api_key":"`+key+`"}`)
			want("resets for "+key, code, body, http.StatusOK, `"enabled":`+allowed)
			code, body = call(http.MethodPost, "/public/reset-periods", "", `{"api_key":"`+key+`"}`)
			want("periods for "+key, code, body, http.StatusOK, `"enabled":`+allowed)
		}
	}

	// The status is Alice's, what the tenant announces is everybody's.
	code, body = call(http.MethodPost, "/announcements", "", `{"body":"tonight 23:00","audience":"everyone"}`)
	want("announce something", code, body, http.StatusCreated)
	code, body = call(http.MethodPost, "/public/service-status", "cpt_alice-access", `{}`)
	want("alice reads the status", code, body, http.StatusOK, `"enabled":true`, "tonight 23:00")
	code, body = call(http.MethodPost, "/public/service-status", "cpt_bob-access", `{}`)
	want("bob reads the status", code, body, http.StatusOK, `"enabled":false`, "tonight 23:00")
	if strings.Contains(body, "vendors") {
		t.Fatalf("the status reached a user who may not see it: %s", body)
	}

	// null takes an exception back.
	code, body = call(http.MethodPut, "/portal-access", "", `{"profiles":{"gold":{"manage-keys":null}}}`)
	want("remove the exception", code, body, http.StatusOK)
	code, body = call(http.MethodGet, "/portal/auth/me", "cpt_alice-access", "")
	want("me after that", code, body, http.StatusOK, `"manage-keys":false`, `"quota-resets":true`)

	// What was read of the page is passed on; the operator also sees failures.
	failed := time.Now().UTC()
	if err := quotaResetStore().Save(context.Background(), quotareset.Feed{
		Page:      quotareset.Page{Events: []quotareset.Event{{ID: "e1", Kind: quotareset.KindDirect, Confirmed: quotareset.ConfirmedOfficial, Date: "2026-12-26", Title: quotareset.Text{ZH: "已重置", EN: "Reset"}}}},
		CheckedAt: time.Now().Add(-3 * time.Hour), FailedAt: &failed, Error: "the page answered 502",
	}); err != nil {
		t.Fatal(err)
	}
	h.resetCache.forget(tenant)
	code, body = call(http.MethodPost, "/public/quota-resets", "cpt_alice-access", `{}`)
	want("alice reads the news", code, body, http.StatusOK, "已重置", `"stale":true`, "codexradar.com")
	if strings.Contains(body, "502") || strings.Contains(body, `"pool"`) {
		t.Fatalf("the portal is told about read errors, or about a pool without accounts: %s", body)
	}
	code, body = call(http.MethodGet, "/quota-resets", "", "")
	want("the operator's view", code, body, http.StatusOK, `"reading":true`, "502", `"accounts":0`)
}

func TestQuotaResetsFromTheTenantsOwnAccounts(t *testing.T) {
	initAlertSourcesDB(t)
	const tenant = "tenant-resets"
	now := time.Now().UTC().Truncate(time.Second)
	due, next := now.Add(3*24*time.Hour), now.Add(7*24*time.Hour)

	manager := coreauth.NewManager(nil, nil, nil)
	register := func(auth *coreauth.Auth) string {
		t.Helper()
		auth.TenantID, auth.Status = tenant, coreauth.StatusActive
		if _, err := manager.Register(context.Background(), auth); err != nil {
			t.Fatal(err)
		}
		if identity := usage.ResolveAuthSubjectIdentity(auth); identity != nil {
			return identity.ID
		}
		return ""
	}
	record := func(subject, provider, key string, ago time.Duration, remaining float64, reset time.Time) {
		t.Helper()
		if err := usage.RecordAIAccountSubjectQuotaPoints(subject, provider, []usage.QuotaSnapshotPoint{{
			RecordedAt: now.Add(-ago), Provider: provider, QuotaKey: key, QuotaLabel: key, Percent: &remaining, ResetAt: &reset, WindowSeconds: 604800,
		}}); err != nil {
			t.Fatal(err)
		}
		checked := now.Add(-ago)
		if err := usage.UpsertAIAccountSubjectStatus(usage.AIAccountSubjectStatusRecord{
			AuthSubjectID: subject, Provider: provider, UpstreamCheckedAt: &checked,
			Quotas: []usage.QuotaWindowDTO{{QuotaKey: key, QuotaLabel: key, Percent: &remaining, ResetAt: &reset, WindowSeconds: 604800}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i, id := range []string{"a", "b", "c", "d"} {
		subject := register(&coreauth.Auth{ID: "codex-" + id, Provider: "codex", Label: id, Metadata: map[string]any{"account_id": "acct-" + id, "chatgpt_user_id": "user-" + id}})
		record(subject, "codex", "code_week", 3*time.Hour, 40, due)
		if i < 3 {
			record(subject, "codex", "code_week", time.Hour-time.Duration(i)*time.Minute, 100, next)
		}
	}
	// Neither a key nor another upstream's account is watched.
	register(&coreauth.Auth{ID: "codex-key", Provider: "codex", Attributes: map[string]string{"api_key": "sk-x"}})

	h := &Handler{authManager: manager}
	facts, err := h.computeQuotaResetFacts(context.Background(), tenant, now)
	if err != nil {
		t.Fatal(err)
	}
	if facts.Watched != 4 || len(facts.Waves) != 1 || facts.Waves[0].Accounts != 3 {
		t.Fatalf("facts = %+v, want one wave of 3 of 4 accounts", facts)
	}
	if facts.NextDueAt == nil || !facts.NextDueAt.Equal(due) || facts.LastDueAt == nil || !facts.LastDueAt.Equal(next) {
		t.Fatalf("due = %v .. %v, want %v .. %v", facts.NextDueAt, facts.LastDueAt, due, next)
	}
	payload, err := json.Marshal(facts.public(now))
	if err != nil {
		t.Fatal(err)
	}
	if text := string(payload); !strings.Contains(text, `"share":0.75`) || strings.Contains(text, "accounts") || strings.Contains(text, "news") {
		t.Fatalf("public = %s, want the share, no counts and no news nobody has read", text)
	}
}
