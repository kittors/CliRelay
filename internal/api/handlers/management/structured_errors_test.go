package management

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/errclassify"
)

func TestPostProxyPoolCheckReturnsStructuredErrorCodes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("missing scheme reports proxy_invalid_url with actionable reason", func(t *testing.T) {
		h := NewHandler(&config.Config{}, "", nil)
		defer h.Close()

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/proxy-pool/check", bytes.NewBufferString(`{"url":"203.0.113.10:1080"}`))
		c.Request.Header.Set("Content-Type", "application/json")

		h.PostProxyPoolCheck(c)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
		env := decodeErrorEnvelope(t, w.Body.Bytes())
		if env.Error.Code != errclassify.CodeProxyInvalidURL {
			t.Fatalf("code = %q, want %q", env.Error.Code, errclassify.CodeProxyInvalidURL)
		}
		if !strings.Contains(env.Error.Message, "socks5h://") {
			t.Fatalf("message = %q, want supported schemes including socks5h://", env.Error.Message)
		}
	})

	t.Run("port out of range reports invalid_port", func(t *testing.T) {
		h := NewHandler(&config.Config{}, "", nil)
		defer h.Close()

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/proxy-pool/check", bytes.NewBufferString(`{"url":"socks5://203.0.113.10:70000"}`))
		c.Request.Header.Set("Content-Type", "application/json")

		h.PostProxyPoolCheck(c)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
		env := decodeErrorEnvelope(t, w.Body.Bytes())
		if env.Error.Code != errclassify.CodeProxyInvalidURL {
			t.Fatalf("code = %q, want %q", env.Error.Code, errclassify.CodeProxyInvalidURL)
		}
		if !strings.Contains(env.Error.Message, "1–65535") {
			t.Fatalf("message = %q, want port range explanation", env.Error.Message)
		}
	})

	t.Run("HTTP 407 proxy auth failure returns proxy_auth_failed without credential leak", func(t *testing.T) {
		proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "Proxy Authentication Required", http.StatusProxyAuthRequired)
		}))
		defer proxyServer.Close()

		proxyWithAuth := strings.Replace(proxyServer.URL, "http://", "http://alice:SecretProxyPass88@", 1)
		h := NewHandler(&config.Config{
			ProxyPool: []config.ProxyPoolEntry{
				{ID: "hk-auth", Name: "香港认证代理", URL: proxyWithAuth, Enabled: true},
			},
		}, "", nil)
		defer h.Close()

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/proxy-pool/check", bytes.NewBufferString(`{"id":"hk-auth","test_url":"http://target.example/generate_204"}`))
		c.Request.Header.Set("Content-Type", "application/json")

		h.PostProxyPoolCheck(c)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		bodyText := w.Body.String()
		if strings.Contains(bodyText, "alice") || strings.Contains(bodyText, "SecretProxyPass88") {
			t.Fatalf("response leaked proxy credentials: %s", bodyText)
		}
		var resp struct {
			OK           bool   `json:"ok"`
			Code         string `json:"code"`
			ErrorCode    string `json:"error_code"`
			ErrorSummary string `json:"error_summary"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if resp.OK || resp.Code != errclassify.CodeProxyAuthFailed || resp.ErrorCode != errclassify.CodeProxyAuthFailed {
			t.Fatalf("resp = %+v, want proxy_auth_failed", resp)
		}
		if !strings.Contains(resp.ErrorSummary, "香港认证代理") {
			t.Fatalf("error_summary = %q, want proxy name", resp.ErrorSummary)
		}
	})

	t.Run("refused proxy port returns proxy_connection_refused", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		closedAddr := ln.Addr().String()
		_ = ln.Close()

		h := NewHandler(&config.Config{}, "", nil)
		defer h.Close()

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/proxy-pool/check", bytes.NewBufferString(`{"url":"http://`+closedAddr+`","test_url":"http://target.example/generate_204"}`))
		c.Request.Header.Set("Content-Type", "application/json")

		h.PostProxyPoolCheck(c)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var resp struct {
			OK        bool   `json:"ok"`
			Code      string `json:"code"`
			ErrorCode string `json:"error_code"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if resp.OK || resp.Code != errclassify.CodeProxyConnectionRefused {
			t.Fatalf("resp = %+v, want proxy_connection_refused", resp)
		}
	})
}

func TestManagementURLValidationEndpointsRejectBadURLsActionably(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("PutProxyURL rejects missing scheme", func(t *testing.T) {
		h := NewHandler(&config.Config{}, "", nil)
		defer h.Close()

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPut, "/proxy-url", bytes.NewBufferString(`{"value":"127.0.0.1:7890"}`))
		c.Request.Header.Set("Content-Type", "application/json")

		h.PutProxyURL(c)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
		env := decodeErrorEnvelope(t, w.Body.Bytes())
		if env.Error.Code != errclassify.CodeProxyInvalidURL {
			t.Fatalf("code = %q, want %q", env.Error.Code, errclassify.CodeProxyInvalidURL)
		}
	})

	t.Run("PutAmpUpstreamURL rejects unsupported scheme", func(t *testing.T) {
		h := NewHandler(&config.Config{}, "", nil)
		defer h.Close()

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPut, "/ampcode/upstream-url", bytes.NewBufferString(`{"value":"ftp://amp.example.com"}`))
		c.Request.Header.Set("Content-Type", "application/json")

		h.PutAmpUpstreamURL(c)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
		env := decodeErrorEnvelope(t, w.Body.Bytes())
		if env.Error.Code != "invalid_url" || !strings.Contains(env.Error.Message, "ftp://") {
			t.Fatalf("env = %+v, want invalid_url naming ftp://", env)
		}
	})

	t.Run("PutOpenAICompat rejects invalid base-url", func(t *testing.T) {
		h := NewHandler(&config.Config{}, "", nil)
		defer h.Close()

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPut, "/openai-compatibility", bytes.NewBufferString(`[{"name":"demo","base-url":"api.openai.com/v1","api-key-entries":[{"api-key":"test-k"}]}]`))
		c.Request.Header.Set("Content-Type", "application/json")

		h.ProviderKeys().PutOpenAICompat(c)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
		env := decodeErrorEnvelope(t, w.Body.Bytes())
		if env.Error.Code != "invalid_url" || !strings.Contains(env.Error.Message, "缺少协议") {
			t.Fatalf("env = %+v, want invalid_url explaining missing scheme", env)
		}
	})

	t.Run("PostOAuthCallback rejects redirect_url without scheme", func(t *testing.T) {
		h := NewHandler(&config.Config{}, "", nil)
		defer h.Close()

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/oauth-callback", bytes.NewBufferString(`{"provider":"codex","redirect_url":"localhost:1455/callback?code=abc&state=st1"}`))
		c.Request.Header.Set("Content-Type", "application/json")

		h.PostOAuthCallback(c)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "invalid_redirect_url") || !strings.Contains(w.Body.String(), "缺少协议") {
			t.Fatalf("body = %s, want invalid_redirect_url with missing scheme reason", w.Body.String())
		}
	})
}

func TestOAuthStartFailureRedactsAllSecretsAndClassifies(t *testing.T) {
	fakeKey := "sk-" + "oauthSecretKey12345678"
	err := errors.New("socks connect tcp 203.0.113.10:1080->auth.x.ai:443: username/password authentication failed; Authorization: Bearer " + fakeKey + "; Cookie: sid=cookieSecret77; postgres://admin:DbPass66@10.0.0.1:5432/db")
	body := oauthStartFailure("failed to generate authorization url", err)

	if body["code"] != errclassify.CodeProxyAuthFailed {
		t.Fatalf("code = %v, want %q", body["code"], errclassify.CodeProxyAuthFailed)
	}
	rawJSON, _ := json.Marshal(body)
	text := string(rawJSON)
	for _, secret := range []string{fakeKey, "cookieSecret77", "DbPass66", "admin:DbPass66"} {
		if strings.Contains(text, secret) {
			t.Fatalf("oauthStartFailure leaked %q in %s", secret, text)
		}
	}
}
