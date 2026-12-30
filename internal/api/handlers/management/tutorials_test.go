package management

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/tutorial"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// An operator writes a tutorial, chooses who gets it, and each page shows its own
// choice, unless the tenant has no tutorials for it.
func TestTutorialsReachTheirPages(t *testing.T) {
	p := newPortalPages(t)
	if _, err := usage.RuntimeDB().Exec(`
		CREATE TABLE tutorials (id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, title TEXT NOT NULL, summary TEXT NOT NULL, body TEXT NOT NULL,
		  based_on TEXT NOT NULL, created_by TEXT NOT NULL, created_at TIMESTAMP NOT NULL, updated_by TEXT NOT NULL, updated_at TIMESTAMP NOT NULL, version INTEGER NOT NULL);
		CREATE TABLE tutorial_images (id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, content_type TEXT NOT NULL, data BLOB NOT NULL, created_by TEXT NOT NULL, created_at TIMESTAMP NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	h := &Handler{cfg: &config.Config{}}
	router := gin.New()
	router.POST("/public/tutorials", h.PostPublicTutorials)
	router.GET("/public/tutorial-images/:id", h.GetPublicTutorialImage)
	admin := router.Group("", func(c *gin.Context) {
		c.Set(managementPrincipalKey, identity.Principal{User: identity.User{Username: "ops"}, EffectiveTenant: identity.Tenant{ID: p.tenant}})
	})
	admin.GET("/tutorials", h.GetTutorials)
	admin.POST("/tutorials", h.PostTutorial)
	admin.PUT("/tutorials/selection", h.PutTutorialSelection)
	admin.POST("/tutorials/images", h.PostTutorialImage)
	admin.PUT("/tutorials/:id", h.PutTutorial)
	admin.DELETE("/tutorials/:id", h.DeleteTutorial)
	call := func(method, path, token, body string, want int, out any) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s %s: %d %s, want %d", method, path, body, rec.Code, rec.Body, want)
		}
		if out != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
		return rec
	}
	reads := func(step, token, key string, want ...string) []publicTutorial {
		t.Helper()
		var page publicTutorials
		call(http.MethodPost, "/public/tutorials", token, `{"api_key":"`+key+`"}`, http.StatusOK, &page)
		var got []string
		for _, item := range page.Items {
			got = append(got, item.ID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: %v, want %v", step, got, want)
		}
		return page.Items
	}

	reads("a user, before anybody chose", alicePortal, "", "builtin:magpie", "builtin:codex")
	reads("a key", "", p.loose.Key, "builtin:magpie", "builtin:codex")
	call(http.MethodPost, "/public/tutorials", "", `{"api_key":"sk-not-a-key"}`, http.StatusUnauthorized, nil)

	var mine tutorial.Tutorial
	call(http.MethodPost, "/tutorials", "", `{"title":"Our setup","body":"# Step 1","based_on":"builtin:codex"}`, http.StatusCreated, &mine)
	if mine.CreatedBy != "ops" || mine.Version != 1 {
		t.Fatalf("%+v", mine)
	}
	call(http.MethodPost, "/tutorials", "", `{"title":"","body":"x"}`, http.StatusBadRequest, nil)
	call(http.MethodPut, "/tutorials/selection", "", `{"key":["`+mine.ID+`","builtin:magpie"]}`, http.StatusOK, nil)
	call(http.MethodPut, "/tutorials/selection", "", `{"key":["5d0b2a0e-0f43-4a4e-9a39-6d3b1f0e6c11"]}`, http.StatusBadRequest, nil)
	reads("the users keep theirs", alicePortal, "", "builtin:magpie", "builtin:codex")
	if items := reads("the keys get the new choice", "", p.owned.Key, mine.ID, "builtin:magpie"); items[0].Body != "# Step 1" || items[1].Body != "" {
		t.Fatalf("%+v", items)
	}

	call(http.MethodPut, "/tutorials/"+mine.ID, "", `{"title":"Our setup","body":"# Step one","version":1}`, http.StatusOK, nil)
	call(http.MethodPut, "/tutorials/"+mine.ID, "", `{"title":"Late","body":"x","version":1}`, http.StatusConflict, nil)
	if items := reads("an edit shows at once", "", p.loose.Key, mine.ID, "builtin:magpie"); items[0].Body != "# Step one" {
		t.Fatalf("%+v", items)
	}

	// A picture is what its bytes say it is, and is never run as a page.
	var image struct {
		ID string `json:"id"`
	}
	call(http.MethodPost, "/tutorials/images", "", "GIF89a......", http.StatusCreated, &image)
	served := call(http.MethodGet, "/public/tutorial-images/"+image.ID, "", "", http.StatusOK, nil)
	if served.Header().Get("Content-Type") != "image/gif" || served.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(served.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("headers %v", served.Header())
	}
	for _, body := range []string{`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`, "<html>", ""} {
		call(http.MethodPost, "/tutorials/images", "", body, http.StatusBadRequest, nil)
	}
	call(http.MethodPost, "/tutorials/images", "", "GIF89a"+strings.Repeat(".", tutorial.MaxImageBytes), http.StatusRequestEntityTooLarge, nil)
	call(http.MethodGet, "/public/tutorial-images/nope", "", "", http.StatusNotFound, nil)

	// Turned off for the keys, on for the users; deleted, it leaves the page.
	p.call(http.MethodPut, "/portal-access", `{"key_default":{"setup-guide":false}}`, http.StatusOK)
	reads("the keys have no tutorials", "", p.loose.Key)
	p.call(http.MethodPut, "/portal-access", `{"key_default":{"setup-guide":true}}`, http.StatusOK)
	call(http.MethodDelete, "/tutorials/"+mine.ID, "", "", http.StatusNoContent, nil)
	reads("without the deleted one", "", p.loose.Key, "builtin:magpie")
	var overview struct {
		Items     []tutorial.Tutorial `json:"items"`
		Selection tutorial.Selection  `json:"selection"`
	}
	call(http.MethodGet, "/tutorials", "", "", http.StatusOK, &overview)
	if len(overview.Items) != 0 || !slices.Equal(overview.Selection.Key, []string{"builtin:magpie"}) {
		t.Fatalf("%+v", overview)
	}
}
