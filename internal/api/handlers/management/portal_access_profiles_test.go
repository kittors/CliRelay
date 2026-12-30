package management

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/enduser"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalaccess"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/servicestatus"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

type portalProfilesFixture struct {
	tenant, alice, bob string
	call               func(method, path, body string, wantCode int) string
}

// newPortalProfilesFixture has Alice bound to the profile gold and Bob to none.
func newPortalProfilesFixture(t *testing.T) portalProfilesFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	setupOwnedPublicUsageDB(t)
	db := usage.RuntimeDB()
	previous := enduser.Default()
	enduser.SetDefault(enduser.NewService(db))
	t.Cleanup(func() { enduser.SetDefault(previous) })
	f := portalProfilesFixture{tenant: "00000000-0000-0000-0000-0000000000ce", alice: uuid.NewString(), bob: uuid.NewString()}
	if _, err := db.Exec(`INSERT INTO tenants (id, status, type) VALUES (?, 'active', 'standard')`, f.tenant); err != nil {
		t.Fatal(err)
	}
	insertPortalTestSession(t, f.tenant, f.alice, "alice", "cpt_alice-profiles")
	insertPortalTestSession(t, f.tenant, f.bob, "bob", "cpt_bob-profiles")
	if err := usage.ReplaceAllAPIKeyPermissionProfilesForTenant(f.tenant, []usage.APIKeyPermissionProfileRow{{ID: "gold", Name: "Gold"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE end_users SET permission_profile_id = 'gold' WHERE id = ?`, f.alice); err != nil {
		t.Fatal(err)
	}

	h := &Handler{cfg: &config.Config{}}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(managementPrincipalKey, identity.Principal{EffectiveTenant: identity.Tenant{ID: f.tenant}})
	})
	router.GET("/portal-access", h.GetPortalAccess)
	router.PUT("/portal-access", h.PutPortalAccess)
	router.GET("/portal-appearance", h.GetPortalAppearance)
	router.PUT("/portal-appearance", h.PutPortalAppearance)
	router.GET("/profiles", h.GetAPIKeyPermissionProfiles)
	router.PUT("/profiles", h.PutAPIKeyPermissionProfiles)
	router.GET("/end-users/:id/portal-access", h.GetEndUserPortalAccess)
	router.PUT("/end-users/:id/portal-access", h.PutEndUserPortalAccess)
	router.GET("/api-key-entries/:id/portal-access", h.GetAPIKeyPortalAccess)
	router.PUT("/api-key-entries/:id/portal-access", h.PutAPIKeyPortalAccess)
	router.PUT("/sensitive-words/portal", h.PutWordPortal)
	router.PUT("/sensitive-words/portal/users/:id", h.PutWordPortalUser)
	f.call = func(method, path, body string, wantCode int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != wantCode {
			t.Fatalf("%s %s: %d %s, want %d", method, path, rec.Code, rec.Body, wantCode)
		}
		return rec.Body.String()
	}
	return f
}

// The exceptions belong to the profile: they are read and saved with it, go with
// it, and a panel that does not know them does not lose them.
func TestProfilesCarryTheirPortalFeatures(t *testing.T) {
	f := newPortalProfilesFixture(t)
	exceptions := func() map[string]map[string]bool {
		t.Helper()
		var body struct {
			Items []struct {
				ID       string          `json:"id"`
				Features map[string]bool `json:"portal-features"`
			} `json:"items"`
			Switches     []portalFeatureSwitch `json:"portal-features"`
			Capabilities map[string]any        `json:"capabilities"`
		}
		if err := json.Unmarshal([]byte(f.call(http.MethodGet, "/profiles", "", http.StatusOK)), &body); err != nil {
			t.Fatal(err)
		}
		if body.Capabilities["portal-features"] != true || len(body.Switches) != len(portalaccess.Features()) {
			t.Fatalf("the profile editor cannot say what the default is: %+v", body)
		}
		out := map[string]map[string]bool{}
		for _, item := range body.Items {
			out[item.ID] = item.Features
		}
		return out
	}

	f.call(http.MethodPut, "/profiles", `[{"id":"gold","name":"Gold","portal-features":{"quota-resets":true,"manage-keys":false}},{"id":"copy","name":"Copy","portal-features":{"quota-resets":true}}]`, http.StatusOK)
	if got := exceptions(); len(got["gold"]) != 2 || !got["gold"]["quota-resets"] || got["gold"]["manage-keys"] || len(got["copy"]) != 1 {
		t.Fatalf("after the save: %+v", got)
	}
	// The list replaces what the profile had; an older panel sends none at all.
	f.call(http.MethodPut, "/profiles", `[{"id":"gold","name":"Gold","portal-features":{"billing":false}},{"id":"copy","name":"Copy"}]`, http.StatusOK)
	if got := exceptions(); len(got["gold"]) != 1 || got["gold"]["billing"] || len(got["copy"]) != 1 {
		t.Fatalf("after the second save: %+v", got)
	}
	f.call(http.MethodPut, "/profiles", `[{"id":"gold","name":"Gold","portal-features":{"teleport":true}}]`, http.StatusBadRequest)
	if got := exceptions(); len(got) != 2 {
		t.Fatalf("a refused save changed the profiles: %+v", got)
	}

	// The next profile under a deleted one's id starts without its exceptions.
	f.call(http.MethodPut, "/profiles", `[{"id":"gold","name":"Gold"}]`, http.StatusOK)
	f.call(http.MethodPut, "/profiles", `[{"id":"gold","name":"Gold"},{"id":"copy","name":"New"}]`, http.StatusOK)
	if got := exceptions(); len(got["copy"]) != 0 || len(got["gold"]) != 1 {
		t.Fatalf("after deleting and adding: %+v", got)
	}
}

func TestEndUserPortalAccessSaysWhatDecides(t *testing.T) {
	f := newPortalProfilesFixture(t)
	read := func(userID string) (map[portalaccess.Feature]subjectPortalFeature, subjectPortalAccess) {
		t.Helper()
		var body subjectPortalAccess
		if err := json.Unmarshal([]byte(f.call(http.MethodGet, "/end-users/"+userID+"/portal-access", "", http.StatusOK)), &body); err != nil {
			t.Fatal(err)
		}
		out := map[portalaccess.Feature]subjectPortalFeature{}
		for _, feature := range body.Features {
			out[feature.ID] = feature
		}
		return out, body
	}
	expect := func(step string, got, want subjectPortalFeature) {
		t.Helper()
		if got.ID != want.ID || got.Allowed != want.Allowed || got.Source != want.Source || got.BlockedBy != want.BlockedBy {
			t.Fatalf("%s: %+v, want %+v", step, got, want)
		}
	}

	f.call(http.MethodPut, "/portal-access", `{"default":{"service-status":true,"account-pools":true,"reset-periods":true},"profiles":{"gold":{"account-pools":false,"quota-resets":true}}}`, http.StatusOK)
	f.call(http.MethodPut, "/sensitive-words/portal/users/"+f.alice, `{"allowed":false}`, http.StatusOK)

	alice, body := read(f.alice)
	if body.ProfileID != "gold" || body.ProfileName != "Gold" {
		t.Fatalf("alice's profile: %+v", body)
	}
	expect("status", alice[portalaccess.ServiceStatus], subjectPortalFeature{ID: portalaccess.ServiceStatus, Allowed: true, Source: portalaccess.FromTenant})
	expect("news", alice[portalaccess.QuotaResets], subjectPortalFeature{ID: portalaccess.QuotaResets, Allowed: true, Source: portalaccess.FromProfile})
	expect("pools", alice[portalaccess.AccountPools], subjectPortalFeature{ID: portalaccess.AccountPools, Source: portalaccess.FromProfile})
	// Its own switch is on; the profile took away what it is a part of.
	expect("periods", alice[portalaccess.ResetPeriods], subjectPortalFeature{ID: portalaccess.ResetPeriods, Source: portalaccess.FromProfile, BlockedBy: portalaccess.AccountPools})
	expect("words", alice[sensitiveWordsFeature], subjectPortalFeature{ID: sensitiveWordsFeature, Source: portalaccess.FromAccount})

	bob, body := read(f.bob)
	if body.ProfileID != "" || body.ProfileName != "" {
		t.Fatalf("bob has no profile: %+v", body)
	}
	expect("bob's periods", bob[portalaccess.ResetPeriods], subjectPortalFeature{ID: portalaccess.ResetPeriods, Allowed: true, Source: portalaccess.FromTenant})
	expect("bob's words", bob[sensitiveWordsFeature], subjectPortalFeature{ID: sensitiveWordsFeature, Allowed: true, Source: portalaccess.FromTenant})

	f.call(http.MethodGet, "/end-users/"+uuid.NewString()+"/portal-access", "", http.StatusNotFound)
}

// A tenant that published its status before the switches were one keeps
// publishing it, and keeps it after the first save here.
func TestPortalAccessTakesOverThePublishedStatus(t *testing.T) {
	f := newPortalProfilesFixture(t)
	if _, err := usage.CompareAndSwapRuntimeSetting(t.Context(), f.tenant, servicestatus.SettingKey, map[string]any{"enabled": true, "show_pools": true, "notice": "tonight"}, 0); err != nil {
		t.Fatal(err)
	}
	shown := func() map[portalaccess.Feature]bool {
		t.Helper()
		var body portalAccessResponse
		if err := json.Unmarshal([]byte(f.call(http.MethodGet, "/portal-access", "", http.StatusOK)), &body); err != nil {
			t.Fatal(err)
		}
		out := map[portalaccess.Feature]bool{}
		for _, feature := range body.Features {
			out[feature.ID] = feature.Default
		}
		return out
	}
	if got := shown(); !got[portalaccess.ServiceStatus] || !got[portalaccess.AccountPools] || got[portalaccess.ResetPeriods] {
		t.Fatalf("before any save: %+v", got)
	}
	f.call(http.MethodPut, "/portal-access", `{"default":{"account-pools":false}}`, http.StatusOK)
	if got := shown(); !got[portalaccess.ServiceStatus] || got[portalaccess.AccountPools] {
		t.Fatalf("after turning the pools off: %+v", got)
	}
}
