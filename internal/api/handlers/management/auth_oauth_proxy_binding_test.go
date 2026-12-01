package management

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// The login dialog offers an "authorization proxy" and the panel sends it as
// proxy_id, but nothing on this side used to read it: the record was written
// with an empty ProxyID, so every probe and API call for that account went out
// through the deployment host's own address. On an Antigravity account that
// showed up as a paid plan being reported back as restricted, because the tier
// lookup is answered per egress IP.
func TestOAuthSaveRecordBindsSelectedProxy(t *testing.T) {
	gin.SetMode(gin.TestMode)

	h := &Handler{cfg: &config.Config{AuthDir: t.TempDir()}}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/antigravity-auth-url?is_webui=true&proxy_id=us-residential", nil)

	_, saveRecord, _, _ := h.tenantOAuthBindings(c)

	record := &coreauth.Auth{
		Provider: "antigravity",
		FileName: "antigravity-someone@example.com.json",
		Metadata: map[string]any{"email": "someone@example.com"},
	}
	if _, err := saveRecord(context.Background(), record); err != nil {
		t.Fatalf("saveRecord() error = %v", err)
	}

	if record.ProxyID != "us-residential" {
		t.Fatalf("ProxyID = %q, want the proxy chosen in the login dialog", record.ProxyID)
	}
	// Runtime egress reads the field; a reload rebuilds it from metadata. A
	// binding that is missing from either one silently stops applying.
	if got := record.Metadata["proxy_id"]; got != "us-residential" {
		t.Fatalf("metadata proxy_id = %v, want the binding to survive a reload", got)
	}
}

func TestOAuthSaveRecordLeavesProxyUnsetWhenDialogPickedNone(t *testing.T) {
	gin.SetMode(gin.TestMode)

	h := &Handler{cfg: &config.Config{AuthDir: t.TempDir()}}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/antigravity-auth-url?is_webui=true", nil)

	_, saveRecord, _, _ := h.tenantOAuthBindings(c)

	record := &coreauth.Auth{
		Provider: "antigravity",
		FileName: "antigravity-someone@example.com.json",
		Metadata: map[string]any{"email": "someone@example.com"},
	}
	if _, err := saveRecord(context.Background(), record); err != nil {
		t.Fatalf("saveRecord() error = %v", err)
	}

	if record.ProxyID != "" {
		t.Fatalf("ProxyID = %q, want empty when the dialog left the proxy blank", record.ProxyID)
	}
	if _, exists := record.Metadata["proxy_id"]; exists {
		t.Fatal("an unset proxy must not be written to metadata")
	}
}

func TestResolveOAuthProxyStrict_ReusesBoundProxyAndFailsClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{
		AuthDir: t.TempDir(),
		SDKConfig: config.SDKConfig{
			ProxyURL: "socks5://global.example.com:443",
		},
		ProxyPool: []config.ProxyPoolEntry{
			{ID: "us-west-res", Name: "US West", URL: "http://162.141.102.60:443", Enabled: true},
			{ID: "sg-alt", Name: "SG Alt", URL: "socks5://23.177.152.227:443", Enabled: true},
			{ID: "disabled-proxy", Name: "Disabled", URL: "http://10.0.0.1:443", Enabled: false},
		},
	}
	mgr := coreauth.NewManager(nil, nil, nil)
	seed := func(fileName, proxyID, proxyURL string) {
		t.Helper()
		auth := &coreauth.Auth{
			ID:       identity.SystemTenantID + "/" + fileName,
			TenantID: identity.SystemTenantID,
			FileName: fileName,
			Provider: "codex",
			ProxyID:  proxyID,
			ProxyURL: proxyURL,
			Metadata: map[string]any{"type": "codex", "email": "u@example.com"},
		}
		if _, err := mgr.Register(context.Background(), auth); err != nil {
			t.Fatalf("Register %s: %v", fileName, err)
		}
	}
	seed("codex-bound-pro.json", "us-west-res", "")
	seed("codex-disabled-proxy-pro.json", "disabled-proxy", "")
	seed("codex-missing-proxy-pro.json", "deleted-proxy", "")
	seed("codex-direct-url-pro.json", "", "http://198.51.100.2:8080")
	seed("codex-unbound-pro.json", "", "")

	h := &Handler{cfg: cfg, authManager: mgr}

	newCtx := func(rawURL string) *gin.Context {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, rawURL, nil)
		return c
	}

	t.Run("reauth_file inherits existing account bound proxy_id", func(t *testing.T) {
		got, err := h.resolveOAuthProxyStrict(newCtx("/codex-auth-url?is_webui=true&reauth_file=codex-bound-pro.json"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "http://162.141.102.60:443" {
			t.Fatalf("proxyURL = %q, want bound account proxy", got)
		}
	})

	t.Run("explicit proxy_id overrides existing account bound proxy", func(t *testing.T) {
		got, err := h.resolveOAuthProxyStrict(newCtx("/codex-auth-url?is_webui=true&reauth_file=codex-bound-pro.json&proxy_id=sg-alt"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "socks5://23.177.152.227:443" {
			t.Fatalf("proxyURL = %q, want explicit proxy_id", got)
		}
	})

	t.Run("reauth_file with disabled bound proxy fails closed", func(t *testing.T) {
		got, err := h.resolveOAuthProxyStrict(newCtx("/codex-auth-url?is_webui=true&reauth_file=codex-disabled-proxy-pro.json"))
		if !errors.Is(err, config.ErrBoundProxyUnavailable) {
			t.Fatalf("err = %v (url=%q), want ErrBoundProxyUnavailable", err, got)
		}
	})

	t.Run("reauth_file with deleted bound proxy fails closed", func(t *testing.T) {
		got, err := h.resolveOAuthProxyStrict(newCtx("/codex-auth-url?is_webui=true&reauth_file=codex-missing-proxy-pro.json"))
		if !errors.Is(err, config.ErrBoundProxyUnavailable) {
			t.Fatalf("err = %v (url=%q), want ErrBoundProxyUnavailable", err, got)
		}
	})

	t.Run("explicit disabled proxy_id fails closed", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/codex-auth-url?is_webui=true&proxy_id=disabled-proxy", nil)
		h.RequestCodexToken(c)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("HTTP status = %d, want 400; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("reauth_file with direct proxy_url reuses it", func(t *testing.T) {
		got, err := h.resolveOAuthProxyStrict(newCtx("/codex-auth-url?is_webui=true&auth_file=codex-direct-url-pro.json"))
		if err != nil || got != "http://198.51.100.2:8080" {
			t.Fatalf("got = (%q, %v), want direct proxy url", got, err)
		}
	})

	t.Run("reauth_file without proxy binding falls back cleanly to default", func(t *testing.T) {
		got, err := h.resolveOAuthProxyStrict(newCtx("/codex-auth-url?is_webui=true&reauth_file=codex-unbound-pro.json"))
		if err != nil || got != "" {
			t.Fatalf("got = (%q, %v), want empty default", got, err)
		}
	})
}
