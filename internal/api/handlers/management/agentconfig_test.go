package management

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/agentconfig"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

func decodeAgentConfigLink(t *testing.T, link string) map[string]any {
	t.Helper()
	if !strings.HasPrefix(link, agentconfig.LinkPrefix) {
		t.Fatalf("link = %q, want prefix %q", link, agentconfig.LinkPrefix)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(link, agentconfig.LinkPrefix))
	if err != nil {
		t.Fatalf("decode link: %v", err)
	}
	var envelope map[string]any
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("unmarshal bundle: %v", err)
	}
	return envelope
}

func TestGetAgentConfigLinkUsesKeyRestrictionsAndGatewayOrigin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupPermissionProfilesTestDB(t)
	const apiKey = "sk-agentconfig-test"
	if err := usage.UpsertAPIKey(usage.APIKeyRow{
		ID:            "key-agentconfig-test",
		Key:           apiKey,
		Name:          "Desk key",
		AllowedModels: []string{"gpt-5.4", "claude-*", "gpt-5.4"},
	}); err != nil {
		t.Fatalf("UpsertAPIKey: %v", err)
	}

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v0/management/agentconfig", bytes.NewReader([]byte(`{"id":"key-agentconfig-test"}`)))
	c.Request.RemoteAddr = "127.0.0.1:1234"
	c.Request.Host = "relay.example.com"
	c.Request.Header.Set("X-Forwarded-Proto", "https")
	c.Request.Header.Set("Content-Type", "application/json")

	h := NewHandler(&config.Config{}, "", nil)
	h.GetAgentConfigLink(c)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var got agentConfigResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !got.Found || !got.OK || got.Provider != "clirelay" || got.Endpoint != "https://relay.example.com/v1" {
		t.Fatalf("response = %+v", got)
	}
	if len(got.Models) != 1 || got.Models[0] != "gpt-5.4" {
		t.Fatalf("models = %#v", got.Models)
	}
	if got.APIKey == apiKey || got.APIKey == "" {
		t.Fatalf("api_key should be masked, got %q", got.APIKey)
	}
	envelope := decodeAgentConfigLink(t, got.URL)
	if envelope["trust"] != "self" || envelope["src"] != "clirelay" || envelope["label"] != "Desk key" {
		t.Fatalf("envelope = %#v", envelope)
	}
	payload, _ := envelope["payload"].(map[string]any)
	ct, _ := payload["ct"].(string)
	secretBytes, err := base64.StdEncoding.DecodeString(ct)
	if err != nil {
		t.Fatalf("decode ct: %v", err)
	}
	var secret struct {
		Secrets map[string]map[string]string `json:"secrets"`
	}
	if err := json.Unmarshal(secretBytes, &secret); err != nil {
		t.Fatalf("unmarshal secret: %v", err)
	}
	if secret.Secrets["clirelay"]["apiKey"] != apiKey {
		t.Fatalf("secrets = %#v", secret.Secrets)
	}
}

func TestPublicAgentConfigLinkFiltersRestrictedAndDisabledKeys(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupPermissionProfilesTestDB(t)
	const apiKey = "sk-agentconfig-public"
	if err := usage.UpsertAPIKey(usage.APIKeyRow{
		ID:            "key-agentconfig-public",
		Key:           apiKey,
		Name:          "Public key",
		AllowedModels: []string{"kimi-k2.6"},
	}); err != nil {
		t.Fatalf("UpsertAPIKey: %v", err)
	}

	call := func(key string) agentConfigResponse {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v0/management/public/agentconfig",
			bytes.NewReader([]byte(`{"api_key":"`+key+`","label":"Public"}`)))
		c.Request.Host = "relay.example.com"
		c.Request.Header.Set("Content-Type", "application/json")
		h := NewHandler(&config.Config{}, "", nil)
		h.GetPublicAgentConfigLink(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		var got agentConfigResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		return got
	}

	got := call(apiKey)
	if !got.Found || len(got.Models) != 1 || got.Models[0] != "kimi-k2.6" {
		t.Fatalf("response = %+v", got)
	}
	if got.APIKey == apiKey || got.APIKey == "" {
		t.Fatalf("api_key should be masked, got %q", got.APIKey)
	}

	if unknown := call("sk-unknown-agentconfig"); unknown.Found || unknown.URL != "" {
		t.Fatalf("unknown key response = %+v", unknown)
	}
	if placeholder := call("your-api-key-1"); placeholder.Found || placeholder.URL != "" {
		t.Fatalf("placeholder key response = %+v", placeholder)
	}

	if err := usage.UpsertAPIKey(usage.APIKeyRow{
		ID:       "key-agentconfig-public",
		Key:      apiKey,
		Name:     "Public key",
		Disabled: true,
	}); err != nil {
		t.Fatalf("disable key: %v", err)
	}
	if disabled := call(apiKey); disabled.Found || disabled.URL != "" {
		t.Fatalf("disabled key response = %+v", disabled)
	}
}

func TestPublicAgentConfigLinkIncludesAPIKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupPermissionProfilesTestDB(t)
	const apiKey = "sk-agentconfig-direct"
	if err := usage.UpsertAPIKey(usage.APIKeyRow{
		ID:            "key-agentconfig-direct",
		Key:           apiKey,
		Name:          "Direct key",
		AllowedModels: []string{"gpt-5.4"},
	}); err != nil {
		t.Fatalf("UpsertAPIKey: %v", err)
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v0/management/public/agentconfig",
		bytes.NewReader([]byte(`{"api_key":"`+apiKey+`","label":"Direct"}`)))
	c.Request.RemoteAddr = "127.0.0.1:1234"
	c.Request.Host = "relay.example.com"
	c.Request.Header.Set("Content-Type", "application/json")
	h := NewHandler(&config.Config{}, "", nil)
	h.GetPublicAgentConfigLink(c)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var got agentConfigResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	envelope := decodeAgentConfigLink(t, got.URL)
	if envelope["trust"] != "self" {
		t.Fatalf("trust = %v, want self", envelope["trust"])
	}
	payload, _ := envelope["payload"].(map[string]any)
	if payload["alg"] != "none" {
		t.Fatalf("payload = %#v", payload)
	}
	ct, _ := payload["ct"].(string)
	secretBytes, err := base64.StdEncoding.DecodeString(ct)
	if err != nil {
		t.Fatalf("decode ct: %v", err)
	}
	var secret struct {
		Secrets map[string]map[string]string `json:"secrets"`
	}
	if err := json.Unmarshal(secretBytes, &secret); err != nil {
		t.Fatalf("unmarshal secret: %v", err)
	}
	if secret.Secrets["clirelay"]["apiKey"] != apiKey {
		t.Fatalf("secrets = %#v", secret.Secrets)
	}
}
