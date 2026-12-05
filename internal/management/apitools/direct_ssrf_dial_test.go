package apitools

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/tlsfingerprint"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

func TestDirectAPICallTransportBlocksLoopbackAtDialTime(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	svc := NewForTenant("tenant-a", nil, nil, Dependencies{})
	targetURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}
	tr := svc.guardedAPICallTransportForURL(nil, targetURL)
	if tr == nil {
		t.Fatal("expected guarded direct transport, got nil")
	}
	req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := tr.RoundTrip(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err == nil {
		t.Fatal("expected direct transport dial guard to block loopback target")
	}
	if hits.Load() != 0 {
		t.Fatalf("loopback server received %d request(s), want 0", hits.Load())
	}
	httpTr, ok := tr.(*http.Transport)
	if !ok {
		t.Fatalf("guarded direct transport = %T, want *http.Transport", tr)
	}
	if httpTr.Proxy != nil {
		t.Fatal("guarded direct transport must set Proxy = nil instead of inheriting ProxyFromEnvironment")
	}
}

func TestGuardedTLSFingerprintTransportBlocksLoopbackAtDialTime(t *testing.T) {
	tlsfingerprint.DefaultPool().Clear()
	t.Cleanup(tlsfingerprint.DefaultPool().Clear)

	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	targetURL, err := url.Parse(srv.URL + "/v1/test")
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}

	cases := []struct {
		name string
		cfg  *config.Config
		auth *coreauth.Auth
	}{
		{
			name: "codex fingerprint",
			cfg: &config.Config{
				SDKConfig: config.SDKConfig{InsecureSkipVerify: true},
				IdentityFingerprint: config.IdentityFingerprintConfig{
					Codex: config.CodexIdentityFingerprintConfig{
						TLSFingerprint: config.TLSFingerprintConfig{Enabled: true, Profile: tlsfingerprint.ProfileChrome},
					},
				},
			},
			auth: &coreauth.Auth{ID: "codex-1", Provider: "codex"},
		},
		{
			name: "xai fingerprint",
			cfg: &config.Config{
				SDKConfig: config.SDKConfig{InsecureSkipVerify: true},
				IdentityFingerprint: config.IdentityFingerprintConfig{
					XAI: config.DefaultXAIIdentityFingerprint(),
				},
			},
			auth: &coreauth.Auth{ID: "xai-1", Provider: "xai"},
		},
		{
			name: "grok fingerprint",
			cfg: &config.Config{
				SDKConfig: config.SDKConfig{InsecureSkipVerify: true},
				IdentityFingerprint: config.IdentityFingerprintConfig{
					XAI: config.DefaultXAIIdentityFingerprint(),
				},
			},
			auth: &coreauth.Auth{ID: "grok-1", Provider: "grok"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := NewForTenant("tenant-a", tc.cfg, nil, Dependencies{})
			guardedRT := svc.guardedAPICallTransportForURL(tc.auth, targetURL)
			if _, ok := guardedRT.(*tlsfingerprint.RoundTripper); !ok {
				t.Fatalf("guarded transport = %T, want *tlsfingerprint.RoundTripper", guardedRT)
			}
			unguardedRT := svc.APICallTransportForURL(tc.auth, targetURL)
			if guardedRT == unguardedRT {
				t.Fatal("guarded and unguarded TLS fingerprint transports must not share the same pool entry")
			}

			req, err := http.NewRequest(http.MethodGet, targetURL.String(), nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			resp, err := guardedRT.RoundTrip(req)
			if resp != nil {
				_ = resp.Body.Close()
			}
			if err == nil {
				t.Fatal("expected guarded TLS fingerprint transport to block loopback at dial time")
			}
			var blockErr *apiCallURLBlockError
			if !errors.As(err, &blockErr) || blockErr.Code != "blocked_private_address" {
				t.Fatalf("err = %v, want *apiCallURLBlockError(blocked_private_address)", err)
			}
		})
	}

	if hits.Load() != 0 {
		t.Fatalf("loopback TLS server received %d request(s), want 0", hits.Load())
	}

	if _, err := tlsfingerprint.DefaultPool().Get(tlsfingerprint.PoolKey{Profile: tlsfingerprint.ProfileChrome, PublicOnly: true}, time.Second); err == nil {
		t.Fatal("Pool.Get(PublicOnly: true) without DialControl must fail closed")
	}
}
