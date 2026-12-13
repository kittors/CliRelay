// Package util provides utility functions for the CLI Proxy API server.
// It includes helper functions for proxy configuration, HTTP client setup,
// log level management, and other common operations used across the application.
package util

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/errclassify"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/egressbreaker"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
	log "github.com/sirupsen/logrus"
	"golang.org/x/net/proxy"
)

const (
	DefaultHTTPClientTimeout        = 30 * time.Second
	DefaultHTTPDialTimeout          = 10 * time.Second
	DefaultHTTPTLSHandshakeTimeout  = 10 * time.Second
	DefaultHTTPResponseHeaderTimout = 600 * time.Second
	DefaultHTTPIdleConnTimeout      = 90 * time.Second
)

// HTTP/2 liveness check for upstream connections.
//
// net/http keeps sending requests on an HTTP/2 connection for as long as the
// connection looks usable locally. It cannot see a peer that went silent
// without a FIN or RST, which is what a network interruption leaves behind:
// behind a proxy the kernel still receives ACKs, so the connection never
// errors, yet nothing sent on it is answered. ResponseHeaderTimeout does not
// cover this. It starts only after the request body has been written, a body
// stalls on flow control once no WINDOW_UPDATE arrives, and a request that
// does time out leaves the connection in the pool for the next one.
//
// With SendPingTimeout set, a connection that has received no frame for
// DefaultHTTP2ReadIdleTimeout sends a PING and is closed when the reply takes
// longer than DefaultHTTP2PingTimeout. Requests on it then fail right away
// instead of waiting for the client to give up, and later requests open a
// fresh connection, so a dead connection is in use for at most the sum of the
// two. The values match the TLS fingerprint transports, which check their own
// HTTP/2 connections the same way.
//
// These PINGs also keep a connection alive on the wire, so a transport that
// sends them must keep IdleConnTimeout set; without it a connection nobody
// uses any more would never close.
const (
	DefaultHTTP2ReadIdleTimeout = 30 * time.Second
	DefaultHTTP2PingTimeout     = 15 * time.Second
)

// newHTTP2LivenessConfig returns a value of its own for each transport, so
// adjusting one transport's settings cannot change another's.
func newHTTP2LivenessConfig() *http.HTTP2Config {
	return &http.HTTP2Config{
		SendPingTimeout: DefaultHTTP2ReadIdleTimeout,
		PingTimeout:     DefaultHTTP2PingTimeout,
	}
}

func NewHTTPClient(timeout time.Duration) *http.Client {
	client := &http.Client{}
	if timeout > 0 {
		client.Timeout = timeout
	}
	return client
}

// ProxyTransportOptions configures outbound proxy transport construction.
type ProxyTransportOptions struct {
	PreferIPv4  bool
	DialControl func(network, address string, c syscall.RawConn) error
}

func newDefaultTransportWithControl(preferIPv4 bool, dialControl func(network, address string, c syscall.RawConn) error) *http.Transport {
	dialer := &net.Dialer{
		Timeout:   DefaultHTTPDialTimeout,
		KeepAlive: 30 * time.Second,
		Control:   dialControl,
	}
	dialContext := dialer.DialContext
	if preferIPv4 {
		dialer.LocalAddr = &net.TCPAddr{IP: net.IPv4zero}
		dialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp4", addr)
		}
	}
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       DefaultHTTPIdleConnTimeout,
		TLSHandshakeTimeout:   DefaultHTTPTLSHandshakeTimeout,
		ResponseHeaderTimeout: DefaultHTTPResponseHeaderTimout,
		ExpectContinueTimeout: time.Second,
		MaxIdleConnsPerHost:   20,
		HTTP2:                 newHTTP2LivenessConfig(),
	}
}

func NewDefaultTransport(preferIPv4 bool) *http.Transport {
	return newDefaultTransportWithControl(preferIPv4, nil)
}

// BuildProxyTransportWithError constructs an outbound proxy *http.Transport and
// returns a structured, sanitized error explaining why construction failed
// (instead of a bare nil transport / "failed to build proxy transport").
func BuildProxyTransportWithError(proxyURL string, preferIPv4 bool) (*http.Transport, error) {
	return BuildProxyTransportWithOptions(proxyURL, ProxyTransportOptions{PreferIPv4: preferIPv4})
}

// BuildProxyTransportWithOptions constructs an outbound proxy *http.Transport
// with optional dial-time socket controls (e.g. PublicOnlyDialControl for
// tenant-supplied proxy URLs).
func BuildProxyTransportWithOptions(proxyURL string, opts ProxyTransportOptions) (*http.Transport, error) {
	proxyURL = strings.TrimSpace(proxyURL)
	if proxyURL == "" {
		return nil, errclassify.ValidateProxyURL(proxyURL)
	}
	if validationErr := errclassify.ValidateProxyURL(proxyURL); validationErr != nil {
		return nil, validationErr
	}

	parsedURL, errParse := url.Parse(proxyURL)
	if errParse != nil {
		return nil, fmt.Errorf("parse proxy URL failed: %s", errclassify.SanitizeText(errParse.Error()))
	}

	transport := newDefaultTransportWithControl(opts.PreferIPv4, opts.DialControl)
	switch strings.ToLower(parsedURL.Scheme) {
	case "socks5", "socks5h":
		var proxyAuth *proxy.Auth
		if parsedURL.User != nil {
			username := parsedURL.User.Username()
			password, _ := parsedURL.User.Password()
			proxyAuth = &proxy.Auth{User: username, Password: password}
		}
		proxyNetwork := "tcp"
		if opts.PreferIPv4 {
			proxyNetwork = "tcp4"
		}
		// Failures of the proxy hop itself are marked where they happen (see
		// package egressbreaker): the connect to the proxy here, a rejected
		// authentication below. The marks do not change the error text.
		forwardDialer := &net.Dialer{
			Timeout:   DefaultHTTPDialTimeout,
			KeepAlive: 30 * time.Second,
			Control:   opts.DialControl,
		}
		dialer, errSOCKS5 := proxy.SOCKS5(proxyNetwork, parsedURL.Host, proxyAuth, egressbreaker.HopDialer{Base: forwardDialer.DialContext})
		if errSOCKS5 != nil {
			return nil, fmt.Errorf("create SOCKS5 dialer failed: %s", errclassify.SanitizeText(errSOCKS5.Error()))
		}
		transport.Proxy = nil
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if contextDialer, ok := dialer.(proxy.ContextDialer); ok {
				conn, err := contextDialer.DialContext(ctx, network, addr)
				return conn, egressbreaker.MarkSOCKS5(err)
			}
			conn, err := dialer.Dial(network, addr)
			return conn, egressbreaker.MarkSOCKS5(err)
		}
	case "http", "https":
		transport.Proxy = http.ProxyURL(parsedURL)
		// With a proxy set the transport dials nothing but the proxy, so a
		// failed dial is the proxy being out of reach.
		transport.DialContext = egressbreaker.MarkDial(transport.DialContext)
		transport.OnProxyConnectResponse = markProxyConnectRejection
	default:
		return nil, errclassify.ValidateProxyURL(proxyURL)
	}

	return transport, nil
}

func BuildProxyTransport(proxyURL string, preferIPv4 bool) *http.Transport {
	if strings.TrimSpace(proxyURL) == "" {
		return nil
	}
	transport, err := BuildProxyTransportWithError(proxyURL, preferIPv4)
	if err != nil {
		log.Errorf("build proxy transport failed: %s", errclassify.SanitizeText(err.Error()))
		return nil
	}
	return transport
}

// markProxyConnectRejection is the transport's OnProxyConnectResponse hook. A
// 407 to CONNECT is the proxy refusing the credentials; it is returned marked
// as such, with the text the transport would have produced on its own (the
// status line without its code). Every other status is left to the transport.
func markProxyConnectRejection(_ context.Context, _ *url.URL, _ *http.Request, res *http.Response) error {
	if res == nil || res.StatusCode != http.StatusProxyAuthRequired {
		return nil
	}
	_, text, ok := strings.Cut(res.Status, " ")
	if !ok || strings.TrimSpace(text) == "" {
		text = http.StatusText(http.StatusProxyAuthRequired)
	}
	return egressbreaker.AuthRejected(errors.New(text))
}

type failClosedProxyTransport struct {
	err error
}

func (t failClosedProxyTransport) RoundTrip(_ *http.Request) (*http.Response, error) {
	return nil, t.err
}

// SetProxy configures the provided HTTP client with proxy settings from the configuration.
// It supports SOCKS5, HTTP, and HTTPS proxies. The function modifies the client's transport
// to route requests through the configured proxy server. When a non-empty ProxyURL cannot
// be parsed or built, it fails closed instead of silently dialing direct from the host IP.
func SetProxy(cfg *config.SDKConfig, httpClient *http.Client) *http.Client {
	if httpClient == nil {
		httpClient = NewHTTPClient(DefaultHTTPClientTimeout)
	}
	if cfg == nil {
		if httpClient.Transport == nil {
			httpClient.Transport = NewDefaultTransport(false)
		}
		return httpClient
	}
	if httpClient.Transport == nil {
		httpClient.Transport = NewDefaultTransport(cfg.PreferIPv4)
	}
	if proxyURL := strings.TrimSpace(cfg.ProxyURL); proxyURL != "" {
		transport, err := BuildProxyTransportWithError(proxyURL, cfg.PreferIPv4)
		if err == nil && transport != nil {
			httpClient.Transport = transport
		} else {
			if err == nil {
				err = fmt.Errorf("invalid proxy configuration: refusing to fall back to direct egress")
			}
			httpClient.Transport = failClosedProxyTransport{
				err: fmt.Errorf("invalid proxy configuration (%w): refusing to fall back to direct egress", err),
			}
			return httpClient
		}
	}
	if t, ok := httpClient.Transport.(*http.Transport); ok {
		ApplyTLSConfig(t, cfg)
	}
	return httpClient
}
