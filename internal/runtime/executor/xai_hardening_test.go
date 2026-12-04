package executor

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	xaiauth "github.com/router-for-me/CLIProxyAPI/v6/internal/auth/xai"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/tlsfingerprint"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

var traceparentRe = regexp.MustCompile(`^00-[0-9a-f]{32}-[0-9a-f]{16}-01$`)

func TestXAIChatHeadersAlignOfficialGrokBuildProtocol(t *testing.T) {
	cfg := &config.Config{
		IdentityFingerprint: config.IdentityFingerprintConfig{
			XAI: config.XAIIdentityFingerprintConfig{
				Enabled:            true,
				GrokConversationID: "conv-pinned-from-config",
			},
		},
	}
	authA := grokBuildOAuthAuth("xai-acct-a", "a@example.com")
	authB := grokBuildOAuthAuth("xai-acct-b", "b@example.com")

	reqA1 := httptest.NewRequest(http.MethodPost, xaiauth.CLIChatProxyBaseURL+"/responses", nil)
	applyXAIChatHeadersForRequest(reqA1, cfg, authA, "tok-a", true, "grok-4", "cache-key-1")

	if got := reqA1.Header.Get("Connection"); got != "" {
		t.Fatalf("Connection header must be omitted on HTTP/2, got %q", got)
	}
	if got := reqA1.Header.Get("X-AuthenticateResponse"); got != "authenticate-response" {
		t.Fatalf("X-AuthenticateResponse = %q, want authenticate-response", got)
	}
	if got := reqA1.Header.Get("X-Grok-Client-Mode"); got != "headless" {
		t.Fatalf("X-Grok-Client-Mode = %q, want headless for grok-shell", got)
	}
	if got := reqA1.Header.Get("X-Grok-Conv-Id"); got != "conv-pinned-from-config" {
		t.Fatalf("X-Grok-Conv-Id = %q, want configured GrokConversationID", got)
	}
	if got := reqA1.Header.Get("X-Grok-Model-Override"); got != "grok-4" {
		t.Fatalf("X-Grok-Model-Override = %q, want grok-4", got)
	}
	if got := reqA1.Header.Get("X-Grok-User-Id"); got != "xai-acct-a-subject" {
		t.Fatalf("X-Grok-User-Id = %q, want xai-acct-a-subject", got)
	}
	sessionID := reqA1.Header.Get("X-Grok-Session-Id")
	wantGroupID := uuid.NewSHA1(uuid.NameSpaceOID, []byte("xai:grok-build:conversation-group:"+sessionID)).String()
	if got := reqA1.Header.Get("X-Grok-Conv-Group-Id"); got != wantGroupID {
		t.Fatalf("X-Grok-Conv-Group-Id = %q, want %q", got, wantGroupID)
	}
	if got := reqA1.Header.Get("Traceparent"); !traceparentRe.MatchString(got) {
		t.Fatalf("Traceparent = %q, want valid W3C traceparent", got)
	}
	if _, err := uuid.Parse(reqA1.Header.Get("X-Grok-Req-Id")); err != nil {
		t.Fatalf("X-Grok-Req-Id = %q is not a UUID: %v", reqA1.Header.Get("X-Grok-Req-Id"), err)
	}

	// Same account derives a stable X-Grok-Agent-Id across requests; a different account gets a different one.
	reqA2 := httptest.NewRequest(http.MethodPost, xaiauth.CLIChatProxyBaseURL+"/responses", nil)
	applyXAIChatHeadersForRequest(reqA2, cfg, authA, "tok-a", true, "grok-4", "cache-key-1")
	if reqA1.Header.Get("X-Grok-Agent-Id") != reqA2.Header.Get("X-Grok-Agent-Id") {
		t.Fatalf("same account rotated X-Grok-Agent-Id: %q vs %q", reqA1.Header.Get("X-Grok-Agent-Id"), reqA2.Header.Get("X-Grok-Agent-Id"))
	}
	reqB := httptest.NewRequest(http.MethodPost, xaiauth.CLIChatProxyBaseURL+"/responses", nil)
	applyXAIChatHeadersForRequest(reqB, cfg, authB, "tok-b", true, "grok-4", "cache-key-1")
	if reqA1.Header.Get("X-Grok-Agent-Id") == reqB.Header.Get("X-Grok-Agent-Id") {
		t.Fatalf("distinct accounts shared X-Grok-Agent-Id %q", reqA1.Header.Get("X-Grok-Agent-Id"))
	}
}

func TestXAITLSFingerprintTransportIsolatesAccountsAndUsesRustls(t *testing.T) {
	tlsfingerprint.DefaultPool().Clear()
	t.Cleanup(tlsfingerprint.DefaultPool().Clear)

	cfg := &config.Config{
		SDKConfig: config.SDKConfig{InsecureSkipVerify: true},
		IdentityFingerprint: config.IdentityFingerprintConfig{
			XAI: config.DefaultXAIIdentityFingerprint(),
		},
	}
	authA := &cliproxyauth.Auth{ID: "xai-iso-a", Provider: "xai", Metadata: map[string]any{"sub": "sub-a"}}
	authB := &cliproxyauth.Auth{ID: "xai-iso-b", Provider: "xai", Metadata: map[string]any{"sub": "sub-b"}}

	rtA1 := tlsFingerprintRoundTripperTyped(cfg, authA, "")
	rtA2 := tlsFingerprintRoundTripperTyped(cfg, authA, "")
	rtB := tlsFingerprintRoundTripperTyped(cfg, authB, "")

	if rtA1 == nil || rtB == nil {
		t.Fatal("expected non-nil fingerprinted RoundTrippers for xAI")
	}
	if rtA1.Profile() != tlsfingerprint.ProfileRustls {
		t.Fatalf("xAI profile = %q, want %q", rtA1.Profile(), tlsfingerprint.ProfileRustls)
	}
	if rtA1 != rtA2 {
		t.Fatal("same xAI account must reuse its RoundTripper")
	}
	if rtA1 == rtB {
		t.Fatal("distinct xAI accounts must never share a RoundTripper")
	}

	// Verify HTTPS goes over rustls ClientHello while plaintext HTTP uses fallback via schemeSplit.
	var capturedCiphers []uint16
	tlsSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "tls-ok")
	}))
	tlsSrv.EnableHTTP2 = true
	tlsSrv.TLS = &tls.Config{
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			capturedCiphers = append([]uint16(nil), hello.CipherSuites...)
			return nil, nil
		},
	}
	tlsSrv.StartTLS()
	defer tlsSrv.Close()

	plainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "plain-ok")
	}))
	defer plainSrv.Close()

	client := newProxyAwareHTTPClient(context.Background(), cfg, authA, 0)
	respTLS, err := client.Get(tlsSrv.URL)
	if err != nil {
		t.Fatalf("HTTPS GET: %v", err)
	}
	bodyTLS, _ := io.ReadAll(respTLS.Body)
	_ = respTLS.Body.Close()
	if strings.TrimSpace(string(bodyTLS)) != "tls-ok" {
		t.Fatalf("HTTPS body = %q, want tls-ok", string(bodyTLS))
	}
	if len(capturedCiphers) != 9 {
		t.Fatalf("xAI HTTPS cipher suite count = %d, want 9 (rustls)", len(capturedCiphers))
	}

	respPlain, err := client.Get(plainSrv.URL)
	if err != nil {
		t.Fatalf("plaintext HTTP GET through schemeSplit: %v", err)
	}
	bodyPlain, _ := io.ReadAll(respPlain.Body)
	_ = respPlain.Body.Close()
	if strings.TrimSpace(string(bodyPlain)) != "plain-ok" {
		t.Fatalf("plaintext body = %q, want plain-ok", string(bodyPlain))
	}
}
