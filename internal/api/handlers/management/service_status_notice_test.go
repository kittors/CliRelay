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
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// TestTheNoticeReachesEveryUserOnce follows one notice from the panel to both
// places it is read, the portal and the lookup by key: the same words under the
// same time, so that whoever put it away in one is not shown it in the other.
func TestTheNoticeReachesEveryUserOnce(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupOwnedPublicUsageDB(t)
	db := usage.RuntimeDB()
	previous := enduser.Default()
	enduser.SetDefault(enduser.NewService(db))
	t.Cleanup(func() { enduser.SetDefault(previous) })

	const (
		tenant = "00000000-0000-0000-0000-0000000000ef"
		other  = "00000000-0000-0000-0000-0000000000f0"
	)
	for _, id := range []string{tenant, other} {
		if _, err := db.Exec(`INSERT INTO tenants (id, status, type) VALUES (?, 'active', 'standard')`, id); err != nil {
			t.Fatal(err)
		}
	}
	insertPortalTestSession(t, tenant, uuid.NewString(), "alice", "cpt_alice-notice")
	insertPortalTestSession(t, other, uuid.NewString(), "carol", "cpt_carol-notice")
	if err := usage.UpsertAPIKeyForTenant(tenant, usage.APIKeyRow{ID: "k", Key: "sk-notice", Name: "k"}); err != nil {
		t.Fatal(err)
	}

	h := &Handler{cfg: &config.Config{}, authManager: coreauth.NewManager(nil, nil, nil)}
	router := gin.New()
	router.POST("/public/service-status", h.PostPublicServiceStatus)
	admin := router.Group("", func(c *gin.Context) {
		c.Set(managementPrincipalKey, identity.Principal{EffectiveTenant: identity.Tenant{ID: tenant}})
	})
	admin.GET("/service-status", h.GetServiceStatusSettings)
	admin.PUT("/service-status", h.PutServiceStatusSettings)
	admin.PUT("/portal-access", h.PutPortalAccess)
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
	type answer struct {
		Enabled  bool   `json:"enabled"`
		Notice   string `json:"notice"`
		NoticeAt string `json:"notice_at"`
	}
	read := func(token, body string) answer {
		t.Helper()
		code, raw := call(http.MethodPost, "/public/service-status", token, body)
		var got answer
		if err := json.Unmarshal([]byte(raw), &got); err != nil || code != http.StatusOK {
			t.Fatalf("read: %d %s %v", code, raw, err)
		}
		return got
	}
	portal := func() answer { t.Helper(); return read("cpt_alice-notice", `{}`) }
	byKey := func() answer { t.Helper(); return read("", `{"api_key":"sk-notice"}`) }
	save := func(want int, body string) string {
		t.Helper()
		code, raw := call(http.MethodPut, "/service-status", "", body)
		if code != want {
			t.Fatalf("save %s: %d %s, want %d", body, code, raw, want)
		}
		return raw
	}

	if got := portal(); got != (answer{}) {
		t.Fatalf("before anything is published: %+v", got)
	}
	// The notice does not need the service status to be published.
	if raw := save(http.StatusOK, `{"notice":"maintenance tonite","notice_base":""}`); !strings.Contains(raw, `"notice_edits":true`) {
		t.Fatalf("settings: %s", raw)
	}
	first := portal()
	if first.Notice != "maintenance tonite" || first.NoticeAt == "" || first.Enabled {
		t.Fatalf("portal: %+v", first)
	}
	if got := byKey(); got != first {
		t.Fatalf("by key %+v, in the portal %+v", got, first)
	}
	if got := read("cpt_carol-notice", `{}`); got.Notice != "" {
		t.Fatalf("another tenant reads it: %+v", got)
	}

	// Somebody else, whose dialog was open since before, is told instead of
	// replacing it.
	save(http.StatusConflict, `{"notice":"new model tomorrow","notice_base":""}`)
	if got := portal(); got != first {
		t.Fatalf("after a refused save: %+v", got)
	}
	save(http.StatusOK, `{"notice":"maintenance tonight","notice_base":"maintenance tonite","notice_quiet":true}`)
	if got := portal(); got.Notice != "maintenance tonight" || got.NoticeAt != first.NoticeAt {
		t.Fatalf("after a corrected typo: %+v, want the time of %+v", got, first)
	}

	// Who may not see the service status still gets the notice.
	if got := byKey(); got.Enabled || got.Notice != "maintenance tonight" {
		t.Fatalf("without the service status: %+v", got)
	}
	// A panel from before the switches were one publishes it here. It is the same
	// switch as the portal's own.
	if raw := save(http.StatusOK, `{"enabled":true,"show_pools":true}`); !strings.Contains(raw, `"enabled":true`) || !strings.Contains(raw, `"show_pools":true`) {
		t.Fatalf("settings after publishing: %s", raw)
	}
	if got := portal(); !got.Enabled || got.NoticeAt != first.NoticeAt {
		t.Fatalf("with the service status: %+v", got)
	}
	if code, raw := call(http.MethodPut, "/portal-access", "", `{"default":{"service-status":false}}`); code != http.StatusOK {
		t.Fatalf("switch off: %d %s", code, raw)
	}
	if code, raw := call(http.MethodGet, "/service-status", "", ""); code != http.StatusOK || !strings.Contains(raw, `"enabled":false`) || !strings.Contains(raw, `"show_pools":true`) {
		t.Fatalf("settings after switching off: %d %s", code, raw)
	}
	if got := portal(); got.Enabled {
		t.Fatalf("after switching off: %+v", got)
	}
	save(http.StatusOK, `{"enabled":true}`)

	// Figures that cannot be read do not take the notice with them.
	if _, err := db.Exec(`ALTER TABLE usage_rollup_buckets RENAME TO usage_rollup_buckets_away`); err != nil {
		t.Fatal(err)
	}
	h.statusCache.forget(tenant)
	h.statusCache.forget(tenant + "/pools")
	if got := portal(); got.Enabled || got.Notice != "maintenance tonight" || got.NoticeAt != first.NoticeAt {
		t.Fatalf("while the figures cannot be read: %+v", got)
	}
	save(http.StatusOK, `{"notice":"","notice_base":"maintenance tonight"}`)
	if code, raw := call(http.MethodPost, "/public/service-status", "cpt_alice-notice", `{}`); code != http.StatusInternalServerError {
		t.Fatalf("no figures and no notice: %d %s", code, raw)
	}
	save(http.StatusOK, `{"enabled":false}`)
	if got := byKey(); got != (answer{}) {
		t.Fatalf("after it is taken down: %+v", got)
	}
}
