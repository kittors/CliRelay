package management

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// What an administrator adds is on top of what is there: of the template a user
// is bound to, of what a key and its account have, and of what is used where
// nothing limited it so far.
func TestQuotaGrants(t *testing.T) {
	p := newPortalPages(t)
	if err := usage.ReplaceAllAPIKeyPermissionProfilesForTenant(p.tenant, []usage.APIKeyPermissionProfileRow{{ID: "gold", Name: "Gold", TotalQuota: 100}}); err != nil {
		t.Fatal(err)
	}
	h := &Handler{cfg: &config.Config{}}
	permissions := []string{"end_users.write", "api_keys.write"}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		principal := identity.Principal{EffectiveTenant: identity.Tenant{ID: p.tenant}, Permissions: map[string]bool{}}
		for _, permission := range permissions {
			principal.Permissions[permission] = true
		}
		c.Set(managementPrincipalKey, principal)
	})
	router.POST("/end-users/:id/quota-grants", h.PostEndUserQuotaGrant)
	router.POST("/api-key-entries/:id/quota-grants", h.PostAPIKeyQuotaGrant)
	router.GET("/end-users/:id/quota-grants", h.GetEndUserQuotaGrant)
	router.GET("/api-key-entries/:id/quota-grants", h.GetAPIKeyQuotaGrant)
	read := func(path string) (view quotaGrantView) {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+"/quota-grants", nil))
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &view) != nil {
			t.Fatalf("read %s: %d %s", path, rec.Code, rec.Body)
		}
		return view
	}
	grant := func(path, body string, want int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path+"/quota-grants", strings.NewReader(body)))
		if rec.Code != want {
			t.Fatalf("%s %s: %d %s, want %d", path, body, rec.Code, rec.Body, want)
		}
		return rec.Body.String()
	}
	left := func(token, key string) string { return leftOf(p.summary(token, key)) }

	alice, owned, loose := "/end-users/"+p.alice, "/api-key-entries/"+p.owned.ID, "/api-key-entries/"+p.loose.ID
	grant(alice, `{"requests":50}`, http.StatusOK)
	if got := left(alicePortal, ""); got != "requests/lifetime=149" {
		t.Fatalf("50 requests on top of the template's 100: %q", got)
	}
	grant(alice, `{"cost":20}`, http.StatusOK)
	if got := left(alicePortal, ""); got != "cost/lifetime=20, requests/lifetime=149" {
		t.Fatalf("$20 after $1 without a limit: %q", got)
	}
	grant(loose, `{"cost":5,"tokens":1000000}`, http.StatusOK)
	if got := left("", p.loose.Key); got != "cost/lifetime=7, tokens/lifetime=1e+06" {
		t.Fatalf("$5 on top of $3 and a million tokens after one: %q", got)
	}
	if view := read(owned); view.Limits.Cost.Lifetime != 0 || view.Used.Cost.Lifetime != 1 || view.Limits.Requests.Day != 5 ||
		view.Account == nil || view.Account.ID != p.alice || view.Account.Name != "alice" || view.Account.Limits.Cost.Lifetime != 21 || view.Account.Used.Cost.Lifetime != 1 {
		t.Fatalf("her key and its account: %+v %+v", view, view.Account)
	}
	// Her key had no money limit of its own, so it gets one, and the account more.
	// The answer says where that leaves both, for a paused key too.
	if _, err := usage.RuntimeDB().Exec(`UPDATE api_keys SET disabled = 1 WHERE id = ?`, p.owned.ID); err != nil {
		t.Fatal(err)
	}
	var after quotaGrantView
	if err := json.Unmarshal([]byte(grant(owned, `{"cost":10}`, http.StatusOK)), &after); err != nil {
		t.Fatal(err)
	}
	if after.Limits.Cost.Lifetime != 11 || after.Account == nil || after.Account.Limits.Cost.Lifetime != 31 {
		t.Fatalf("after the grant: %+v %+v", after, after.Account)
	}
	if _, err := usage.RuntimeDB().Exec(`UPDATE api_keys SET disabled = 0 WHERE id = ?`, p.owned.ID); err != nil {
		t.Fatal(err)
	}
	if view := read(alice); view.Limits.Requests.Lifetime != 150 || view.Used.Requests.Lifetime != 1 || view.Account != nil {
		t.Fatalf("alice: %+v", view)
	}
	if view := read(loose); view.Limits.Cost.Lifetime != 8 || view.Account != nil {
		t.Fatalf("a key without an account: %+v", view)
	}
	if got := left("", p.owned.Key); got != "cost/lifetime=10, requests/day=4, requests/lifetime=149 shared" {
		t.Fatalf("$10 for the key: %q", got)
	}
	if got := left(alicePortal, ""); got != "cost/lifetime=30, requests/lifetime=149" {
		t.Fatalf("and for the account it belongs to: %q", got)
	}

	for _, body := range []string{`{}`, `{"cost":-1}`, `{"requests":-1}`, `{"tokens":9000000000000000000}`} {
		if got := grant(alice, body, http.StatusBadRequest); !strings.Contains(got, "invalid_quota_grant") {
			t.Fatalf("%s: %s", body, got)
		}
	}
	grant("/end-users/nobody", `{"cost":1}`, http.StatusNotFound)
	grant("/api-key-entries/nothing", `{"cost":1}`, http.StatusNotFound)

	// Adding to an owned key adds to its account as well.
	permissions = []string{"api_keys.write"}
	grant(owned, `{"cost":10}`, http.StatusForbidden)
	grant(loose, `{"cost":1}`, http.StatusOK)
}
