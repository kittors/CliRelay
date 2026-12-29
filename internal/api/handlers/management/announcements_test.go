package management

import (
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
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// createAnnouncementsTable is the table of the announcements migration, for the
// tests on SQLite.
func createAnnouncementsTable(t *testing.T) {
	t.Helper()
	if _, err := usage.RuntimeDB().Exec(`CREATE TABLE IF NOT EXISTS announcements (
		id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, title TEXT NOT NULL DEFAULT '', body TEXT NOT NULL,
		level TEXT NOT NULL DEFAULT 'normal', audience TEXT NOT NULL,
		account_ids TEXT NOT NULL DEFAULT '[]', key_ids TEXT NOT NULL DEFAULT '[]',
		starts_at TIMESTAMP NOT NULL, ends_at TIMESTAMP, revised_at TIMESTAMP NOT NULL,
		created_by TEXT NOT NULL DEFAULT '', created_at TIMESTAMP NOT NULL,
		updated_by TEXT NOT NULL DEFAULT '', updated_at TIMESTAMP NOT NULL, version INTEGER NOT NULL DEFAULT 1)`); err != nil {
		t.Fatal(err)
	}
}

type announcementsFixture struct {
	h      *Handler
	router *gin.Engine
	alice  string
	bob    string
}

const (
	announcementsTenant = "00000000-0000-0000-0000-0000000000ef"
	announcementsOther  = "00000000-0000-0000-0000-0000000000f0"
)

// newAnnouncementsFixture is a tenant with two portal users, Alice who has a key
// and Bob who has none, a key nobody has an account for, and another tenant.
func newAnnouncementsFixture(t *testing.T) announcementsFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	setupOwnedPublicUsageDB(t)
	db := usage.RuntimeDB()
	previous := enduser.Default()
	enduser.SetDefault(enduser.NewService(db))
	t.Cleanup(func() { enduser.SetDefault(previous) })
	for _, id := range []string{announcementsTenant, announcementsOther} {
		if _, err := db.Exec(`INSERT INTO tenants (id, status, type) VALUES (?, 'active', 'standard')`, id); err != nil {
			t.Fatal(err)
		}
	}
	f := announcementsFixture{alice: uuid.NewString(), bob: uuid.NewString()}
	insertPortalTestSession(t, announcementsTenant, f.alice, "alice", "cpt_alice-says")
	insertPortalTestSession(t, announcementsTenant, f.bob, "bob", "cpt_bob-says")
	insertPortalTestSession(t, announcementsOther, uuid.NewString(), "carol", "cpt_carol-says")
	for _, row := range []usage.APIKeyRow{
		{ID: "k-alice", Key: "sk-alice-says", Name: "laptop", EndUserID: f.alice},
		{ID: "k-loose", Key: "sk-loose-says", Name: "script"},
		{ID: "k-off", Key: "sk-off-says", Name: "retired", Disabled: true},
	} {
		if err := usage.UpsertAPIKeyForTenant(announcementsTenant, row); err != nil {
			t.Fatal(err)
		}
	}

	f.h = &Handler{cfg: &config.Config{}, authManager: coreauth.NewManager(nil, nil, nil)}
	f.router = gin.New()
	f.router.POST("/public/announcements", f.h.PostPublicAnnouncements)
	f.router.POST("/public/service-status", f.h.PostPublicServiceStatus)
	for prefix, tenant := range map[string]string{"": announcementsTenant, "/other": announcementsOther} {
		admin := f.router.Group(prefix, func(c *gin.Context) {
			c.Set(managementPrincipalKey, identity.Principal{User: identity.User{Username: "ops"}, EffectiveTenant: identity.Tenant{ID: tenant}})
		})
		admin.GET("/announcements", f.h.GetAnnouncements)
		admin.GET("/announcements/audience", f.h.GetAnnouncementAudience)
		admin.POST("/announcements", f.h.PostAnnouncement)
		admin.PUT("/announcements/:id", f.h.PutAnnouncement)
		admin.POST("/announcements/:id/withdraw", f.h.PostAnnouncementWithdraw)
		admin.DELETE("/announcements/:id", f.h.DeleteAnnouncement)
		admin.GET("/service-status", f.h.GetServiceStatusSettings)
		admin.PUT("/service-status", f.h.PutServiceStatusSettings)
	}
	return f
}

func (f announcementsFixture) call(method, path, token, body string) (int, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// want calls and decodes the answer into out, if there is one.
func (f announcementsFixture) want(t *testing.T, status int, method, path, body string, out any) string {
	t.Helper()
	code, raw := f.call(method, path, "", body)
	if code != status {
		t.Fatalf("%s %s %s: %d %s, want %d", method, path, body, code, raw, status)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(raw), out); err != nil {
			t.Fatalf("%s %s: %v in %s", method, path, err, raw)
		}
	}
	return raw
}

// reads is what a user is told, as "body|body". A token is a portal session, and
// anything else a key.
func (f announcementsFixture) reads(t *testing.T, who string) string {
	t.Helper()
	token, body := who, `{}`
	if strings.HasPrefix(who, "sk-") {
		token, body = "", `{"api_key":"`+who+`"}`
	}
	code, raw := f.call(http.MethodPost, "/public/announcements", token, body)
	if code != http.StatusOK {
		t.Fatalf("%s reads: %d %s", who, code, raw)
	}
	var got struct {
		Items []publicAnnouncement `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil || got.Items == nil {
		t.Fatalf("%s reads %s: %v", who, raw, err)
	}
	texts := make([]string, 0, len(got.Items))
	for _, item := range got.Items {
		if item.PublishedAt.IsZero() || item.Revision.IsZero() {
			t.Fatalf("undated: %s", raw)
		}
		texts = append(texts, item.Body)
	}
	return strings.Join(texts, "|")
}

// TestAnnouncementsReachWhomTheyAreFor publishes one for each audience and opens
// every page they are read on.
func TestAnnouncementsReachWhomTheyAreFor(t *testing.T) {
	f := newAnnouncementsFixture(t)
	readers := []string{"cpt_alice-says", "cpt_bob-says", "sk-alice-says", "sk-loose-says", "cpt_carol-says"}
	for _, who := range readers {
		if got := f.reads(t, who); got != "" {
			t.Fatalf("%s reads %q before anything is published", who, got)
		}
	}

	var names struct {
		Accounts []announcementAccount `json:"accounts"`
		Keys     []announcementKey     `json:"keys"`
	}
	raw := f.want(t, http.StatusOK, http.MethodGet, "/announcements/audience", "", &names)
	if len(names.Accounts) != 2 || len(names.Keys) != 3 || strings.Contains(raw, "sk-") {
		t.Fatalf("audience: %s", raw)
	}

	var ids []string
	for _, draft := range []string{
		`{"body":"everyone","audience":"everyone"}`,
		`{"body":"users","audience":"accounts"}`,
		`{"body":"keys","audience":"keys"}`,
		`{"body":"bob","audience":"selected","account_ids":["` + f.bob + `"]}`,
		`{"body":"laptop","audience":"selected","key_ids":["k-alice","k-gone"]}`,
		`{"body":"loose","audience":"selected","key_ids":["k-loose"]}`,
		`{"title":"Tomorrow","body":"later","audience":"everyone","starts_at":"` + time.Now().Add(time.Hour).Format(time.RFC3339) + `"}`,
	} {
		var saved announcementView
		f.want(t, http.StatusCreated, http.MethodPost, "/announcements", draft, &saved)
		ids = append(ids, saved.ID)
		wantStatus := "live"
		if saved.Body == "later" {
			wantStatus = "scheduled"
		}
		if string(saved.Status) != wantStatus || saved.CreatedBy != "ops" || saved.Version != 1 {
			t.Fatalf("published %+v, want it %s", saved, wantStatus)
		}
		if saved.Body == "laptop" && len(saved.KeyIDs) != 1 {
			t.Fatalf("a key that does not exist was kept: %v", saved.KeyIDs)
		}
		// They are read in the order they were published in, not in this second's.
		if _, err := usage.RuntimeDB().Exec(`UPDATE announcements SET starts_at = ?, level = ? WHERE id = ? AND body <> 'later'`,
			time.Now().UTC().Add(time.Duration(len(ids)-20)*time.Minute), "normal", saved.ID); err != nil {
			t.Fatal(err)
		}
	}
	for who, want := range map[string]string{
		// Alice has the laptop's key, and opens the portal rather than looking it up.
		"cpt_alice-says": "laptop|users|everyone",
		"cpt_bob-says":   "bob|users|everyone",
		"sk-alice-says":  "laptop|keys|everyone",
		"sk-loose-says":  "loose|keys|everyone",
		"cpt_carol-says": "",
	} {
		if got := f.reads(t, who); got != want {
			t.Errorf("%s reads %q, want %q", who, got, want)
		}
	}
	for _, body := range []string{`{"api_key":"sk-nobody-has-this"}`, `{"api_key":"sk-off-says"}`} {
		if code, raw := f.call(http.MethodPost, "/public/announcements", "", body); code != http.StatusUnauthorized {
			t.Errorf("%s: %d %s", body, code, raw)
		}
	}
	// A user is not told who else reads it.
	if _, raw := f.call(http.MethodPost, "/public/announcements", "cpt_bob-says", `{}`); strings.Contains(raw, "audience") || strings.Contains(raw, f.bob) || strings.Contains(raw, "ops") {
		t.Errorf("bob reads %s", raw)
	}

	// Its time comes: nothing has to run for it.
	if _, err := usage.RuntimeDB().Exec(`UPDATE announcements SET starts_at = ? WHERE id = ?`, time.Now().UTC().Add(-time.Second), ids[6]); err != nil {
		t.Fatal(err)
	}
	if got := f.reads(t, "sk-loose-says"); got != "later|loose|keys|everyone" {
		t.Errorf("once it starts: %q", got)
	}
	// And goes.
	if _, err := usage.RuntimeDB().Exec(`UPDATE announcements SET ends_at = ? WHERE id = ?`, time.Now().UTC().Add(-time.Millisecond), ids[6]); err != nil {
		t.Fatal(err)
	}
	if got := f.reads(t, "sk-loose-says"); got != "loose|keys|everyone" {
		t.Errorf("once it ends: %q", got)
	}
}

// TestAnnouncementsAreChangedAndTakenDown is the operator's side of one.
func TestAnnouncementsAreChangedAndTakenDown(t *testing.T) {
	f := newAnnouncementsFixture(t)
	for body, code := range map[string]string{
		`{"body":" ","audience":"everyone"}`:                                            "announcement_empty",
		`{"body":"x","audience":"nobody"}`:                                              "announcement_audience_invalid",
		`{"body":"x","audience":"everyone","level":"loud"}`:                             "announcement_level_invalid",
		`{"body":"x","audience":"selected","account_ids":["` + uuid.NewString() + `"]}`: "announcement_nobody_selected",
		`{"body":"x","audience":"everyone","ends_at":"2020-01-01T00:00:00Z"}`:           "announcement_ends_too_early",
		`{"body":"` + strings.Repeat("字", 2001) + `","audience":"everyone"}`:            "announcement_too_long",
		`{"title":"` + strings.Repeat("题", 61) + `","body":"x","audience":"everyone"}`:  "announcement_title_too_long",
		`{"body":"x","audience":"everyone","starts_at":"tomorrow"}`:                     "",
	} {
		if raw := f.want(t, http.StatusBadRequest, http.MethodPost, "/announcements", body, nil); !strings.Contains(raw, code) {
			t.Errorf("%s: %s, want %s", body, raw, code)
		}
	}

	var first announcementView
	f.want(t, http.StatusCreated, http.MethodPost, "/announcements", `{"body":"maintenance tonite","audience":"everyone"}`, &first)
	path := "/announcements/" + first.ID
	var quiet announcementView
	f.want(t, http.StatusOK, http.MethodPut, path, `{"body":"maintenance tonight","audience":"everyone","quiet":true,"version":1}`, &quiet)
	if !quiet.RevisedAt.Equal(first.RevisedAt) || quiet.Version != 2 || f.reads(t, "cpt_bob-says") != "maintenance tonight" {
		t.Fatalf("a corrected typo: %+v", quiet)
	}
	// Somebody else, whose dialog was open since before, is told.
	if raw := f.want(t, http.StatusConflict, http.MethodPut, path, `{"body":"new model","audience":"everyone","version":1}`, nil); !strings.Contains(raw, "announcement_changed") {
		t.Fatalf("an old version: %s", raw)
	}
	// Another tenant has no announcement by that id.
	for _, call := range [][2]string{{http.MethodPut, ""}, {http.MethodPost, "/withdraw"}, {http.MethodDelete, ""}} {
		f.want(t, http.StatusNotFound, call[0], "/other"+path+call[1], `{"body":"x","audience":"everyone","version":2}`, nil)
	}
	f.want(t, http.StatusNotFound, http.MethodDelete, "/announcements/nope", "", nil)

	var down announcementView
	f.want(t, http.StatusOK, http.MethodPost, path+"/withdraw", "", &down)
	if down.Status != "over" || f.reads(t, "cpt_bob-says") != "" {
		t.Fatalf("taken down: %+v", down)
	}
	if raw := f.want(t, http.StatusConflict, http.MethodPut, path, `{"body":"x","audience":"everyone","version":3}`, nil); !strings.Contains(raw, "announcement_over") {
		t.Fatalf("one that is over: %s", raw)
	}
	var list struct {
		Items []announcementView `json:"items"`
	}
	f.want(t, http.StatusOK, http.MethodGet, "/announcements", "", &list)
	if len(list.Items) != 1 || list.Items[0].Status != "over" || list.Items[0].Body != "maintenance tonight" {
		t.Fatalf("on record: %+v", list.Items)
	}
	f.want(t, http.StatusNoContent, http.MethodDelete, path, "", nil)
	f.want(t, http.StatusOK, http.MethodGet, "/announcements", "", &list)
	if len(list.Items) != 0 {
		t.Fatalf("after deleting it: %+v", list.Items)
	}
}

// TestOlderPanelsReadAnnouncementsAsTheNotice: a panel is updated apart from the
// server, and one from before knows a single notice in the service status.
func TestOlderPanelsReadAnnouncementsAsTheNotice(t *testing.T) {
	f := newAnnouncementsFixture(t)
	type answer struct {
		Enabled  bool   `json:"enabled"`
		Notice   string `json:"notice"`
		NoticeAt string `json:"notice_at"`
	}
	reads := func(who string) answer {
		t.Helper()
		token, body := who, `{}`
		if strings.HasPrefix(who, "sk-") {
			token, body = "", `{"api_key":"`+who+`"}`
		}
		code, raw := f.call(http.MethodPost, "/public/service-status", token, body)
		var got answer
		if err := json.Unmarshal([]byte(raw), &got); err != nil || code != http.StatusOK {
			t.Fatalf("%s: %d %s %v", who, code, raw, err)
		}
		return got
	}
	if got := reads("cpt_bob-says"); got != (answer{}) {
		t.Fatalf("before anything is published: %+v", got)
	}
	f.want(t, http.StatusCreated, http.MethodPost, "/announcements", `{"title":"Tonight","body":"maintenance","audience":"everyone"}`, nil)
	f.want(t, http.StatusCreated, http.MethodPost, "/announcements", `{"body":"for bob","audience":"selected","level":"important","account_ids":["`+f.bob+`"]}`, nil)
	everyone := reads("cpt_alice-says")
	if everyone.Notice != "Tonight\nmaintenance" || everyone.NoticeAt == "" || everyone.Enabled {
		t.Fatalf("alice: %+v", everyone)
	}
	if got := reads("sk-loose-says"); got != everyone {
		t.Fatalf("by key %+v, in the portal %+v", got, everyone)
	}
	if got := reads("cpt_bob-says"); got.Notice != "for bob" {
		t.Fatalf("bob: %+v", got)
	}
	if got := reads("cpt_carol-says"); got.Notice != "" {
		t.Fatalf("another tenant reads it: %+v", got)
	}

	// Its settings page shows what everyone reads, still has the two switches, and
	// is told where notices are written now instead of losing one.
	if raw := f.want(t, http.StatusOK, http.MethodPut, "/service-status", `{"enabled":true,"show_pools":true}`, nil); !strings.Contains(raw, `"enabled":true`) ||
		!strings.Contains(raw, `"show_pools":true`) || !strings.Contains(raw, "maintenance") || strings.Contains(raw, "for bob") {
		t.Fatalf("settings: %s", raw)
	}
	if raw := f.want(t, http.StatusConflict, http.MethodPut, "/service-status", `{"notice":"x","notice_base":""}`, nil); !strings.Contains(raw, "notice_moved") {
		t.Fatalf("publishing in the old place: %s", raw)
	}
	if got := reads("cpt_alice-says"); !got.Enabled || got.Notice != everyone.Notice {
		t.Fatalf("with the service status: %+v", got)
	}

	// Figures that cannot be read do not take the notice with them.
	if _, err := usage.RuntimeDB().Exec(`ALTER TABLE usage_rollup_buckets RENAME TO usage_rollup_buckets_away`); err != nil {
		t.Fatal(err)
	}
	f.h.statusCache.forget(announcementsTenant)
	f.h.statusCache.forget(announcementsTenant + "/pools")
	if got := reads("cpt_alice-says"); got.Enabled || got.Notice != everyone.Notice {
		t.Fatalf("while the figures cannot be read: %+v", got)
	}
	if _, err := usage.RuntimeDB().Exec(`DELETE FROM announcements`); err != nil {
		t.Fatal(err)
	}
	if code, raw := f.call(http.MethodPost, "/public/service-status", "cpt_alice-says", `{}`); code != http.StatusInternalServerError {
		t.Fatalf("no figures and no notice: %d %s", code, raw)
	}
}
