package xai

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/grokclientver"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/tlsfingerprint"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

func makeTestJWT(headerJSON, payloadJSON string) string {
	h := base64.RawURLEncoding.EncodeToString([]byte(headerJSON))
	p := base64.RawURLEncoding.EncodeToString([]byte(payloadJSON))
	return h + "." + p + ".sig"
}

func TestBuildAuthorizeURLOmitsProxyReferrer(t *testing.T) {
	authURL, err := BuildAuthorizeURL(AuthorizeURLParams{
		AuthorizationEndpoint: "https://auth.x.ai/oauth2/auth",
		RedirectURI:           "http://localhost:1456/xai/callback",
		CodeChallenge:         "challenge-123",
		State:                 "state-123",
		Nonce:                 "nonce-123",
	})
	if err != nil {
		t.Fatalf("BuildAuthorizeURL: %v", err)
	}
	parsed, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	if got := parsed.Query().Get("referrer"); got != "" {
		t.Fatalf("authorize URL leaked referrer=%q, want omitted", got)
	}
	if strings.Contains(strings.ToLower(authURL), "cli-proxy-api") {
		t.Fatalf("authorize URL leaked proxy branding: %s", authURL)
	}
}

func TestXAIAuthRefreshUsesRustlsAndGrokCLIUserAgent(t *testing.T) {
	tlsfingerprint.DefaultPool().Clear()
	t.Cleanup(tlsfingerprint.DefaultPool().Clear)

	var capturedUA string
	var capturedCiphers []uint16
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedUA = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"at-new","refresh_token":"rt-new","token_type":"Bearer","expires_in":3600}`)
	}))
	server.EnableHTTP2 = true
	server.TLS = &tls.Config{
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			capturedCiphers = append([]uint16(nil), hello.CipherSuites...)
			return nil, nil
		},
	}
	server.StartTLS()
	defer server.Close()

	cfg := &config.Config{
		SDKConfig: config.SDKConfig{InsecureSkipVerify: true},
		IdentityFingerprint: config.IdentityFingerprintConfig{
			XAI: config.DefaultXAIIdentityFingerprint(),
		},
	}
	authSvc := NewXAIAuthWithOptions(cfg, "", "xai-acct-1", "grok-shell/1.0.77 (macos; aarch64)")
	td, err := authSvc.RefreshTokens(context.Background(), "rt-old-rustls", server.URL)
	if err != nil {
		t.Fatalf("RefreshTokens: %v", err)
	}
	if td.AccessToken != "at-new" {
		t.Fatalf("AccessToken = %q, want at-new", td.AccessToken)
	}
	if want := "grok-shell/" + grokclientver.Current() + " (macos; aarch64)"; capturedUA != want {
		t.Fatalf("User-Agent = %q, want %q", capturedUA, want)
	}
	if len(capturedCiphers) != 9 {
		t.Fatalf("captured TLS cipher count = %d, want 9 (rustls 0.23 aws-lc-rs)", len(capturedCiphers))
	}
}

func TestInspectBotFlagParsesNumericClaimsOnly(t *testing.T) {
	cases := []struct {
		name      string
		token     string
		inspected bool
		flagged   bool
		source    int
	}{
		{
			name:      "bot_flag_source 1",
			token:     makeTestJWT(`{"alg":"ES256"}`, `{"sub":"u1","bot_flag_source":1}`),
			inspected: true, flagged: true, source: 1,
		},
		{
			name:      "bot_flag_source 2 takes precedence over bfs 1",
			token:     makeTestJWT(`{"alg":"ES256"}`, `{"sub":"u1","bot_flag_source":2,"bfs":1}`),
			inspected: true, flagged: true, source: 2,
		},
		{
			name:      "short alias bfs 2",
			token:     makeTestJWT(`{"alg":"ES256"}`, `{"sub":"u1","bfs":2}`),
			inspected: true, flagged: true, source: 2,
		},
		{
			name:      "string claim is ignored",
			token:     makeTestJWT(`{"alg":"ES256"}`, `{"sub":"u1","bot_flag_source":"1","bfs":"2"}`),
			inspected: true, flagged: false, source: 0,
		},
		{
			name:      "out of range number is ignored",
			token:     makeTestJWT(`{"alg":"ES256"}`, `{"sub":"u1","bot_flag_source":0,"bfs":3}`),
			inspected: true, flagged: false, source: 0,
		},
		{
			name:      "non-jwt opaque key",
			token:     "xai-opaque-api-key",
			inspected: false, flagged: false, source: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := InspectBotFlag(tc.token)
			if got.Inspected != tc.inspected || got.Flagged != tc.flagged || got.Source != tc.source {
				t.Fatalf("InspectBotFlag = %+v, want inspected=%v flagged=%v source=%d", got, tc.inspected, tc.flagged, tc.source)
			}
			auth := &cliproxyauth.Auth{Metadata: map[string]any{"access_token": tc.token}}
			gotAuth := InspectAuthBotFlag(auth)
			if gotAuth != got {
				t.Fatalf("InspectAuthBotFlag = %+v, want %+v", gotAuth, got)
			}
		})
	}
}

func TestConvertSSOToTokensSendsChromeHeadersConsentTokenAndCFClearance(t *testing.T) {
	instantSSOSleep(t)

	validConsentJWT := makeTestJWT(
		`{"alg":"ES256","typ":"consent+jwt"}`,
		`{"aud":"consent","dc":"dev-1","exp":4102444800}`,
	)

	var approveReqHeaders http.Header
	var approveForm url.Values
	var accountsCookies string
	var accountsHeaders http.Header

	auth := &XAIAuth{httpClient: &http.Client{Transport: ssoRoundTrip(func(req *http.Request) (*http.Response, error) {
		form := url.Values{}
		if req.Body != nil {
			raw, _ := io.ReadAll(req.Body)
			form, _ = url.ParseQuery(string(raw))
		}
		switch {
		case req.Method == http.MethodGet && req.URL.String() == ssoAccountsURL:
			accountsCookies = req.Header.Get("Cookie")
			accountsHeaders = req.Header.Clone()
			return ssoResponse(req, http.StatusOK, nil, "<html>account</html>"), nil
		case req.Method == http.MethodPost && req.URL.String() == ssoDeviceCodeURL:
			return ssoResponse(req, http.StatusOK, nil, `{"device_code":"dev-1","user_code":"ABCD-1234","verification_uri_complete":"https://auth.x.ai/oauth2/device/verify?user_code=ABCD-1234","interval":1,"expires_in":600}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/oauth2/device/verify":
			return ssoResponse(req, http.StatusOK, nil, "<html>verify</html>"), nil
		case req.Method == http.MethodPost && req.URL.String() == ssoVerifyURL:
			return ssoResponse(req, http.StatusFound, http.Header{"Location": {"/oauth2/device/consent?user_code=ABCD-1234"}}, ""), nil
		case req.Method == http.MethodGet && req.URL.Path == "/oauth2/device/consent":
			htmlBody := `<form><input type="hidden" name="user_code" value="ABCD-1234"><input type="hidden" name="consent_token" value="` + validConsentJWT + `"></form>`
			return ssoResponse(req, http.StatusOK, nil, htmlBody), nil
		case req.Method == http.MethodPost && req.URL.String() == ssoApproveURL:
			approveForm = form
			approveReqHeaders = req.Header.Clone()
			return ssoResponse(req, http.StatusSeeOther, http.Header{"Location": {"/oauth2/device/done"}}, ""), nil
		case req.Method == http.MethodGet && req.URL.Path == "/oauth2/device/done":
			return ssoResponse(req, http.StatusOK, nil, "<html>done</html>"), nil
		case req.Method == http.MethodPost && req.URL.String() == ssoTokenURL:
			return ssoResponse(req, http.StatusOK, nil, `{"access_token":"xai-at","refresh_token":"xai-rt","id_token":"`+fakeIDToken("alice@example.net")+`","token_type":"Bearer","expires_in":3600}`), nil
		}
		t.Fatalf("unexpected request %s %s", req.Method, req.URL)
		return nil, nil
	})}}

	tokens, _, err := auth.ConvertSSOToTokens(context.Background(), "sso=tok-1; sso-rw=tok-1; cf_clearance=cf-clear-xyz")
	if err != nil {
		t.Fatalf("ConvertSSOToTokens: %v", err)
	}
	if tokens.AccessToken != "xai-at" {
		t.Fatalf("AccessToken = %q, want xai-at", tokens.AccessToken)
	}
	if !strings.Contains(accountsCookies, "cf_clearance=cf-clear-xyz") {
		t.Fatalf("expected cf_clearance cookie forwarded, got %q", accountsCookies)
	}
	if !strings.Contains(accountsHeaders.Get("User-Agent"), "Chrome/133.0.0.0") {
		t.Fatalf("User-Agent = %q, want Chrome/133", accountsHeaders.Get("User-Agent"))
	}
	if !strings.Contains(accountsHeaders.Get("Sec-Ch-Ua"), `"133"`) {
		t.Fatalf("Sec-Ch-Ua = %q, want version 133 matching utls HelloChrome_133", accountsHeaders.Get("Sec-Ch-Ua"))
	}
	if accountsHeaders.Get("Sec-Fetch-Mode") != "navigate" || accountsHeaders.Get("Sec-Fetch-Dest") != "document" {
		t.Fatalf("missing Sec-Fetch navigation headers: %v", accountsHeaders)
	}
	if approveForm.Get("consent_token") != validConsentJWT {
		t.Fatalf("approve consent_token = %q, want %q", approveForm.Get("consent_token"), validConsentJWT)
	}
	if approveReqHeaders.Get("Origin") != "https://auth.x.ai" || !strings.Contains(approveReqHeaders.Get("Referer"), "/oauth2/device/consent") {
		t.Fatalf("approve Origin/Referer = (%q, %q)", approveReqHeaders.Get("Origin"), approveReqHeaders.Get("Referer"))
	}
}

func TestConvertSSOToTokensFailsFastOnCastleBrowserVerification(t *testing.T) {
	instantSSOSleep(t)

	auth := &XAIAuth{httpClient: &http.Client{Transport: ssoRoundTrip(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.String() == ssoAccountsURL:
			return ssoResponse(req, http.StatusOK, nil, "<html>ok</html>"), nil
		case req.Method == http.MethodPost && req.URL.String() == ssoDeviceCodeURL:
			return ssoResponse(req, http.StatusOK, nil, `{"device_code":"dev-1","user_code":"ABCD-1234","verification_uri_complete":"https://auth.x.ai/oauth2/device/verify?user_code=ABCD-1234","interval":1,"expires_in":600}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/oauth2/device/verify":
			return ssoResponse(req, http.StatusOK, nil, "<html>verify</html>"), nil
		case req.Method == http.MethodPost && req.URL.String() == ssoVerifyURL:
			return ssoResponse(req, http.StatusFound, http.Header{"Location": {"/oauth2/device/consent?user_code=ABCD-1234"}}, ""), nil
		case req.Method == http.MethodGet && req.URL.Path == "/oauth2/device/consent":
			return ssoResponse(req, http.StatusOK, nil, "<html>consent</html>"), nil
		case req.Method == http.MethodPost && req.URL.String() == ssoApproveURL:
			return ssoResponse(req, http.StatusForbidden, nil, `{"error":"Could not verify this browser"}`), nil
		}
		t.Fatalf("unexpected request %s %s", req.Method, req.URL)
		return nil, nil
	})}}

	_, _, err := auth.ConvertSSOToTokens(context.Background(), "fake-sso-token")
	if !errors.Is(err, ErrSSOBrowserVerificationRequired) {
		t.Fatalf("error = %v, want ErrSSOBrowserVerificationRequired", err)
	}
}
