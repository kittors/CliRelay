package executor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/tlsfingerprint"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

func TestNewProxyAwareWebsocketDialerUsesTLSFingerprintWhenEnabled(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		msgType, msg, err := conn.ReadMessage()
		if err != nil {
			return
		}
		_ = conn.WriteMessage(msgType, msg)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()

	auth := &cliproxyauth.Auth{ID: "codex-ws-tls", Provider: "codex"}

	disabledCfg := &config.Config{}
	disabledCfg.InsecureSkipVerify = true
	disabledDialer := newProxyAwareWebsocketDialer(context.Background(), disabledCfg, auth)
	if disabledDialer.NetDialTLSContext != nil {
		t.Fatal("expected NetDialTLSContext to stay nil when TLS fingerprinting is disabled")
	}

	enabledCfg := &config.Config{}
	enabledCfg.InsecureSkipVerify = true
	enabledCfg.IdentityFingerprint.Codex.TLSFingerprint = config.TLSFingerprintConfig{
		Enabled: true,
		Profile: tlsfingerprint.ProfileChrome,
	}
	dialer := newProxyAwareWebsocketDialer(context.Background(), enabledCfg, auth)
	if dialer.NetDialTLSContext == nil {
		t.Fatal("expected NetDialTLSContext to be wired when Codex TLS fingerprinting is enabled")
	}

	wsURL := "wss" + strings.TrimPrefix(server.URL, "https")
	conn, resp, err := dialer.DialContext(context.Background(), wsURL, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("DialContext over fingerprinted WSS failed: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if err := conn.WriteMessage(websocket.TextMessage, []byte("ping-codex")); err != nil {
		t.Fatalf("WriteMessage: %v", err)
	}
	_, payload, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	if string(payload) != "ping-codex" {
		t.Fatalf("echo = %q, want ping-codex", string(payload))
	}
}
