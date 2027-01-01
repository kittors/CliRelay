package management

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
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

// Alice's account is billed at 0.6 and she bills a key of hers at 0.8. She is told
// both figures of that key, whoever holds it only their own, and the console sees
// which rate is whose.
func TestPortalUserBillsAKeyAtARateOfTheirOwn(t *testing.T) {
	f := newPortalProfilesFixture(t)
	if _, err := usage.RuntimeDB().Exec(`UPDATE end_users SET pricing = '{"rate":0.6}', spending_limit = 12.6 WHERE id = ?`, f.alice); err != nil {
		t.Fatal(err)
	}
	if err := usage.UpsertModelConfigForTenant(identity.SystemTenantID, usage.ModelConfigRow{ModelID: "sold", Enabled: true, PricingMode: "token", InputPricePerMillion: 1, Source: "user"}); err != nil {
		t.Fatal(err)
	}
	key := usage.APIKeyRow{TenantID: f.tenant, ID: uuid.NewString(), Key: "sk-alice-sold", Name: "sold", EndUserID: f.alice, CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	if err := usage.UpsertAPIKeyForTenant(f.tenant, key); err != nil {
		t.Fatal(err)
	}

	h := &Handler{cfg: &config.Config{}}
	router := gin.New()
	admin := router.Group("", func(c *gin.Context) {
		c.Set(managementPrincipalKey, identity.Principal{EffectiveTenant: identity.Tenant{ID: f.tenant}, Permissions: map[string]bool{"end_users.read": true, "end_users.write": true, "api_keys.read": true}})
	})
	admin.GET("/end-users/:id/api-keys", h.GetEndUserAPIKeys)
	admin.PUT("/end-users/:id/portal-access", h.PutEndUserPortalAccess)
	router.GET("/portal/me", h.GetPortalMe)
	router.GET("/portal/keys", h.GetPortalAPIKeys)
	router.POST("/portal/keys", h.PostPortalAPIKey)
	router.PATCH("/portal/keys/:id", h.PatchPortalAPIKey)
	router.POST("/public/summary", h.GetPublicUsageSummary)
	router.POST("/public/logs", h.UsageLogs().GetPublicUsageLogs)
	router.POST("/public/chart", h.UsageLogs().GetPublicUsageChartData)
	call := func(method, path, token, body string, want int, says ...string) string {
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
		for _, fragment := range says {
			if !strings.Contains(rec.Body.String(), fragment) {
				t.Fatalf("%s %s: %s does not say %s", method, path, rec.Body, fragment)
			}
		}
		return rec.Body.String()
	}
	silent := func(page string, secrets ...string) {
		t.Helper()
		for _, secret := range secrets {
			if strings.Contains(page, secret) {
				t.Fatalf("%s gives away %s", page, secret)
			}
		}
	}
	// Amounts are compared with the numbers of a page, not looked for in its text:
	// "0.6" is also in a time like 11:11:50.607Z.
	carries := func(page string, amount float64) bool {
		t.Helper()
		for decoder := json.NewDecoder(strings.NewReader(page)); ; {
			token, err := decoder.Token()
			if errors.Is(err, io.EOF) {
				return false
			}
			if err != nil {
				t.Fatalf("%s: %v", page, err)
			}
			if number, ok := token.(float64); ok && math.Abs(number-amount) < 1e-9 {
				return true
			}
		}
	}

	const token = "cpt_alice-profiles"
	call(http.MethodGet, "/portal/me", token, "", http.StatusOK, `"owned-key-rates":true`)
	call(http.MethodPatch, "/portal/keys/"+key.ID, token, `{"pricing":{"rate":-1}}`, http.StatusBadRequest)
	call(http.MethodPatch, "/portal/keys/"+key.ID, token, `{"pricing":{"rate":0.8}}`, http.StatusOK, `"pricing":{"rate":0.8}`)
	silent(call(http.MethodPost, "/portal/keys", token, `{"name":"another","pricing":{"rate":2}}`, http.StatusCreated, `"pricing":{"rate":2}`), "owner-pricing")
	// The last moment with "0.6" in it, hh:mm:s0.607565933: the logs show the time in full.
	const fraction = 607565933 * time.Nanosecond
	loggedAt := time.Now().UTC().Add(-fraction).Truncate(10 * time.Second).Add(fraction)
	usage.InsertRequestLog(usage.RequestLogEntry{APIKey: key.Key, Model: "sold", Source: "codex", Timestamp: loggedAt,
		Tokens: usage.TokenStats{InputTokens: 1_000_000, TotalTokens: 1_000_000}})

	mine := call(http.MethodGet, "/portal/keys", token, "", http.StatusOK, `"pricing":{"rate":0.8}`, `"lifetime-spending-used":0.8`, `"account-spending":{"day":0.6,"lifetime":0.6}`)
	silent(mine, "real-spending", "owner-pricing")
	if !carries(mine, 0.6) {
		t.Fatalf("the amount of the account is not found in %s", mine)
	}
	call(http.MethodGet, "/end-users/"+f.alice+"/api-keys", "", "", http.StatusOK, `"owner-pricing":{"rate":0.8}`, `"lifetime-spending-used":0.8`, `"real-spending":{"day":1,"lifetime":1}`)
	call(http.MethodPost, "/public/logs", token, `{"days":1}`, http.StatusOK, `"cost":0.6`)

	// $12 of the account are $16 by the prices of the key's holder.
	holder := call(http.MethodPost, "/public/summary", "", `{"api_key":"`+key.Key+`"}`, http.StatusOK, `"quota_cost":0.8`, `"window":"lifetime"`, `"shared":true`)
	left, err := strconv.ParseFloat(strings.SplitN(strings.SplitN(holder, `"left":`, 2)[1], ",", 2)[0], 64)
	if err != nil || math.Abs(left-16) > 1e-9 {
		t.Fatalf("left to the holder = %s", holder)
	}
	logs := call(http.MethodPost, "/public/logs", "", `{"api_key":"`+key.Key+`","days":1}`, http.StatusOK, `"cost":0.8`, loggedAt.Format(time.RFC3339Nano))
	chart := call(http.MethodPost, "/public/chart", "", `{"api_key":"`+key.Key+`","days":7}`, http.StatusOK, `"cost":0.8`)
	silent(holder, "pricing")
	silent(logs, "billing_rate")
	for _, page := range []string{holder, logs, chart} {
		if carries(page, 0.6) {
			t.Fatalf("%s gives away what the account pays", page)
		}
	}

	// The account's own user reads its prices with the key and says who they are.
	ctx := context.Background()
	if !h.PortalOwnsKey(ctx, token, key.Key) {
		t.Fatal("alice does not own her key")
	}
	for step, other := range map[string][2]string{
		"no session": {"", key.Key}, "a made-up one": {"cpt_nobody", key.Key}, "a key as a session": {key.Key, key.Key}, "a key nobody has": {token, "sk-nobody"},
	} {
		if h.PortalOwnsKey(ctx, other[0], other[1]) {
			t.Fatalf("%s passes for the owner", step)
		}
	}
	if owner, held := usage.BillingPricingForKeyOwner(key.Key), usage.BillingPricingForKey(key.Key); *owner.Rate != 0.6 || *held.Rate != 0.8 {
		t.Fatalf("owner %+v, holder %+v", owner, held)
	}

	// Without the right to set limits there is no setting a rate; what the account
	// may not see is not told in another figure either.
	call(http.MethodPut, "/end-users/"+f.alice+"/portal-access", "", `{"features":{"key-limits":false,"balance":false}}`, http.StatusOK)
	call(http.MethodPatch, "/portal/keys/"+key.ID, token, `{"pricing":{}}`, http.StatusForbidden, "portal_feature_off")
	silent(call(http.MethodGet, "/portal/keys", token, "", http.StatusOK), "account-spending")
	call(http.MethodPut, "/end-users/"+f.alice+"/portal-access", "", `{"features":{"key-limits":null,"balance":null}}`, http.StatusOK)
	silent(call(http.MethodPatch, "/portal/keys/"+key.ID, token, `{"pricing":{}}`, http.StatusOK), `"pricing"`)
	if quota.EncodePricing(usage.BillingPricingForKey(key.Key)) != `{"rate":0.6}` {
		t.Fatal("the key is not back to the account's rate")
	}
}
