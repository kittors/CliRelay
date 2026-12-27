package management

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

func TestServiceStatusIsPublishedOnlyWhenTheTenantSaysSo(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupUsageSummaryTestDB(t)

	const (
		tenant = "00000000-0000-0000-0000-0000000000ab"
		key    = "sk-service-status-user"
		off    = "sk-service-status-disabled"
	)
	for _, row := range []usage.APIKeyRow{{Key: key, Name: "user"}, {Key: off, Name: "off", Disabled: true}} {
		if err := usage.UpsertAPIKeyForTenant(tenant, row); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 20 {
		usage.InsertLog(key, "user", "gpt-6.3-astra", "secret-source", "ops@example.com", "idx", i == 0, time.Now(), 100, 50,
			usage.TokenStats{InputTokens: 10, OutputTokens: 20, TotalTokens: 30}, "", "")
	}

	h := &Handler{authManager: coreauth.NewManager(nil, nil, nil)}
	router := gin.New()
	router.POST("/public/service-status", h.PostPublicServiceStatus)
	admin := router.Group("", func(c *gin.Context) {
		c.Set(managementPrincipalKey, identity.Principal{EffectiveTenant: identity.Tenant{ID: tenant}})
	})
	admin.GET("/service-status", h.GetServiceStatusSettings)
	admin.PUT("/service-status", h.PutServiceStatusSettings)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		return rec
	}
	ask := `{"api_key":"` + key + `"}`

	rec := call(http.MethodPost, "/public/service-status", ask)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"enabled":false,"pools":false}` {
		t.Fatalf("before the tenant publishes: %d %s", rec.Code, rec.Body.String())
	}
	for _, body := range []string{`{"api_key":"sk-nobody-has-this"}`, `{"api_key":"` + off + `"}`} {
		if rec = call(http.MethodPost, "/public/service-status", body); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: %d %s, want 401", body, rec.Code, rec.Body.String())
		}
	}

	if rec = call(http.MethodPut, "/service-status", `{"enabled":true,"notice":"tonight 23:00"}`); rec.Code != http.StatusOK {
		t.Fatalf("save: %d %s", rec.Code, rec.Body.String())
	}
	// The change shows at once, not after the cached answer expires.
	rec = call(http.MethodPost, "/public/service-status", ask)
	var got struct {
		Enabled bool   `json:"enabled"`
		Pools   bool   `json:"pools"`
		Notice  string `json:"notice"`
		State   string `json:"state"`
		Vendors []struct {
			ID          string   `json:"id"`
			SuccessRate *float64 `json:"success_rate"`
			Hours       []any    `json:"hours"`
		} `json:"vendors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Enabled || got.Pools || got.Notice != "tonight 23:00" || got.State != "operational" ||
		len(got.Vendors) != 1 || got.Vendors[0].ID != "openai" || got.Vendors[0].SuccessRate == nil || *got.Vendors[0].SuccessRate != 95 || len(got.Vendors[0].Hours) != 24 {
		t.Fatalf("published: %s", rec.Body.String())
	}
	for _, private := range []string{"ops@example.com", "secret-source", "astra", key, "available_percent"} {
		if strings.Contains(rec.Body.String(), private) {
			t.Fatalf("the public answer carries %q: %s", private, rec.Body.String())
		}
	}

	// A partial save keeps what it does not name.
	if rec = call(http.MethodPut, "/service-status", `{"show_pools":true}`); !strings.Contains(rec.Body.String(), `"enabled":true`) || !strings.Contains(rec.Body.String(), "tonight 23:00") {
		t.Fatalf("partial save: %s", rec.Body.String())
	}
	if rec = call(http.MethodPost, "/public/service-status", ask); !strings.Contains(rec.Body.String(), `"pools":true`) {
		t.Fatalf("with pools: %s", rec.Body.String())
	}
	if rec = call(http.MethodPut, "/service-status", `{"notice":"`+strings.Repeat("a", 501)+`"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("long notice: %d %s", rec.Code, rec.Body.String())
	}
}
