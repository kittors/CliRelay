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
)

// The administrator decides per account whether a user sets limits on their own
// keys, and whether they keep templates of them.
func TestPortalKeyLimitsAndTemplatesFollowTheirSwitches(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupOwnedPublicUsageDB(t)
	db := usage.RuntimeDB()
	previous := enduser.Default()
	enduser.SetDefault(enduser.NewService(db))
	t.Cleanup(func() { enduser.SetDefault(previous) })

	const tenant = "00000000-0000-0000-0000-0000000000ce"
	if _, err := db.Exec(`INSERT INTO tenants (id, status, type) VALUES (?, 'active', 'standard')`, tenant); err != nil {
		t.Fatal(err)
	}
	alice, bob := uuid.NewString(), uuid.NewString()
	insertPortalTestSession(t, tenant, alice, "alice-tpl", "cpt_alice-templates")
	insertPortalTestSession(t, tenant, bob, "bob-tpl", "cpt_bob-templates")

	h := &Handler{cfg: &config.Config{}}
	router := gin.New()
	router.GET("/portal/auth/me", h.GetPortalMe)
	router.GET("/portal/api-keys", h.GetPortalAPIKeys)
	router.POST("/portal/api-keys", h.PostPortalAPIKey)
	router.PATCH("/portal/api-keys/:id", h.PatchPortalAPIKey)
	router.POST("/portal/api-keys/:id/period-spending/reset", h.PostPortalAPIKeyPeriodSpendingReset)
	router.GET("/portal/key-templates", h.GetPortalKeyTemplates)
	router.POST("/portal/key-templates", h.PostPortalKeyTemplate)
	router.PUT("/portal/key-templates/:id", h.PutPortalKeyTemplate)
	router.DELETE("/portal/key-templates/:id", h.DeletePortalKeyTemplate)
	admin := router.Group("", func(c *gin.Context) {
		c.Set(managementPrincipalKey, identity.Principal{EffectiveTenant: identity.Tenant{ID: tenant}, Permissions: map[string]bool{"end_users.write": true, "end_users.read": true, "api_keys.read": true}})
	})
	admin.PUT("/portal-access", h.PutPortalAccess)
	admin.PUT("/end-users/:id/portal-access", h.PutEndUserPortalAccess)
	admin.GET("/end-users/:id/api-keys", h.GetEndUserAPIKeys)
	call := func(step, method, path, token, body string, wantCode int, fragments ...string) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != wantCode {
			t.Fatalf("%s: %d %s, want %d", step, rec.Code, rec.Body.String(), wantCode)
		}
		for _, fragment := range fragments {
			if !strings.Contains(rec.Body.String(), fragment) {
				t.Fatalf("%s: %s does not say %s", step, rec.Body.String(), fragment)
			}
		}
		return rec.Body.String()
	}
	idOf := func(body string) string {
		t.Helper()
		var answer struct {
			ID     string `json:"id"`
			APIKey struct {
				ID string `json:"id"`
			} `json:"api_key"`
		}
		if err := json.Unmarshal([]byte(body), &answer); err != nil {
			t.Fatal(err)
		}
		return answer.ID + answer.APIKey.ID
	}
	const aliceToken, bobToken = "cpt_alice-templates", "cpt_bob-templates"

	// Until somebody decides, limits are the user's to set and there are no
	// templates.
	call("me by default", http.MethodGet, "/portal/auth/me", aliceToken, "", http.StatusOK, `"key-limits":true`, `"key-templates":false`)
	call("templates by default", http.MethodGet, "/portal/key-templates", aliceToken, "", http.StatusForbidden, "portal_feature_off")
	key := idOf(call("a key with a limit", http.MethodPost, "/portal/api-keys", aliceToken, `{"name":"laptop","quota-limits":{"cost":{"day":5}}}`, http.StatusCreated))

	// Alice gets templates of her own; Bob does not.
	call("give alice templates", http.MethodPut, "/end-users/"+alice+"/portal-access", "", `{"features":{"key-templates":true}}`, http.StatusOK)
	call("bob's templates", http.MethodPost, "/portal/key-templates", bobToken, `{"name":"x"}`, http.StatusForbidden, "portal_feature_off")
	template := idOf(call("create", http.MethodPost, "/portal/key-templates", aliceToken, `{"name":"Interns","quota-limits":{"cost":{"day":10}}}`, http.StatusCreated, `"version":1`))
	call("same name", http.MethodPost, "/portal/key-templates", aliceToken, `{"name":"interns"}`, http.StatusConflict, "duplicate_key_template_name")
	call("a bad limit", http.MethodPost, "/portal/key-templates", aliceToken, `{"name":"bad","quota-limits":{"cost":{"day":-1}}}`, http.StatusBadRequest, "validation_failed")
	call("follow it", http.MethodPatch, "/portal/api-keys/"+key, aliceToken, `{"template_id":"`+template+`"}`, http.StatusOK, `"template_name":"Interns"`, `"day":10`)
	call("the administrator sees it", http.MethodGet, "/end-users/"+alice+"/api-keys", "", "", http.StatusOK, `"template_name":"Interns"`)
	call("change it", http.MethodPut, "/portal/key-templates/"+template, aliceToken, `{"name":"Interns","version":1,"quota-limits":{"cost":{"day":20}}}`, http.StatusOK, `"key_ids":["`+key+`"]`, `"version":2`)
	call("an old version", http.MethodPut, "/portal/key-templates/"+template, aliceToken, `{"name":"Interns","version":1}`, http.StatusConflict, "key_template_version_conflict")
	call("the key moved with it", http.MethodGet, "/portal/api-keys", aliceToken, "", http.StatusOK, `"day":20`)

	// Without limits there are no templates either, and only what is not a limit
	// can be changed.
	call("take the limits", http.MethodPut, "/end-users/"+alice+"/portal-access", "", `{"features":{"key-limits":false}}`, http.StatusOK)
	call("me without limits", http.MethodGet, "/portal/auth/me", aliceToken, "", http.StatusOK, `"manage-keys":true`, `"key-limits":false`, `"key-templates":false`)
	for step, request := range map[string][3]string{
		"a new key with a limit": {http.MethodPost, "/portal/api-keys", `{"name":"b","quota-limits":{"cost":{"day":1}}}`},
		"the old limit field":    {http.MethodPatch, "/portal/api-keys/" + key, `{"daily-spending-limit":1}`},
		"rules":                  {http.MethodPatch, "/portal/api-keys/" + key, `{"model-rules":[]}`},
		"leaving the template":   {http.MethodPatch, "/portal/api-keys/" + key, `{"template_id":""}`},
		"starting over":          {http.MethodPost, "/portal/api-keys/" + key + "/period-spending/reset", `{"periods":["day"]}`},
		"deleting the template":  {http.MethodDelete, "/portal/key-templates/" + template, ``},
	} {
		call(step, request[0], request[1], aliceToken, request[2], http.StatusForbidden, "portal_feature_off")
	}
	call("renaming", http.MethodPatch, "/portal/api-keys/"+key, aliceToken, `{"name":"desk"}`, http.StatusOK, `"name":"desk"`, `"day":20`, `"template_name":"Interns"`)
	call("a plain new key", http.MethodPost, "/portal/api-keys", aliceToken, `{"name":"plain"}`, http.StatusCreated)

	call("give them back", http.MethodPut, "/end-users/"+alice+"/portal-access", "", `{"features":{"key-limits":null}}`, http.StatusOK)
	call("delete", http.MethodDelete, "/portal/key-templates/"+template, aliceToken, "", http.StatusNoContent)
	call("the key keeps its limit", http.MethodGet, "/portal/api-keys", aliceToken, "", http.StatusOK, `"day":20`)
}
