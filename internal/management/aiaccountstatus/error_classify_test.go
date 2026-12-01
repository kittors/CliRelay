package aiaccountstatus

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/errclassify"
	managementapitools "github.com/router-for-me/CLIProxyAPI/v6/internal/management/apitools"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/egressbreaker"
)

func TestClassifyProbeErrorCoversAllCategoriesAndPersistsActionableStatus(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "usage.db")
	if err := usage.InitDB(dbPath, config.RequestLogStorageConfig{}, time.UTC); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() {
		usage.CloseDB()
		_ = os.Remove(dbPath)
	})

	cfg := &config.Config{
		ProxyPool: []config.ProxyPoolEntry{
			{
				ID:      "hk-res-1",
				Name:    "香港住宅节点",
				URL:     "socks5://alice:superSecretPass99@203.0.113.10:1080",
				Enabled: true,
			},
		},
	}
	authWithProxy := &coreauth.Auth{
		ID:       "codex-proxy.json",
		Provider: "codex",
		FileName: "codex-proxy.json",
		ProxyID:  "hk-res-1",
		Metadata: map[string]any{"account_id": "acct-proxy-1"},
	}
	authDirect := &coreauth.Auth{
		ID:       "codex-direct.json",
		Provider: "codex",
		FileName: "codex-direct.json",
		Metadata: map[string]any{"account_id": "acct-direct-1"},
	}

	svc := managementapitools.NewForTenant("tenant-1", cfg, nil, managementapitools.Dependencies{})

	cases := []struct {
		name      string
		auth      *coreauth.Auth
		err       error
		wantCode  string
		wantProxy bool
	}{
		{
			name:      "proxy_auth_failed",
			auth:      authWithProxy,
			err:       errors.New("socks connect tcp 203.0.113.10:1080->chatgpt.com:443: username/password authentication failed (socks5://alice:superSecretPass99@203.0.113.10:1080)"),
			wantCode:  errclassify.CodeProxyAuthFailed,
			wantProxy: true,
		},
		{
			name:      "proxy_breaker_open",
			auth:      authWithProxy,
			err:       &egressbreaker.Error{Fault: egressbreaker.FaultAuthRejected, Refused: true, RetryAfter: 30 * time.Second},
			wantCode:  errclassify.CodeProxyBreakerOpen,
			wantProxy: true,
		},
		{
			name:      "proxy_timeout",
			auth:      authWithProxy,
			err:       &egressbreaker.HopError{Fault: egressbreaker.FaultUnreachable, Err: context.DeadlineExceeded},
			wantCode:  errclassify.CodeProxyTimeout,
			wantProxy: true,
		},
		{
			name:      "proxy_connection_refused",
			auth:      authWithProxy,
			err:       &egressbreaker.HopError{Fault: egressbreaker.FaultUnreachable, Err: syscall.ECONNREFUSED},
			wantCode:  errclassify.CodeProxyConnectionRefused,
			wantProxy: true,
		},
		{
			name:      "proxy_dns_failed",
			auth:      authWithProxy,
			err:       &egressbreaker.HopError{Fault: egressbreaker.FaultUnreachable, Err: &net.DNSError{Name: "bad-proxy.invalid", Err: "no such host"}},
			wantCode:  errclassify.CodeProxyDNSFailed,
			wantProxy: true,
		},
		{
			name:      "proxy_tls_failed",
			auth:      authWithProxy,
			err:       &egressbreaker.HopError{Fault: egressbreaker.FaultUnreachable, Err: x509.UnknownAuthorityError{}},
			wantCode:  errclassify.CodeProxyTLSFailed,
			wantProxy: true,
		},
		{
			name:      "proxy_unreachable",
			auth:      authWithProxy,
			err:       &egressbreaker.HopError{Fault: egressbreaker.FaultUnreachable, Err: io.ErrUnexpectedEOF},
			wantCode:  errclassify.CodeProxyUnreachable,
			wantProxy: true,
		},
		{
			name:      "proxy_invalid_url",
			auth:      authWithProxy,
			err:       errclassify.ValidateProxyURL("203.0.113.10:1080"),
			wantCode:  errclassify.CodeProxyInvalidURL,
			wantProxy: false,
		},
		{
			name:     "upstream_unauthorized",
			auth:     authDirect,
			err:      &errclassify.HTTPStatusError{StatusCode: http.StatusUnauthorized},
			wantCode: errclassify.CodeUpstreamUnauthorized,
		},
		{
			name:     "upstream_forbidden",
			auth:     authDirect,
			err:      &errclassify.HTTPStatusError{StatusCode: http.StatusForbidden},
			wantCode: errclassify.CodeUpstreamForbidden,
		},
		{
			name:     "upstream_rate_limited",
			auth:     authDirect,
			err:      &errclassify.HTTPStatusError{StatusCode: http.StatusTooManyRequests},
			wantCode: errclassify.CodeUpstreamRateLimited,
		},
		{
			name:     "upstream_server_error",
			auth:     authDirect,
			err:      &errclassify.HTTPStatusError{StatusCode: http.StatusBadGateway},
			wantCode: errclassify.CodeUpstreamServerError,
		},
		{
			name:     "upstream_timeout",
			auth:     authDirect,
			err:      context.DeadlineExceeded,
			wantCode: errclassify.CodeUpstreamTimeout,
		},
		{
			name:     "upstream_connection_failed",
			auth:     authDirect,
			err:      &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED},
			wantCode: errclassify.CodeUpstreamConnectionFailed,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			classified := classifyProbeError(svc, cfg, tc.auth, tc.err)
			if classified.Code != tc.wantCode {
				t.Fatalf("code = %q, want %q (summary=%q)", classified.Code, tc.wantCode, classified.Summary)
			}
			if classified.Summary == "" || classified.Summary == "upstream status probe failed" || classified.Summary == "upstream probe failed" {
				t.Fatalf("unexpected generic summary: %q", classified.Summary)
			}
			if strings.Contains(classified.Summary, "alice") || strings.Contains(classified.Summary, "superSecretPass99") {
				t.Fatalf("summary leaked proxy credentials: %q", classified.Summary)
			}
			if tc.wantProxy && !strings.Contains(classified.Summary, "香港住宅节点") {
				t.Fatalf("proxy summary %q missing proxy name", classified.Summary)
			}

			subjectID := "sub-" + tc.name
			checked := time.Now().UTC()
			if err := usage.UpdateAIAccountSubjectProbeFailure(subjectID, "codex", classified.Code, classified.Summary, checked); err != nil {
				t.Fatalf("UpdateAIAccountSubjectProbeFailure: %v", err)
			}
			rows, err := usage.ListAIAccountSubjectStatus([]string{subjectID})
			if err != nil || len(rows) != 1 {
				t.Fatalf("ListAIAccountSubjectStatus: err=%v len=%d", err, len(rows))
			}
			if rows[0].ErrorCode != tc.wantCode {
				t.Fatalf("persisted error_code = %q, want %q", rows[0].ErrorCode, tc.wantCode)
			}
			if rows[0].ErrorSummary != classified.Summary {
				t.Fatalf("persisted error_summary = %q, want %q", rows[0].ErrorSummary, classified.Summary)
			}
		})
	}
}
