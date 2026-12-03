package management

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identityfingerprint"
	managementauthfiles "github.com/router-for-me/CLIProxyAPI/v6/internal/management/authfiles"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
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

func TestRecordReauthProxyMismatchFlagsAndClearsCleanly(t *testing.T) {
	cfg := &config.Config{
		SDKConfig: config.SDKConfig{ProxyURL: "socks5://global-user:global-pass@130.12.40.222:443"},
		ProxyPool: []config.ProxyPoolEntry{
			{ID: "sg-bound", Name: "SG Bound", URL: "socks5://bound-user:bound-pass@23.177.152.227:443", Enabled: true},
		},
	}
	h := NewHandler(cfg, "", coreauth.NewManager(&memoryAuthStore{}, nil, nil))
	t.Cleanup(h.Close)

	existing := &coreauth.Auth{
		ID:       identity.SystemTenantID + "/codex-user-pro.json",
		FileName: "codex-user-pro.json",
		Provider: "codex",
		ProxyID:  "sg-bound",
	}
	plan := managementauthfiles.ReauthReplacementPlan{SameID: existing}

	// Mismatched exchange (e.g. bare /codex-auth-url fell back to global proxy).
	mismatched := &coreauth.Auth{
		ID:       existing.ID,
		FileName: existing.FileName,
		Provider: "codex",
		ProxyID:  "sg-bound",
		Metadata: map[string]any{},
	}
	h.recordReauthProxyMismatch(identity.SystemTenantID, mismatched, plan, cfg.ProxyURL)
	raw, ok := mismatched.Metadata[reauthProxyMismatchMetadataKey].(map[string]any)
	if !ok {
		t.Fatalf("expected %q metadata on cross-proxy reauth, got %#v", reauthProxyMismatchMetadataKey, mismatched.Metadata)
	}
	if strings.Contains(raw["exchange_proxy"].(string), "global-pass") || strings.Contains(raw["bound_proxy"].(string), "bound-pass") {
		t.Fatalf("proxy credentials leaked into mismatch metadata: %#v", raw)
	}

	// Subsequent same-proxy reauth must clear the stale mismatch metadata.
	h.recordReauthProxyMismatch(identity.SystemTenantID, mismatched, plan, "socks5://bound-user:bound-pass@23.177.152.227:443")
	if _, exists := mismatched.Metadata[reauthProxyMismatchMetadataKey]; exists {
		t.Fatalf("expected %q metadata to be cleared after matching proxy reauth", reauthProxyMismatchMetadataKey)
	}
}

func TestRequestCodexTokenReauthInheritsLearnedClientIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	if err := usage.InitDB(filepath.Join(t.TempDir(), "usage.db"), config.RequestLogStorageConfig{}, time.UTC); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { usage.CloseDB(); _ = os.Remove(usage.GetDBPath()) })

	cfg := &config.Config{AuthDir: t.TempDir()}
	cfg.IdentityFingerprint.Codex.Enabled = true
	manager := coreauth.NewManager(&memoryAuthStore{}, nil, nil)
	existing := &coreauth.Auth{
		ID:       identity.SystemTenantID + "/codex-desktop-pro.json",
		TenantID: identity.SystemTenantID,
		FileName: "codex-desktop-pro.json",
		Provider: "codex",
		Metadata: map[string]any{
			"type":            "codex",
			"account_id":      "acct-reauth-id-1",
			"chatgpt_user_id": "user-reauth-id-1",
			"email":           "reauth-desktop@example.com",
		},
	}
	if _, err := manager.Register(context.Background(), existing); err != nil {
		t.Fatalf("register existing: %v", err)
	}
	subj := usage.ResolveAuthSubjectIdentity(existing)
	if subj == nil || subj.ID == "" {
		t.Fatalf("ResolveAuthSubjectIdentity returned %+v", subj)
	}
	hdr := http.Header{}
	hdr.Set("User-Agent", "Codex Desktop/0.173.0-alpha.4.1 (Windows 10.0.26200; x86_64) unknown (Codex Desktop; 26.1123.101703)")
	hdr.Set("Originator", "Codex Desktop")
	if _, _, err := usage.ObserveIdentityFingerprint(identityfingerprint.LearnInput{
		Provider:      identityfingerprint.ProviderCodex,
		AccountKey:    subj.ID,
		AuthSubjectID: subj.ID,
		Headers:       hdr,
		ObservedAt:    time.Now().UTC(),
	}); err != nil {
		t.Fatalf("ObserveIdentityFingerprint: %v", err)
	}
	if _, err := usage.SaveIdentityFingerprintAccountPolicy(identityfingerprint.AccountPolicy{
		Provider:         identityfingerprint.ProviderCodex,
		AccountKey:       subj.ID,
		Strategy:         identityfingerprint.AccountStrategyActiveProfile,
		ActiveProfileKey: identityfingerprint.ProfileKeyCodexDesktop,
	}, 0); err != nil {
		t.Fatalf("SaveIdentityFingerprintAccountPolicy: %v", err)
	}

	h := NewHandler(cfg, "", manager)
	t.Cleanup(h.Close)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v0/management/codex-auth-url?is_webui=true&reauth_file=codex-desktop-pro.json", nil)
	h.RequestCodexToken(c)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	parsed, err := url.Parse(payload.URL)
	if err != nil {
		t.Fatalf("parse auth url %q: %v", payload.URL, err)
	}
	if got := parsed.Query().Get("originator"); got != "Codex Desktop" {
		t.Fatalf("authorize URL originator = %q, want Codex Desktop", got)
	}
}
