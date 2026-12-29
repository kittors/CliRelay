package management

import (
	"encoding/json"
	"fmt"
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
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalaccess"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// portalPages asks for the pages a portal account and a key holder read.
type portalPages struct {
	portalProfilesFixture
	owned, loose usage.APIKeyRow
	page         func(method, path, token, body string) map[string]any
}

// newPortalPages gives Alice $10 a day, 50 requests a day and one key with 5
// requests a day of its own; a second key belongs to nobody and has $3 in all.
// Each key has made one request of $1.
func newPortalPages(t *testing.T) portalPages {
	t.Helper()
	p := portalPages{portalProfilesFixture: newPortalProfilesFixture(t)}
	if err := usage.ReplaceAllAPIKeyPermissionProfilesForTenant(p.tenant, []usage.APIKeyPermissionProfileRow{{ID: "gold", Name: "Gold", DailySpendingLimit: 10, DailyLimit: 50}}); err != nil {
		t.Fatal(err)
	}
	if err := usage.UpsertModelConfigForTenant(identity.SystemTenantID, usage.ModelConfigRow{ModelID: "dollar", Enabled: true, PricingMode: "token", InputPricePerMillion: 1, Source: "user"}); err != nil {
		t.Fatal(err)
	}
	created := time.Now().UTC().Format(time.RFC3339)
	p.owned = usage.APIKeyRow{TenantID: p.tenant, ID: uuid.NewString(), Key: "sk-alice-laptop", Name: "laptop", EndUserID: p.alice, CreatedAt: created}
	p.loose = usage.APIKeyRow{TenantID: p.tenant, ID: uuid.NewString(), Key: "sk-nobody", Name: "script", SpendingLimit: 3, CreatedAt: created}
	for _, row := range []usage.APIKeyRow{p.owned, p.loose} {
		if err := usage.UpsertAPIKeyForTenant(p.tenant, row); err != nil {
			t.Fatal(err)
		}
		usage.InsertRequestLog(usage.RequestLogEntry{APIKey: row.Key, Model: "dollar", Source: "codex", Timestamp: time.Now().UTC(),
			Tokens: usage.TokenStats{InputTokens: 1_000_000, TotalTokens: 1_000_000}})
	}

	limits := &quota.MatrixPatch{}
	limits.Set(quota.MetricRequests, quota.PeriodDay, 5)
	if err := enduser.Default().UpdateKeyWithPatch(t.Context(), p.tenant, p.alice, p.owned.ID, enduser.KeyPatch{QuotaLimits: limits}); err != nil {
		t.Fatal(err)
	}

	h := &Handler{cfg: &config.Config{}}
	router := gin.New()
	router.GET("/portal/me", h.GetPortalMe)
	router.GET("/portal/keys", h.GetPortalAPIKeys)
	router.POST("/public/summary", h.GetPublicUsageSummary)
	router.POST("/public/logs", h.UsageLogs().GetPublicUsageLogs)
	router.POST("/public/chart", h.UsageLogs().GetPublicUsageChartData)
	p.page = func(method, path, token, body string) map[string]any {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		out := map[string]any{}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
		return out
	}
	return p
}

const alicePortal = "cpt_alice-profiles"

func (p portalPages) summary(token, key string) map[string]any {
	return p.page(http.MethodPost, "/public/summary", token, `{"api_key":"`+key+`"}`)
}

// at walks a decoded answer: at(body, "limits", "daily-limit").
func at(value any, path ...string) any {
	for _, step := range path {
		object, _ := value.(map[string]any)
		value = object[step]
	}
	return value
}

func leftOf(body map[string]any) string {
	var out []string
	items, _ := body["quota-left"].([]any)
	for _, item := range items {
		line := fmt.Sprintf("%v/%v=%v", at(item, "metric"), at(item, "window"), at(item, "left"))
		if at(item, "shared") == true {
			line += " shared"
		}
		out = append(out, line)
	}
	return strings.Join(out, ", ")
}

// A key without a limit of its own still runs out with its account, so its
// holder is told the smaller remainder of the two; the account's own figures stay
// with the account.
func TestSummarySaysWhatIsLeft(t *testing.T) {
	p := newPortalPages(t)
	for step, test := range map[string]struct {
		token, key, want string
	}{
		"account":      {token: alicePortal, want: "cost/day=9, requests/day=49"},
		"its key":      {key: p.owned.Key, want: "cost/day=9 shared, requests/day=4"},
		"a loose key":  {key: p.loose.Key, want: "cost/lifetime=2"},
		"nobody's key": {key: "sk-not-a-key"},
	} {
		body := p.summary(test.token, test.key)
		if got := leftOf(body); got != test.want {
			t.Errorf("%s: %q, want %q", step, got, test.want)
		}
	}
	body := p.summary("", p.owned.Key)
	scopes, _ := body["quota-scopes"].([]any)
	if len(scopes) != 1 || at(scopes[0], "scope") != "key" || at(body, "stats", "quota_cost") != 1.0 || at(body, "stats", "total_tokens") != 1e6 {
		t.Fatalf("a key's holder reads the key: %v", body)
	}

	// The key's own remainder counts once it is the smaller one.
	if _, err := usage.RuntimeDB().Exec(`UPDATE api_keys SET daily_spending_limit = 2 WHERE id = ?`, p.owned.ID); err != nil {
		t.Fatal(err)
	}
	if got := leftOf(p.summary("", p.owned.Key)); got != "cost/day=1, requests/day=4" {
		t.Fatalf("with a budget of its own: %q", got)
	}
}

// Every switch takes its figures out of every answer they are in, and nothing
// else.
func TestDisplaySwitchesWithholdTheFigures(t *testing.T) {
	p := newPortalPages(t)
	read := func() map[string]map[string]any {
		return map[string]map[string]any{
			"me":      p.page(http.MethodGet, "/portal/me", alicePortal, ""),
			"keys":    p.page(http.MethodGet, "/portal/keys", alicePortal, ""),
			"summary": p.summary(alicePortal, ""),
			"logs":    p.page(http.MethodPost, "/public/logs", alicePortal, `{"days":1}`),
			"chart":   p.page(http.MethodPost, "/public/chart", alicePortal, `{"days":7}`),
		}
	}
	first := func(value any) any {
		items, _ := value.([]any)
		if len(items) == 0 {
			return nil
		}
		return items[0]
	}
	// What each switch covers, by where it is read.
	figures := map[portalaccess.Feature]func(map[string]map[string]any) map[string]any{
		portalaccess.TodayUsage: func(b map[string]map[string]any) map[string]any {
			return map[string]any{"summary": at(b["summary"], "stats")}
		},
		portalaccess.RequestsLeft: func(b map[string]map[string]any) map[string]any {
			scope := first(b["summary"]["quota-scopes"])
			return map[string]any{
				"limits": at(b["summary"], "limits", "daily-limit"), "scope": at(scope, "quota-limits", "requests", "day"), "scope used": at(scope, "quota-usage", "total", "requests", "day"),
				"me": at(b["me"], "user", "quota-limits", "requests", "day"), "me old": at(b["me"], "user", "daily-limit"), "key used": at(first(b["keys"]["items"]), "quota-usage", "total", "requests", "day"),
			}
		},
		portalaccess.Balance: func(b map[string]map[string]any) map[string]any {
			scope := first(b["summary"]["quota-scopes"])
			return map[string]any{
				"limits": at(b["summary"], "limits", "daily-spending-limit"), "scope": at(scope, "quota-limits", "cost", "day"), "scope period": first(at(scope, "period-spending")),
				"me": at(b["me"], "user", "quota-limits", "cost", "day"), "me old": at(b["me"], "user", "daily-spending-limit"), "me period": first(at(b["me"], "user", "period-spending")),
				"key used": at(first(b["keys"]["items"]), "lifetime-spending-used"),
			}
		},
		portalaccess.RequestCosts: func(b map[string]map[string]any) map[string]any {
			return map[string]any{
				"row": at(first(b["logs"]["items"]), "cost"), "logs": at(b["logs"], "stats", "total_cost"), "chart": at(b["chart"], "stats", "total_cost"),
				"day": at(first(b["chart"]["heatmap_series"]), "cost"), "model": at(first(b["chart"]["model_distribution"]), "cost"), "key": at(first(b["chart"]["api_key_distribution"]), "cost"),
			}
		},
	}
	empty := func(value any) bool { return value == nil || value == 0.0 }
	for off := range figures {
		p.call(http.MethodPut, "/end-users/"+p.alice+"/portal-access", `{"features":{"`+string(off)+`":false}}`, http.StatusOK)
		bodies := read()
		for feature, list := range figures {
			for where, value := range list(bodies) {
				if withheld := feature == off; withheld != empty(value) {
					t.Errorf("with %s off, %s in %s is %v", off, feature, where, value)
				}
			}
			if shown := at(bodies["summary"], "display", string(feature)); shown != (feature != off) {
				t.Errorf("with %s off, the summary says %s is %v", off, feature, shown)
			}
		}
		if at(bodies["me"], "portal_features", string(off)) != false {
			t.Errorf("the portal is not told that %s is off", off)
		}
		// A key keeps the limits its owner sets on it.
		if at(first(bodies["keys"]["items"]), "quota-limits", "requests", "day") != 5.0 {
			t.Errorf("with %s off, the key lost its own limit: %v", off, bodies["keys"])
		}
		p.call(http.MethodPut, "/end-users/"+p.alice+"/portal-access", `{"features":{"`+string(off)+`":null}}`, http.StatusOK)
	}
	for feature, list := range figures {
		for where, value := range list(read()) {
			if empty(value) {
				t.Errorf("with everything on, %s in %s is empty", feature, where)
			}
		}
	}
}

// The closest setting decides: the key, its account, the account's profile, the
// tenant. A key's own switch is about looking the key up, not about its owner's
// portal.
func TestOneAccountAndOneKeyHaveSwitchesOfTheirOwn(t *testing.T) {
	p := newPortalPages(t)
	balance := func(token, key string) bool { return at(p.summary(token, key), "display", "balance") == true }
	expect := func(step string, account, key, loose bool) {
		t.Helper()
		if got := []bool{balance(alicePortal, ""), balance("", p.owned.Key), balance("", p.loose.Key)}; got[0] != account || got[1] != key || got[2] != loose {
			t.Fatalf("%s: account, its key, a loose key see the balance: %v, want %v %v %v", step, got, account, key, loose)
		}
	}
	accountPath, keyPath := "/end-users/"+p.alice+"/portal-access", "/api-key-entries/"+p.owned.ID+"/portal-access"
	expect("by default", true, true, true)
	p.call(http.MethodPut, "/portal-access", `{"default":{"balance":false}}`, http.StatusOK)
	expect("withheld from everyone", false, false, false)
	p.call(http.MethodPut, "/portal-access", `{"profiles":{"gold":{"balance":true}}}`, http.StatusOK)
	expect("given to gold", true, true, false)
	p.call(http.MethodPut, accountPath, `{"features":{"balance":false}}`, http.StatusOK)
	expect("withheld from alice", false, false, false)
	p.call(http.MethodPut, keyPath, `{"features":{"balance":true}}`, http.StatusOK)
	expect("given to her key", false, true, false)
	p.call(http.MethodPut, "/api-key-entries/"+p.loose.ID+"/portal-access", `{"features":{"balance":true}}`, http.StatusOK)
	expect("given to the loose key", false, true, true)

	read := func(body string) (map[portalaccess.Feature]subjectPortalFeature, subjectPortalAccess) {
		t.Helper()
		var view subjectPortalAccess
		if err := json.Unmarshal([]byte(body), &view); err != nil {
			t.Fatal(err)
		}
		out := map[portalaccess.Feature]subjectPortalFeature{}
		for _, feature := range view.Features {
			out[feature.ID] = feature
		}
		return out, view
	}
	features, view := read(p.call(http.MethodGet, accountPath, "", http.StatusOK))
	if got := features[portalaccess.Balance]; got.Allowed || got.Source != portalaccess.FromAccount || got.Own == nil || *got.Own || !got.Inherited || got.InheritedFrom != portalaccess.FromProfile {
		t.Fatalf("alice: %+v", got)
	}
	if got := features[portalaccess.TodayUsage]; got.Own != nil || !got.Inherited || got.InheritedFrom != portalaccess.FromTenant {
		t.Fatalf("a switch alice has not set: %+v", got)
	}
	features, view = read(p.call(http.MethodGet, keyPath, "", http.StatusOK))
	if got := features[portalaccess.Balance]; !got.Allowed || got.Source != portalaccess.FromKey || got.Inherited || got.InheritedFrom != portalaccess.FromAccount {
		t.Fatalf("her key: %+v", got)
	}
	if view.AccountID != p.alice || view.ProfileID != "gold" || len(view.Features) != len(portalaccess.KeyFeatures()) {
		t.Fatalf("her key belongs to alice and to gold through her: %+v", view)
	}

	// The tenant's page says how many a change there does not reach.
	var tenant portalAccessResponse
	if err := json.Unmarshal([]byte(p.call(http.MethodGet, "/portal-access", "", http.StatusOK)), &tenant); err != nil {
		t.Fatal(err)
	}
	for _, feature := range tenant.Features {
		accounts, keys := 0, 0
		if feature.ID == portalaccess.Balance {
			accounts, keys = 1, 2
		}
		if feature.Accounts != accounts || feature.Keys != keys {
			t.Fatalf("%s: %d accounts and %d keys of their own", feature.ID, feature.Accounts, feature.Keys)
		}
	}

	// null follows what is above again; a save elsewhere keeps the rest.
	p.call(http.MethodPut, accountPath, `{"features":{"balance":null}}`, http.StatusOK)
	expect("alice follows gold again", true, true, true)
	p.call(http.MethodPut, "/portal-access", `{"default":{"balance":true}}`, http.StatusOK)
	p.call(http.MethodPut, "/api-key-entries/"+p.loose.ID+"/portal-access", `{"features":{"balance":false}}`, http.StatusOK)
	expect("only the loose key without", true, true, false)

	p.call(http.MethodPut, accountPath, `{"features":{"teleport":true}}`, http.StatusBadRequest)
	// Buying a plan takes a session, so a key has no switch for it.
	p.call(http.MethodPut, keyPath, `{"features":{"billing":false}}`, http.StatusBadRequest)
	for _, id := range []string{uuid.NewString(), "nope"} {
		p.call(http.MethodGet, "/api-key-entries/"+id+"/portal-access", "", http.StatusNotFound)
		p.call(http.MethodPut, "/api-key-entries/"+id+"/portal-access", `{"features":{}}`, http.StatusNotFound)
	}
}
