package management

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
)

// readAs calls a GET handler as somebody holding exactly the given permissions.
func readAs(t *testing.T, handler gin.HandlerFunc, target string, permissions ...string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	held := make(map[string]bool, len(permissions))
	for _, permission := range permissions {
		held[permission] = true
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Set(managementPrincipalKey, identity.Principal{EffectiveTenant: identity.Tenant{ID: identity.SystemTenantID}, Permissions: held})
	c.Request = httptest.NewRequest(http.MethodGet, target, nil)
	handler(c)
	return rec
}

// Every credential below contains one of these, so a leak shows whatever
// field it comes through.
const (
	secretMark   = "SECRETVALUE"
	proxySecret  = "hunter2"
	providerHost = "gateway.example.com"
)

func secretConfig() *config.Config {
	key := "sk-prefix-" + secretMark + "-tail"
	headers := func() map[string]string { return map[string]string{"X-Auth": "Bearer " + secretMark} }
	proxyURL := "http://user:" + proxySecret + "@proxy.example.com:8080"
	base := "https://" + providerHost + "/v1"
	return &config.Config{
		SDKConfig:      config.SDKConfig{ProxyURL: proxyURL},
		GeminiKey:      []config.GeminiKey{{APIKey: key, BaseURL: base, ProxyURL: proxyURL, Headers: headers()}},
		ClaudeKey:      []config.ClaudeKey{{APIKey: key, BaseURL: base, ProxyURL: proxyURL, Headers: headers()}},
		CodexKey:       []config.CodexKey{{APIKey: key, BaseURL: base, ProxyURL: proxyURL, Headers: headers()}},
		BedrockKey:     []config.BedrockKey{{APIKey: key, AccessKeyID: key, SecretAccessKey: key, SessionToken: key, BaseURL: base, ProxyURL: proxyURL, Headers: headers()}},
		OpenCodeGoKey:  []config.OpenCodeGoKey{{APIKey: key, ProxyURL: proxyURL, Headers: headers()}},
		ClineKey:       []config.ClineKey{{APIKey: key, BaseURL: base, ProxyURL: proxyURL, Headers: headers(), AuthCookie: key}},
		OllamaCloudKey: []config.OllamaCloudKey{{APIKey: key, BaseURL: base, ProxyURL: proxyURL, Headers: headers(), AuthCookie: key}},
		CommandCodeKey: []config.CommandCodeKey{{APIKey: key, BaseURL: base, ProxyURL: proxyURL, Headers: headers()}},
		OpenAICompatibility: []config.OpenAICompatibility{{
			Name: "gateway", BaseURL: base, Headers: headers(),
			APIKeyEntries: []config.OpenAICompatibilityAPIKey{{APIKey: key, ProxyURL: proxyURL}},
		}},
		VertexCompatAPIKey: []config.VertexCompatKey{{APIKey: key, BaseURL: base, ProxyURL: proxyURL, Headers: headers()}},
		AmpCode:            config.AmpCode{UpstreamAPIKey: key, UpstreamAPIKeys: []config.AmpUpstreamAPIKeyEntry{{UpstreamAPIKey: key, APIKeys: []string{key}}}},
		ProxyPool:          []config.ProxyPoolEntry{{ID: "hk", Name: "HK", URL: proxyURL}},
	}
}

func TestUpstreamCredentialsNeedTheWritePermission(t *testing.T) {
	h := &Handler{cfg: secretConfig()}
	providers := h.ProviderKeys()
	cases := []struct {
		name        string
		handler     gin.HandlerFunc
		read, write string
	}{
		{"gemini", providers.GetGeminiKeys, "providers.read", "providers.write"},
		{"claude", providers.GetClaudeKeys, "providers.read", "providers.write"},
		{"codex", providers.GetCodexKeys, "providers.read", "providers.write"},
		{"bedrock", providers.GetBedrockKeys, "providers.read", "providers.write"},
		{"opencode-go", providers.GetOpenCodeGoKeys, "providers.read", "providers.write"},
		{"cline", providers.GetClineKeys, "providers.read", "providers.write"},
		{"ollama-cloud", providers.GetOllamaCloudKeys, "providers.read", "providers.write"},
		{"commandcode", providers.GetCommandCodeKeys, "providers.read", "providers.write"},
		{"openai-compatibility", providers.GetOpenAICompat, "providers.read", "providers.write"},
		{"vertex", providers.GetVertexCompatKeys, "providers.read", "providers.write"},
		{"ampcode", h.GetAmpCode, "system.config.read", "providers.write"},
		{"amp upstream key", h.GetAmpUpstreamAPIKey, "providers.read", "providers.write"},
		{"amp upstream keys", h.GetAmpUpstreamAPIKeys, "providers.read", "providers.write"},
		{"proxy pool", h.GetProxyPool, "proxies.read", "proxies.write"},
		{"global proxy", h.GetProxyURL, "tenant_settings.read", "tenant_settings.write"},
	}
	leaks := func(body string) bool {
		return strings.Contains(body, secretMark) || strings.Contains(body, proxySecret)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			masked := readAs(t, tc.handler, "/", tc.read)
			if masked.Code != http.StatusOK || leaks(masked.Body.String()) {
				t.Errorf("reader got %d %s", masked.Code, masked.Body)
			}
			// What tells one entry from another stays.
			if strings.HasPrefix(tc.name, "openai") && !strings.Contains(masked.Body.String(), providerHost) {
				t.Errorf("the reader's list lost its base url: %s", masked.Body)
			}
			full := readAs(t, tc.handler, "/", tc.read, tc.write)
			if full.Code != http.StatusOK || !leaks(full.Body.String()) {
				t.Errorf("editor got %d %s", full.Code, full.Body)
			}
		})
	}
	// Masking works on a copy.
	if h.cfg.GeminiKey[0].Headers["X-Auth"] != "Bearer "+secretMark || h.cfg.AmpCode.UpstreamAPIKeys[0].APIKeys[0] == maskedSecretMark {
		t.Error("a masked read changed the live configuration")
	}

	// GET /config is masked for everybody: the panel reads it for its settings,
	// never for a credential.
	if body := readAs(t, h.GetConfig, "/", "tenant_settings.read", "tenant_settings.write", "providers.write").Body.String(); leaks(body) {
		t.Errorf("GET /config leaks a credential: %s", body)
	}
}

func TestAuthFileSettingsLeaveTheCredentialOut(t *testing.T) {
	dir := t.TempDir()
	stored := `{
		"type":"codex","email":"a@example.com","access_token":"` + secretMark + `","refresh_token":"` + secretMark + `","id_token":"` + secretMark + `",
		"prefix":"team","proxy_id":"hk","proxy_url":"http://user:` + proxySecret + `@proxy.example.com:8080",
		"concurrency_limit":3,"service_tier":"priority","disable_cooling":true,"subscriptionStartedAt":"2026-12-01T00:00:00Z","subscription_period":"monthly",
		"some_future_secret":"` + secretMark + `"}`
	if err := os.WriteFile(filepath.Join(dir, "codex.json"), []byte(stored), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &Handler{cfg: &config.Config{AuthDir: dir}}

	rec := readAs(t, h.GetAuthFileSettings, "/?name=codex.json", "auth_files.read")
	body := rec.Body.String()
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status = %d body = %s", rec.Code, body)
	}
	for _, leaked := range []string{secretMark, proxySecret, "a@example.com", "some_future_secret"} {
		if strings.Contains(body, leaked) {
			t.Errorf("the settings contain %q: %s", leaked, body)
		}
	}
	for _, wanted := range []string{`"prefix":"team"`, `"proxy_id":"hk"`, `"concurrency_limit":3`, `"service_tier":"priority"`, `"disable_cooling":true`, `"subscriptionStartedAt":"2026-12-01T00:00:00Z"`, `"proxy_url":"http://proxy.example.com:8080"`} {
		if !strings.Contains(body, wanted) {
			t.Errorf("the settings lack %s: %s", wanted, body)
		}
	}
	// Whoever edits the proxy URL has to see it.
	if body = readAs(t, h.GetAuthFileSettings, "/?name=codex.json", "auth_files.read", "auth_files.write").Body.String(); !strings.Contains(body, proxySecret) || strings.Contains(body, secretMark) {
		t.Errorf("the editor's settings = %s", body)
	}

	for target, want := range map[string]int{"/": http.StatusBadRequest, "/?name=../codex.json": http.StatusBadRequest, "/?name=missing.json": http.StatusNotFound} {
		if rec = readAs(t, h.GetAuthFileSettings, target, "auth_files.read"); rec.Code != want {
			t.Errorf("%s = %d %s, want %d", target, rec.Code, rec.Body, want)
		}
	}
}

// A list read with masked keys must not be storable: every working key would
// be replaced by asterisks.
func TestMaskedAPIKeysAreNotStored(t *testing.T) {
	gin.SetMode(gin.TestMode)
	masked := maskKey("sk-XXXX0123456789abcdef")
	h := &Handler{cfg: &config.Config{}}
	for name, call := range map[string]struct {
		handler gin.HandlerFunc
		method  string
		body    string
	}{
		"replace keys":    {h.PutAPIKeys, http.MethodPut, `["` + masked + `"]`},
		"rename key":      {h.PatchAPIKeys, http.MethodPatch, `{"old":"sk-XXXX0123456789abcdef","new":"` + masked + `"}`},
		"replace entries": {h.PutAPIKeyEntries, http.MethodPut, `[{"id":"k1","key":"` + masked + `","name":"n"}]`},
		"patch entry":     {h.PatchAPIKeyEntry, http.MethodPatch, `{"id":"k1","value":{"key":"` + masked + `"}}`},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(call.method, "/", strings.NewReader(call.body))
			c.Request.Header.Set("Content-Type", "application/json")
			call.handler(c)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "masked_api_key") {
				t.Errorf("got %d %s, want 400 masked_api_key", rec.Code, rec.Body)
			}
		})
	}
}
