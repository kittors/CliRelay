package management

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
)

func TestPostProxyPoolCheckBlocksPrivateTestURLAndTenantLoopbackProxy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := NewHandler(&config.Config{}, "", nil)
	defer h.Close()

	// 1. Private/metadata test_url must be blocked for everyone.
	{
		payload := []byte(`{"url":"http://8.8.8.8:8080","test_url":"http://169.254.169.254/latest/meta-data/"}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v0/management/proxy-pool/check", bytes.NewReader(payload))
		c.Request.Header.Set("Content-Type", "application/json")
		h.PostProxyPoolCheck(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("private test_url status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
		}
	}

	// 2. Non-system tenant probing a loopback proxy URL directly must be blocked.
	{
		payload := []byte(`{"url":"http://127.0.0.1:25432","test_url":"https://www.gstatic.com/generate_204"}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v0/management/proxy-pool/check", bytes.NewReader(payload))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set(managementPrincipalKey, identity.Principal{
			EffectiveTenant: identity.Tenant{ID: "tenant-biz"},
		})
		h.PostProxyPoolCheck(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("tenant loopback proxy status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
		}
	}

	// 3. Malformed forwarded host/proto falls back safely.
	{
		req := httptest.NewRequest(http.MethodPost, "/v0/management/proxy-pool/check", nil)
		req.Host = "127.0.0.1:8080"
		req.Header.Set("X-Forwarded-Host", "evil.example/path@attacker")
		req.Header.Set("X-Forwarded-Proto", "javascript")
		if got := defaultProxyCheckURL(req); got != defaultProxyCheckFallbackURL {
			t.Fatalf("defaultProxyCheckURL(malformed) = %q, want %q", got, defaultProxyCheckFallbackURL)
		}
	}
}

func TestBillingBaseURLFromRequestIgnoresUntrustedForwardedHost(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// Direct public client spoofing X-Forwarded-Host must not hijack base URL.
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v0/management/public/billing/pay/abc/orders", nil)
		req.RemoteAddr = "198.51.100.10:54321"
		req.Host = "relay.example.com"
		req.Header.Set("X-Forwarded-Host", "evil.attacker.example")
		req.Header.Set("X-Forwarded-Proto", "https")
		c.Request = req
		if got, want := billingBaseURLFromRequest(c), "http://relay.example.com"; got != want {
			t.Fatalf("public spoofed baseURL = %q, want %q", got, want)
		}
	}

	// Local nginx reverse proxy forwarding headers is honored.
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v0/management/public/billing/pay/abc/orders", nil)
		req.RemoteAddr = "127.0.0.1:41234"
		req.Host = "127.0.0.1:8318"
		req.Header.Set("X-Forwarded-Host", "relay.example.com")
		req.Header.Set("X-Forwarded-Proto", "https")
		c.Request = req
		if got, want := billingBaseURLFromRequest(c), "https://relay.example.com"; got != want {
			t.Fatalf("trusted proxy baseURL = %q, want %q", got, want)
		}
	}
}
