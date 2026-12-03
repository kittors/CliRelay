package executor

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/errclassify"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/egressbreaker"
	log "github.com/sirupsen/logrus"
	"golang.org/x/net/proxy"
)

func failClosedWebsocketDialer(dialer *websocket.Dialer, err error) *websocket.Dialer {
	dialer.Proxy = nil
	dialer.NetDialContext = func(_ context.Context, _, _ string) (net.Conn, error) {
		return nil, err
	}
	return dialer
}

func newProxyAwareWebsocketDialer(ctx context.Context, cfg *config.Config, auth *cliproxyauth.Auth) *websocket.Dialer {
	dialer := &websocket.Dialer{
		Proxy:             http.ProxyFromEnvironment,
		HandshakeTimeout:  codexResponsesWebsocketHandshakeTO,
		EnableCompression: true,
		NetDialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
	}

	proxyURL, errProxy := resolveAuthProxyURLStrict(cfg, auth)
	if errProxy != nil {
		log.Warnf("codex websockets executor: bound proxy unavailable, failing closed: %v", errProxy)
		recordRequestLogEgressRoute(ctx, cfg, auth, "")
		return failClosedWebsocketDialer(dialer, errProxy)
	}
	recordRequestLogEgressRoute(ctx, cfg, auth, proxyURL)
	if proxyURL != "" {
		if validationErr := errclassify.ValidateProxyURL(proxyURL); validationErr != nil {
			log.Errorf("codex websockets executor: invalid proxy URL: %s", validationErr.Message)
			return failClosedWebsocketDialer(dialer, validationErr)
		}
	}

	// Keep WebSocket TLS ClientHello aligned with Codex HTTP inference when
	// TLS fingerprinting is enabled. DialHTTP1TLSContext tunnels through the
	// same proxy (with egressbreaker marks) and pins ALPN to http/1.1 so
	// gorilla/websocket upgrades never negotiate HTTP/2.
	if fpRT := tlsFingerprintRoundTripperTyped(cfg, auth, proxyURL); fpRT != nil {
		dialer.Proxy = nil
		dialer.NetDialTLSContext = fpRT.DialHTTP1TLSContext
		if proxyURL == "" {
			return dialer
		}
	}

	if proxyURL == "" {
		return dialer
	}

	parsedURL, errParse := url.Parse(proxyURL)
	if errParse != nil {
		log.Errorf("codex websockets executor: parse proxy URL failed: %s", errclassify.SanitizeText(errParse.Error()))
		return failClosedWebsocketDialer(dialer, fmt.Errorf("invalid proxy URL for websocket egress: %s", errclassify.SanitizeText(errParse.Error())))
	}

	switch strings.ToLower(parsedURL.Scheme) {
	case "socks5", "socks5h":
		var proxyAuth *proxy.Auth
		if parsedURL.User != nil {
			username := parsedURL.User.Username()
			password, _ := parsedURL.User.Password()
			proxyAuth = &proxy.Auth{User: username, Password: password}
		}
		// Failures of the proxy hop itself are marked where they happen (see
		// package egressbreaker), as util.BuildProxyTransport marks them for
		// HTTP requests. The marks do not change the error text.
		socksDialer, errSOCKS5 := proxy.SOCKS5("tcp", parsedURL.Host, proxyAuth, egressbreaker.HopDialer{Base: proxy.Direct.DialContext})
		if errSOCKS5 != nil {
			log.Errorf("codex websockets executor: create SOCKS5 dialer failed: %v", errSOCKS5)
			return failClosedWebsocketDialer(dialer, fmt.Errorf("create SOCKS5 dialer failed: %w", errSOCKS5))
		}
		dialer.Proxy = nil
		dialer.NetDialContext = func(_ context.Context, network, addr string) (net.Conn, error) {
			conn, err := socksDialer.Dial(network, addr)
			return conn, egressbreaker.MarkSOCKS5(err)
		}
	case "http", "https":
		// When NetDialTLSContext is provided by tlsfingerprint, wss:// tunnels
		// inside DialHTTP1TLSContext directly; setting dialer.Proxy would cause
		// gorilla/websocket to open a duplicate CONNECT tunnel before calling
		// NetDialTLSContext. Plain ws:// keeps http.ProxyURL for local tests.
		if dialer.NetDialTLSContext == nil {
			dialer.Proxy = http.ProxyURL(parsedURL)
			// With a proxy set this dial only ever connects to the proxy. The
			// CONNECT exchange is gorilla's own and reports a 407 as plain text,
			// so a rejected authentication is not recognised on this path.
			dialer.NetDialContext = egressbreaker.MarkDial(dialer.NetDialContext)
		}
	default:
		log.Errorf("codex websockets executor: unsupported proxy scheme: %s", parsedURL.Scheme)
		return failClosedWebsocketDialer(dialer, fmt.Errorf("unsupported websocket proxy scheme: %s", parsedURL.Scheme))
	}

	return dialer
}
