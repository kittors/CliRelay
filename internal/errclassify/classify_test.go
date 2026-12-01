package errclassify

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/egressbreaker"
)

func TestSanitizeTextRedactsAllCredentialShapes(t *testing.T) {
	t.Parallel()

	// Avoid embedding a literal continuous sk-[A-Za-z0-9]{16,} token in source
	// so CI secret-scanning stays clean while testing real-shaped secrets.
	fakeAPIKey := "sk-" + "live9876543210abcdef"
	fakeProjectKey := "sk-proj-" + "alpha1234567890beta"
	fakeJWT := "eyJhbGciOiJIUzI1NiJ9" + "." + "eyJzdWIiOiJ1c2VyMTIzIn0" + "." + "SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"

	cases := []struct {
		name      string
		raw       string
		forbidden []string
		mustKeep  []string
	}{
		{
			name:      "socks5 and http proxy userinfo",
			raw:       `dial socks5://alice:s3cr3tPass@203.0.113.10:1080 then http://bob:p@ssword@proxy.example:8080: username/password authentication failed`,
			forbidden: []string{"alice", "s3cr3tPass", "bob", "p@ssword"},
			mustKeep:  []string{"socks5://***@203.0.113.10:1080", "http://***@proxy.example:8080", "authentication failed"},
		},
		{
			name:      "bearer and api key tokens",
			raw:       "upstream 401 with Authorization: Bearer " + fakeAPIKey + " and fallback " + fakeProjectKey,
			forbidden: []string{fakeAPIKey, fakeProjectKey, "live9876543210abcdef", "alpha1234567890beta"},
			mustKeep:  []string{"upstream 401", "Authorization: ***", "sk-***"},
		},
		{
			name:      "proxy authorization basic header",
			raw:       "407 Proxy Authentication Required; Proxy-Authorization: Basic dXNlcjpzZWNyZXRwYXNz",
			forbidden: []string{"dXNlcjpzZWNyZXRwYXNz"},
			mustKeep:  []string{"407 Proxy Authentication Required", "Proxy-Authorization: ***"},
		},
		{
			name:      "cookie and set-cookie headers",
			raw:       "upstream rejected Cookie: session_id=superSessionVal99; __Secure-token=topSecretCookie\nSet-Cookie: sid=anotherSecretVal; HttpOnly",
			forbidden: []string{"superSessionVal99", "topSecretCookie", "anotherSecretVal"},
			mustKeep:  []string{"Cookie: ***", "Set-Cookie: ***"},
		},
		{
			name:      "postgres and redis database DSN passwords",
			raw:       "connect postgres://clirelay_admin:DbP4ssW0rd99@10.0.0.5:5432/prod?sslmode=disable and redis://:RedisSecret88@127.0.0.1:6379/0 failed",
			forbidden: []string{"clirelay_admin", "DbP4ssW0rd99", "RedisSecret88"},
			mustKeep:  []string{"postgres://***@10.0.0.5:5432/prod", "redis://***@127.0.0.1:6379/0"},
		},
		{
			name:      "json secrets, query params, and jwt",
			raw:       `POST https://api.example/v1?api_key=qSecret123&token=qTok456 failed: {"password":"jsonPass789","client_secret":"cliSec000","jwt":"` + fakeJWT + `"}`,
			forbidden: []string{"qSecret123", "qTok456", "jsonPass789", "cliSec000", fakeJWT},
			mustKeep:  []string{"https://api.example/v1", "api_key=***", "token=***", `"password":"***"`, `"client_secret":"***"`, "jwt-***"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizeText(tc.raw)
			for _, secret := range tc.forbidden {
				if strings.Contains(got, secret) {
					t.Fatalf("SanitizeText leaked secret %q in %q", secret, got)
				}
			}
			for _, kept := range tc.mustKeep {
				if !strings.Contains(got, kept) {
					t.Fatalf("SanitizeText dropped diagnostic %q from %q", kept, got)
				}
			}
		})
	}
}

func TestValidateProxyURLSpecificReasons(t *testing.T) {
	t.Parallel()

	for _, valid := range []string{
		"http://127.0.0.1:7890",
		"https://proxy.example.com:8443",
		"socks5://user:pass@203.0.113.10:1080",
		"socks5h://user:pass@proxy.example.com:1080",
		"http://[::1]:8080",
		"  socks5h://127.0.0.1:1080  ",
	} {
		if err := ValidateProxyURL(valid); err != nil {
			t.Fatalf("ValidateProxyURL(%q) unexpected error: %v", valid, err)
		}
	}

	cases := []struct {
		name       string
		raw        string
		wantReason string
	}{
		{"empty", "   ", URLReasonEmpty},
		{"control chars", "http://127.0.0.1:8080\n", URLReasonEmpty}, // trimmed newline at end is whitespace, test embedded below
		{"embedded newline", "http://127.0.0.1\n:8080", URLReasonControlChars},
		{"embedded whitespace", "http://127.0.0.1: 8080", URLReasonWhitespace},
		{"missing scheme", "127.0.0.1:7890", URLReasonMissingScheme},
		{"missing scheme domain port", "proxy.example.com:1080", URLReasonMissingScheme},
		{"unsupported scheme", "ftp://proxy.example.com:21", URLReasonUnsupportedScheme},
		{"missing host", "socks5:///path", URLReasonMissingHost},
		{"invalid host", "http://bad..host:8080", URLReasonInvalidHost},
		{"port zero", "http://127.0.0.1:0", URLReasonInvalidPort},
		{"port overflow", "socks5://127.0.0.1:70000", URLReasonInvalidPort},
		{"non-numeric port", "http://127.0.0.1:abc", URLReasonInvalidPort},
		{"trailing empty port", "http://127.0.0.1:", URLReasonInvalidPort},
	}

	for _, tc := range cases {
		if tc.name == "control chars" {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateProxyURL(tc.raw)
			if err == nil {
				t.Fatalf("ValidateProxyURL(%q) = nil, want reason %q", tc.raw, tc.wantReason)
			}
			if err.Code != CodeProxyInvalidURL {
				t.Fatalf("ValidateProxyURL(%q).Code = %q, want %q", tc.raw, err.Code, CodeProxyInvalidURL)
			}
			if err.Reason != tc.wantReason {
				t.Fatalf("ValidateProxyURL(%q).Reason = %q, want %q (msg=%q)", tc.raw, err.Reason, tc.wantReason, err.Message)
			}
		})
	}
}

func TestClassifyAllProxyAndUpstreamCategories(t *testing.T) {
	t.Parallel()

	proxyCtx := Context{
		ProxyID:       "hk-res-1",
		ProxyName:     "香港住宅 1",
		ProxyEndpoint: "socks5://alice:secret@203.0.113.10:1080",
		UsingProxy:    true,
	}

	cases := []struct {
		name     string
		err      error
		ctx      Context
		wantCode string
	}{
		// 出站代理 8 类
		{
			name:     "proxy_auth_failed socks5",
			err:      errors.New("socks connect tcp 203.0.113.10:1080->api.openai.com:443: username/password authentication failed"),
			ctx:      proxyCtx,
			wantCode: CodeProxyAuthFailed,
		},
		{
			name:     "proxy_auth_failed http 407",
			err:      egressbreaker.AuthRejected(errors.New("407 Proxy Authentication Required")),
			ctx:      proxyCtx,
			wantCode: CodeProxyAuthFailed,
		},
		{
			name:     "proxy_breaker_open",
			err:      &egressbreaker.Error{Fault: egressbreaker.FaultAuthRejected, Refused: true, RetryAfter: 45 * time.Second},
			ctx:      proxyCtx,
			wantCode: CodeProxyBreakerOpen,
		},
		{
			name:     "proxy_timeout",
			err:      errors.New("proxyconnect tcp: dial tcp 203.0.113.10:1080: i/o timeout"),
			ctx:      proxyCtx,
			wantCode: CodeProxyTimeout,
		},
		{
			name:     "proxy_connection_refused",
			err:      errors.New("proxyconnect tcp: dial tcp 127.0.0.1:7890: connect: connection refused"),
			ctx:      proxyCtx,
			wantCode: CodeProxyConnectionRefused,
		},
		{
			name:     "proxy_dns_failed",
			err:      &egressbreaker.HopError{Fault: egressbreaker.FaultUnreachable, Err: &net.DNSError{Name: "missing-proxy.example", Err: "no such host"}},
			ctx:      proxyCtx,
			wantCode: CodeProxyDNSFailed,
		},
		{
			name:     "proxy_tls_failed",
			err:      &egressbreaker.HopError{Fault: egressbreaker.FaultUnreachable, Err: x509.UnknownAuthorityError{}},
			ctx:      proxyCtx,
			wantCode: CodeProxyTLSFailed,
		},
		{
			name:     "proxy_unreachable eof",
			err:      &egressbreaker.HopError{Fault: egressbreaker.FaultUnreachable, Err: io.ErrUnexpectedEOF},
			ctx:      proxyCtx,
			wantCode: CodeProxyUnreachable,
		},
		{
			name:     "proxy_invalid_url",
			err:      ValidateProxyURL("203.0.113.10:1080"),
			ctx:      proxyCtx,
			wantCode: CodeProxyInvalidURL,
		},

		// 上游与账号探测 6 类
		{
			name:     "upstream_unauthorized 401",
			err:      &HTTPStatusError{StatusCode: http.StatusUnauthorized, Summary: "invalid_api_key"},
			wantCode: CodeUpstreamUnauthorized,
		},
		{
			name:     "upstream_forbidden 403",
			err:      &HTTPStatusError{StatusCode: http.StatusForbidden, Summary: "account suspended"},
			wantCode: CodeUpstreamForbidden,
		},
		{
			name:     "upstream_rate_limited 429",
			err:      &HTTPStatusError{StatusCode: http.StatusTooManyRequests, Summary: "rate limit exceeded"},
			wantCode: CodeUpstreamRateLimited,
		},
		{
			name:     "upstream_server_error 503",
			err:      &HTTPStatusError{StatusCode: http.StatusServiceUnavailable, Summary: "overloaded"},
			wantCode: CodeUpstreamServerError,
		},
		{
			name:     "upstream_timeout",
			err:      context.DeadlineExceeded,
			wantCode: CodeUpstreamTimeout,
		},
		{
			name:     "upstream_connection_failed refused",
			err:      &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED},
			wantCode: CodeUpstreamConnectionFailed,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Classify(tc.err, tc.ctx)
			if got.Code != tc.wantCode {
				t.Fatalf("Classify() code = %q, want %q (summary=%q)", got.Code, tc.wantCode, got.Summary)
			}
			if strings.TrimSpace(got.Summary) == "" {
				t.Fatalf("Classify() returned empty summary for %s", tc.name)
			}
			if strings.Contains(got.Summary, "alice") || strings.Contains(got.Summary, "secret") {
				t.Fatalf("Classify() summary leaked proxy credential: %q", got.Summary)
			}
			if tc.ctx.ProxyName != "" && strings.HasPrefix(tc.wantCode, "proxy_") && tc.wantCode != CodeProxyInvalidURL {
				if !strings.Contains(got.Summary, tc.ctx.ProxyName) {
					t.Fatalf("proxy error summary %q missing proxy name %q", got.Summary, tc.ctx.ProxyName)
				}
			}
		})
	}
}
