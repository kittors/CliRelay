package management

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"sync/atomic"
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

	// Empty or unparseable RemoteAddr must fail closed and ignore X-Forwarded-*.
	for _, remoteAddr := range []string{"", "   ", "garbage-peer"} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v0/management/public/billing/pay/abc/orders", nil)
		req.RemoteAddr = remoteAddr
		req.Host = "relay.example.com"
		req.Header.Set("X-Forwarded-Host", "evil.attacker.example")
		req.Header.Set("X-Forwarded-Proto", "https")
		c.Request = req
		if got, want := billingBaseURLFromRequest(c), "http://relay.example.com"; got != want {
			t.Fatalf("remoteAddr=%q billingBaseURLFromRequest = %q, want %q", remoteAddr, got, want)
		}
		if got, want := defaultProxyCheckURL(req), "http://relay.example.com/v0/management/public/ping"; got != want {
			t.Fatalf("remoteAddr=%q defaultProxyCheckURL = %q, want %q", remoteAddr, got, want)
		}
	}

	// Public client spoofing X-Forwarded-Host must not hijack defaultProxyCheckURL either.
	{
		req := httptest.NewRequest(http.MethodPost, "/v0/management/proxy-pool/check", nil)
		req.RemoteAddr = "198.51.100.10:54321"
		req.Host = "127.0.0.1:8318"
		req.Header.Set("X-Forwarded-Host", "evil.attacker.example")
		req.Header.Set("X-Forwarded-Proto", "https")
		if got := defaultProxyCheckURL(req); got != defaultProxyCheckFallbackURL {
			t.Fatalf("untrusted defaultProxyCheckURL = %q, want fallback %q", got, defaultProxyCheckFallbackURL)
		}
	}

	// Configured TrustedProxies (e.g. peer cluster node) and CGNAT/Tailscale peers are honored,
	// while wildcard entries like 0.0.0.0/0 are ignored.
	{
		h := NewHandler(&config.Config{
			TrustedProxies: []string{"198.51.100.20/32", "0.0.0.0/0", "*"},
		}, "", nil)
		defer h.Close()

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v0/management/billing/settings", nil)
		req.RemoteAddr = "198.51.100.20:44321"
		req.Host = "127.0.0.1:8318"
		req.Header.Set("X-Forwarded-Host", "panel.example.com")
		req.Header.Set("X-Forwarded-Proto", "https")
		c.Request = req
		if got, want := h.billingBaseURLFromRequest(c), "https://panel.example.com"; got != want {
			t.Fatalf("configured trusted proxy baseURL = %q, want %q", got, want)
		}
		if got, want := h.defaultProxyCheckURL(req), "https://panel.example.com/v0/management/public/ping"; got != want {
			t.Fatalf("configured trusted proxy defaultProxyCheckURL = %q, want %q", got, want)
		}

		// Non-matching public IP must still be rejected even with 0.0.0.0/0 in config.
		req.RemoteAddr = "198.51.100.99:44321"
		req.Host = "relay.example.com"
		if got, want := h.billingBaseURLFromRequest(c), "http://relay.example.com"; got != want {
			t.Fatalf("wildcard bypass check baseURL = %q, want %q", got, want)
		}

		// Tailscale / CGNAT peer (100.64.0.0/10) is trusted as a private reverse proxy.
		req.RemoteAddr = "100.87.233.70:44321"
		req.Host = "127.0.0.1:8318"
		if got, want := h.billingBaseURLFromRequest(c), "https://panel.example.com"; got != want {
			t.Fatalf("cgnat trusted proxy baseURL = %q, want %q", got, want)
		}
	}
}

func TestPostProxyPoolCheckBlocksObfuscatedHostsAndDialTimeLoopbackProxy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := NewHandler(&config.Config{}, "", nil)
	defer h.Close()

	blockedProxyURLs := []string{
		"http://localhost.:8080",
		"http://100.87.233.70:8318",
		"http://127.1:8080",
		"http://2130706433:8080",
		"http://0x7f000001:8080",
		"http://0177.0.0.1:8080",
		"http://0.1.2.3:8080",
		"http://metadata.google.internal:80",
	}
	for _, rawProxy := range blockedProxyURLs {
		t.Run("tenant_proxy_"+rawProxy, func(t *testing.T) {
			payload := fmt.Sprintf(`{"url":%q,"test_url":"https://www.gstatic.com/generate_204"}`, rawProxy)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v0/management/proxy-pool/check", bytes.NewBufferString(payload))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(managementPrincipalKey, identity.Principal{
				EffectiveTenant: identity.Tenant{ID: "tenant-biz"},
			})
			h.PostProxyPoolCheck(c)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("proxy %q status = %d, want 400 (body=%s)", rawProxy, rec.Code, rec.Body.String())
			}
		})
	}

	// test_url local DNS pre-resolution check blocks wildcard DNS resolving to loopback/metadata.
	t.Run("test_url_dns_resolves_private", func(t *testing.T) {
		prev := proxyCheckLookupNetIP
		proxyCheckLookupNetIP = func(_ context.Context, host string) ([]netip.Addr, error) {
			switch host {
			case "169.254.169.254.nip.io":
				return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
			case "127.0.0.1.nip.io":
				return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
			default:
				return nil, &net.DNSError{Err: "no such host", Name: host}
			}
		}
		t.Cleanup(func() { proxyCheckLookupNetIP = prev })

		for _, target := range []string{
			"http://169.254.169.254.nip.io/latest/meta-data/",
			"http://127.0.0.1.nip.io/admin",
			"http://198.18.0.1/fake-ip-literal",
		} {
			payload := fmt.Sprintf(`{"url":"http://8.8.8.8:8080","test_url":%q}`, target)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v0/management/proxy-pool/check", bytes.NewBufferString(payload))
			c.Request.Header.Set("Content-Type", "application/json")
			h.PostProxyPoolCheck(c)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("test_url %q status = %d, want 400 (body=%s)", target, rec.Code, rec.Body.String())
			}
		}
	})

	// Dial-time PublicOnlyDialControl blocks tenant proxy dialing 127.0.0.1 even if static check were bypassed.
	t.Run("dial_time_proxy_control_blocks_loopback", func(t *testing.T) {
		var hits atomic.Int32
		localProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusNoContent)
		}))
		defer localProxy.Close()

		parsedProxy, err := url.Parse(localProxy.URL)
		if err != nil {
			t.Fatalf("parse local proxy url: %v", err)
		}
		_, err = checkProxyConnectivity(context.Background(), parsedProxy.String(), "http://target.example/generate_204", nil, true)
		if err == nil {
			t.Fatal("checkProxyConnectivity(..., guardProxyDial=true) = nil, want dial-time SSRF block")
		}
		if hits.Load() != 0 {
			t.Fatalf("local proxy received %d request(s), want 0", hits.Load())
		}
	})
}
