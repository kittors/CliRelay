package management

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// The two sides of one request that cost $1 and was billed at 0.6: the console
// reads $1 and the rate, everything the account's holder can open reads $0.6
// and says nothing about a rate or another price.
func TestPortalAmountsAreBilledAndNeverNameTheRate(t *testing.T) {
	f := newPortalProfilesFixture(t)
	rate := 0.6
	total := quota.Matrix{}
	total.Set(quota.MetricCost, quota.PeriodLifetime, 100)
	if err := usage.ReplaceAllAPIKeyPermissionProfilesForTenant(f.tenant, []usage.APIKeyPermissionProfileRow{{
		ID: "gold", Name: "Gold", Pricing: quota.Pricing{Rate: &rate}, AccessPolicy: quota.AccessPolicy{Limits: total},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := usage.RuntimeDB().Exec(`UPDATE end_users SET spending_limit = 25 WHERE id = ?`, f.alice); err != nil {
		t.Fatal(err)
	}
	if err := usage.UpsertModelConfigForTenant(identity.SystemTenantID, usage.ModelConfigRow{ModelID: "billed", Enabled: true, PricingMode: "token", InputPricePerMillion: 1, Source: "user"}); err != nil {
		t.Fatal(err)
	}
	key := usage.APIKeyRow{TenantID: f.tenant, ID: uuid.NewString(), Key: "sk-alice-billed", Name: "laptop", EndUserID: f.alice, CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	if err := usage.UpsertAPIKeyForTenant(f.tenant, key); err != nil {
		t.Fatal(err)
	}
	usage.InsertRequestLog(usage.RequestLogEntry{APIKey: key.Key, Model: "billed", Source: "codex", Timestamp: time.Now().UTC(),
		Tokens: usage.TokenStats{InputTokens: 1_000_000, TotalTokens: 1_000_000}})

	h := &Handler{cfg: &config.Config{}}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(managementPrincipalKey, identity.Principal{EffectiveTenant: identity.Tenant{ID: f.tenant}, Permissions: map[string]bool{"end_users.read": true}})
	})
	router.GET("/end-users", h.GetEndUsers)
	router.GET("/portal/me", h.GetPortalMe)
	router.GET("/portal/keys", h.GetPortalAPIKeys)
	router.PATCH("/portal/keys/:id", h.PatchPortalAPIKey)
	router.POST("/public/summary", h.GetPublicUsageSummary)
	router.POST("/public/logs", h.UsageLogs().GetPublicUsageLogs)
	router.POST("/public/chart", h.UsageLogs().GetPublicUsageChartData)
	call := func(method, path, token, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	near := func(what string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 1e-9 {
			t.Fatalf("%s = %v, want %v", what, got, want)
		}
	}

	var console struct {
		Items []struct {
			ID             string              `json:"id"`
			Own            float64             `json:"spending-limit"`
			FromProfile    float64             `json:"profile-spending-limit"`
			Used           float64             `json:"lifetime-spending-used"`
			Real           *quota.RealSpending `json:"real-spending"`
			ProfilePricing quota.Pricing       `json:"profile-pricing"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(call(http.MethodGet, "/end-users", "", "", http.StatusOK)), &console); err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, item := range console.Items {
		if item.ID != f.alice {
			continue
		}
		seen = true
		if item.Real == nil || item.Real.Lifetime != 1 || item.ProfilePricing.RateAt(quota.BilledModel{Name: "billed"}, time.Time{}) != 0.6 || item.Own != 25 || item.FromProfile != 100 {
			t.Fatalf("console account = %+v", item)
		}
		near("console budget progress", item.Used, 0.6)
	}
	if !seen {
		t.Fatal("alice is missing from the console list")
	}

	const token = "cpt_alice-profiles"
	pages := map[string]string{
		"me":            call(http.MethodGet, "/portal/me", token, "", http.StatusOK),
		"keys":          call(http.MethodGet, "/portal/keys", token, "", http.StatusOK),
		"summary":       call(http.MethodPost, "/public/summary", token, "{}", http.StatusOK),
		"logs":          call(http.MethodPost, "/public/logs", token, `{"days":1}`, http.StatusOK),
		"chart":         call(http.MethodPost, "/public/chart", token, `{"days":7}`, http.StatusOK),
		"summary (key)": call(http.MethodPost, "/public/summary", "", `{"api_key":"`+key.Key+`"}`, http.StatusOK),
		"logs (key)":    call(http.MethodPost, "/public/logs", "", `{"api_key":"`+key.Key+`","days":1}`, http.StatusOK),
	}
	for name, page := range pages {
		for _, secret := range []string{`pricing"`, `billing_rate`, `real-spending`, `profile-spending-limit`} {
			if strings.Contains(page, secret) {
				t.Fatalf("%s gives away %s: %s", name, secret, page)
			}
		}
		if !strings.Contains(page, "0.6") && name != "me" {
			t.Fatalf("%s does not carry the billed amount: %s", name, page)
		}
	}
	for _, name := range []string{"summary", "summary (key)"} {
		var body usageSummaryResponse
		if err := json.Unmarshal([]byte(pages[name]), &body); err != nil {
			t.Fatal(err)
		}
		near(name+" today", body.Stats.QuotaCost, 0.6)
		if name != "summary" {
			continue
		}
		// The two parts of the total are one number to the holder.
		if body.Limits == nil || body.Limits.SpendingLimit == nil || *body.Limits.SpendingLimit != 125 || body.Limits.SpendingUsed == nil {
			t.Fatalf("limits = %+v", body.Limits)
		}
		near("used of the total", *body.Limits.SpendingUsed, 0.6)
	}

	// The account's rate is the operator's to set: what a portal user sets is another
	// one, for the key alone (TestPortalUserBillsAKeyAtARateOfTheirOwn).
	call(http.MethodPatch, "/portal/keys/"+key.ID, token, `{"pricing":{"rate":0}}`, http.StatusOK)
	if rate := usage.BillingPricingForKeyOwner(key.Key).RateAt(quota.BilledModel{Name: "billed"}, time.Time{}); rate != 0.6 {
		t.Fatalf("the account is billed at %v after its user set a rate for a key", rate)
	}
}
