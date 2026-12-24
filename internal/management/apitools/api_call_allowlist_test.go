package apitools

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

func captureLogrus(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prevOut := log.StandardLogger().Out
	prevFormatter := log.StandardLogger().Formatter
	prevLevel := log.StandardLogger().Level
	log.SetOutput(&buf)
	log.SetFormatter(&log.TextFormatter{DisableColors: true, DisableTimestamp: true})
	log.SetLevel(log.DebugLevel)
	t.Cleanup(func() {
		log.SetOutput(prevOut)
		log.SetFormatter(prevFormatter)
		log.SetLevel(prevLevel)
	})
	return &buf
}

func startLocalTestServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, string, string) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse httptest url: %v", err)
	}
	return srv, u.Hostname(), u.Port()
}

func canceledContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func TestAPICallAllowlistPolicies(t *testing.T) {
	t.Run("default empty keeps intranet blocked", func(t *testing.T) {
		t.Setenv("CLIRELAY_API_CALL_ALLOW", "")
		_, host, port := startLocalTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		svc := NewForTenant(identity.SystemTenantID, &config.Config{}, nil, Dependencies{})
		status, payload := svc.APICall(context.Background(), APICallRequest{
			Method: http.MethodGet,
			URL:    fmt.Sprintf("http://%s:%s/v1/models", host, port),
		})
		if status != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; payload=%#v", status, payload)
		}
		if errPayload, ok := payload.(APIErrorPayload); !ok || errPayload.Error.Code != "blocked_private_address" {
			t.Fatalf("payload = %#v, want blocked_private_address", payload)
		}
	})

	t.Run("exact loopback IP allows system tenant and logs WARN without secrets", func(t *testing.T) {
		logs := captureLogrus(t)
		_, host, port := startLocalTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"local-model"}]}`))
		})
		t.Setenv("CLIRELAY_API_CALL_ALLOW", host)

		svc := NewForTenant(identity.SystemTenantID, &config.Config{}, nil, Dependencies{})
		const secretHeader = "Bearer super-secret-allowlist-token"
		const secretQuery = "token=query-secret-value"
		status, payload := svc.APICall(context.Background(), APICallRequest{
			Method: http.MethodGet,
			URL:    fmt.Sprintf("http://%s:%s/v1/models?%s", host, port, secretQuery),
			Header: map[string]string{"Authorization": secretHeader, "X-Api-Key": "sk-secret-header-123"},
		})
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200; payload=%#v", status, payload)
		}
		resp, ok := payload.(APICallResponse)
		if !ok || resp.StatusCode != http.StatusOK || !strings.Contains(resp.Body, "local-model") {
			t.Fatalf("unexpected response: %#v", payload)
		}
		out := logs.String()
		if !strings.Contains(out, "level=warning") || !strings.Contains(out, host) {
			t.Fatalf("expected WARN audit log mentioning %s, got: %s", host, out)
		}
		for _, leaked := range []string{secretHeader, "super-secret-allowlist-token", "sk-secret-header-123", "query-secret-value"} {
			if strings.Contains(out, leaked) {
				t.Fatalf("WARN log leaked sensitive value %q: %s", leaked, out)
			}
		}
	})

	t.Run("exact IPv6 loopback literal allows system tenant", func(t *testing.T) {
		logs := captureLogrus(t)
		t.Setenv("CLIRELAY_API_CALL_ALLOW", "[::1]")
		svc := NewForTenant(identity.SystemTenantID, &config.Config{}, nil, Dependencies{})

		ln, err := net.Listen("tcp6", "[::1]:0")
		if err != nil {
			// Verify SSRF validation and WARN logging without skipping on IPv4-only hosts.
			status, payload := svc.APICall(canceledContext(), APICallRequest{
				Method: http.MethodGet,
				URL:    "http://[::1]:1/v1/models",
			})
			if status == http.StatusBadRequest {
				t.Fatalf("expected exact IPv6 loopback literal to pass allow-list check, got 400: %#v", payload)
			}
			out := logs.String()
			if !strings.Contains(out, "level=warning") || !strings.Contains(out, "::1") {
				t.Fatalf("expected WARN log for exact IPv6 loopback allow, got: %s", out)
			}
			return
		}
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":"ipv6"}`))
		}))
		srv.Listener = ln
		srv.Start()
		t.Cleanup(srv.Close)

		u, _ := url.Parse(srv.URL)
		status, payload := svc.APICall(context.Background(), APICallRequest{
			Method: http.MethodGet,
			URL:    fmt.Sprintf("http://[::1]:%s/v1/models", u.Port()),
		})
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200; payload=%#v", status, payload)
		}
		out := logs.String()
		if !strings.Contains(out, "level=warning") || !strings.Contains(out, "::1") {
			t.Fatalf("expected WARN log for exact IPv6 loopback allow, got: %s", out)
		}
	})

	t.Run("non-system tenant cannot use allowlist", func(t *testing.T) {
		var hits atomic.Int32
		_, host, port := startLocalTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusOK)
		})
		t.Setenv("CLIRELAY_API_CALL_ALLOW", host)

		svc := NewForTenant("00000000-0000-0000-0000-000000000099", &config.Config{}, nil, Dependencies{})
		status, payload := svc.APICall(context.Background(), APICallRequest{
			Method: http.MethodGet,
			URL:    fmt.Sprintf("http://%s:%s/v1/models", host, port),
		})
		if status != http.StatusBadRequest {
			t.Fatalf("non-system tenant status = %d, want 400; payload=%#v", status, payload)
		}
		if hits.Load() != 0 {
			t.Fatalf("non-system tenant reached server %d times, want 0", hits.Load())
		}
	})

	t.Run("broad and /32 CIDRs do not allow loopback or cloud metadata IPs", func(t *testing.T) {
		t.Setenv("CLIRELAY_API_CALL_ALLOW", "0.0.0.0/0,::/0,127.0.0.0/8,127.0.0.1/32,::1/128,169.254.0.0/16,169.254.169.254/32,100.64.0.0/10,100.100.100.200/32,fc00::/7,fd00:ec2::254/128")
		svc := NewForTenant(identity.SystemTenantID, &config.Config{}, nil, Dependencies{})

		for _, rawURL := range []string{
			"http://0.0.0.0:1/admin",
			"http://127.0.0.1:1/admin",
			"http://[::1]:1/admin",
			"http://169.254.169.254/latest/meta-data/",
			"http://169.254.170.2/v2/credentials",
			"http://100.100.100.200/latest/meta-data/",
			"http://[fd00:ec2::254]/latest/meta-data/",
			"http://[fd00:ec2::23]/v1/credentials",
			"http://[fd20:ce::254]/computeMetadata/v1/",
			"http://[fd00:c1::a9fe:a9fe]/opc/v2/instance/",
			"http://[fd00:a9fe:a9fe::1]/v1/token",
			"http://[fd00:42::42]/",
			"http://[64:ff9b::a9fe:a9fe]/latest/meta-data/",
			"http://[64:ff9b::7f00:1]/admin",
			"http://[64:ff9b:1::a9fe:a9fe]/latest/meta-data/",
			"http://[::ffff:0:a9fe:a9fe]/latest/meta-data/",
		} {
			status, payload := svc.APICall(context.Background(), APICallRequest{
				Method: http.MethodGet,
				URL:    rawURL,
			})
			if status != http.StatusBadRequest {
				t.Fatalf("%s: status = %d, want 400; payload=%#v", rawURL, status, payload)
			}
			if errPayload, ok := payload.(APIErrorPayload); !ok || errPayload.Error.Code != "blocked_private_address" {
				t.Fatalf("%s: payload = %#v, want blocked_private_address", rawURL, payload)
			}
		}
	})

	t.Run("exact metadata IP literal passes SSRF check and logs WARN", func(t *testing.T) {
		logs := captureLogrus(t)
		t.Setenv("CLIRELAY_API_CALL_ALLOW", "169.254.169.254")
		svc := NewForTenant(identity.SystemTenantID, &config.Config{}, nil, Dependencies{})
		// Use an already-canceled context so no packet is sent to the link-local address.
		status, payload := svc.APICall(canceledContext(), APICallRequest{
			Method: http.MethodGet,
			URL:    "http://169.254.169.254/latest/meta-data/",
		})
		if status == http.StatusBadRequest {
			t.Fatalf("expected exact metadata IP to pass allow-list check, got 400: %#v", payload)
		}
		out := logs.String()
		if !strings.Contains(out, "level=warning") || !strings.Contains(out, "169.254.169.254") {
			t.Fatalf("expected WARN log for exact metadata IP allow, got: %s", out)
		}
	})

	t.Run("CIDR allows private non-loopback non-metadata address after DNS resolution", func(t *testing.T) {
		t.Setenv("CLIRELAY_API_CALL_ALLOW", "10.20.0.0/16,198.18.0.0/15")
		withMockAPICallLookup(t, func(_ context.Context, host string) ([]netip.Addr, error) {
			switch host {
			case "ollama.internal.example":
				return []netip.Addr{netip.MustParseAddr("10.20.3.4")}, nil
			case "fakeip.example":
				return []netip.Addr{netip.MustParseAddr("198.18.0.42")}, nil
			case "mixed.example":
				return []netip.Addr{netip.MustParseAddr("10.20.3.4"), netip.MustParseAddr("10.21.0.1")}, nil
			case "outside.example":
				return []netip.Addr{netip.MustParseAddr("10.21.0.1")}, nil
			case "meta.example":
				return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
			default:
				return nil, &net.DNSError{Err: "no such host", Name: host}
			}
		})

		svc := NewForTenant(identity.SystemTenantID, &config.Config{}, nil, Dependencies{})
		for _, tc := range []struct {
			rawURL    string
			wantBlock bool
		}{
			{"http://ollama.internal.example/v1/models", false},
			{"http://fakeip.example/v1/models", false},
			{"http://mixed.example/v1/models", true},
			{"http://outside.example/v1/models", true},
			{"http://meta.example/latest/meta-data", true},
		} {
			// Canceled context prevents dialing unroutable test IPs once SSRF check passes.
			status, payload := svc.APICall(canceledContext(), APICallRequest{
				Method: http.MethodGet,
				URL:    tc.rawURL,
			})
			if tc.wantBlock {
				if status != http.StatusBadRequest {
					t.Fatalf("%s: status = %d, want 400; payload=%#v", tc.rawURL, status, payload)
				}
				if errPayload, ok := payload.(APIErrorPayload); !ok || errPayload.Error.Code != "blocked_private_address" {
					t.Fatalf("%s: payload = %#v, want blocked_private_address", tc.rawURL, payload)
				}
			} else if status == http.StatusBadRequest {
				t.Fatalf("%s: expected allow-list to pass SSRF check, got 400: %#v", tc.rawURL, payload)
			}
		}
	})

	t.Run("hostname match happens before DNS and pins resolved IP against DNS rebinding", func(t *testing.T) {
		var hits atomic.Int32
		_, host, port := startLocalTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"pinned":true,"host":"` + r.Host + `"}`))
		})
		// Hostname llm.internal matches before DNS; literal loopback host is also listed so loopback IP is explicitly allowed.
		t.Setenv("CLIRELAY_API_CALL_ALLOW", "llm.internal,"+host)

		var lookups atomic.Int32
		withMockAPICallLookup(t, func(_ context.Context, name string) ([]netip.Addr, error) {
			if name != "llm.internal" {
				return nil, &net.DNSError{Err: "unexpected host", Name: name}
			}
			n := lookups.Add(1)
			if n == 1 {
				return []netip.Addr{netip.MustParseAddr(host)}, nil
			}
			// Simulate DNS rebinding on any second lookup to an unallowed private address.
			return []netip.Addr{netip.MustParseAddr("10.250.250.250")}, nil
		})

		svc := NewForTenant(identity.SystemTenantID, &config.Config{}, nil, Dependencies{})
		status, payload := svc.APICall(context.Background(), APICallRequest{
			Method: http.MethodGet,
			URL:    fmt.Sprintf("http://llm.internal:%s/v1/models", port),
		})
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200; payload=%#v", status, payload)
		}
		if lookups.Load() != 1 {
			t.Fatalf("DNS lookup count = %d, want 1 (must pin resolved IP)", lookups.Load())
		}
		if hits.Load() != 1 {
			t.Fatalf("server hits = %d, want 1", hits.Load())
		}
	})

	t.Run("hostname allowlist still refuses unallowed loopback or metadata resolution", func(t *testing.T) {
		t.Setenv("CLIRELAY_API_CALL_ALLOW", "sneaky.internal")
		for _, ip := range []string{"169.254.169.254", "fd20:ce::254", "64:ff9b::a9fe:a9fe"} {
			withMockAPICallLookup(t, func(_ context.Context, _ string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr(ip)}, nil
			})
			svc := NewForTenant(identity.SystemTenantID, &config.Config{}, nil, Dependencies{})
			status, payload := svc.APICall(context.Background(), APICallRequest{
				Method: http.MethodGet,
				URL:    "http://sneaky.internal/latest/meta-data/",
			})
			if status != http.StatusBadRequest {
				t.Fatalf("ip %s: status = %d, want 400; payload=%#v", ip, status, payload)
			}
			if errPayload, ok := payload.(APIErrorPayload); !ok || errPayload.Error.Code != "blocked_private_address" {
				t.Fatalf("ip %s: payload = %#v, want blocked_private_address", ip, payload)
			}
		}
	})

	t.Run("exact GCP IPv6 metadata IP literal passes SSRF check and logs WARN", func(t *testing.T) {
		logs := captureLogrus(t)
		t.Setenv(APICallAllowEnvVar, "fd20:ce::254")
		svc := NewForTenant(identity.SystemTenantID, &config.Config{}, nil, Dependencies{})
		status, payload := svc.APICall(canceledContext(), APICallRequest{
			Method: http.MethodGet,
			URL:    "http://[fd20:ce::254]/computeMetadata/v1/",
		})
		if status == http.StatusBadRequest {
			t.Fatalf("expected exact fd20:ce::254 literal to pass allow-list check, got 400: %#v", payload)
		}
		out := logs.String()
		if !strings.Contains(out, "level=warning") || !strings.Contains(out, "fd20:ce::254") {
			t.Fatalf("expected WARN log for exact fd20:ce::254 allow, got: %s", out)
		}
	})

	t.Run("redirect to unallowed intranet target is still blocked", func(t *testing.T) {
		var targetHits atomic.Int32
		_, _, unallowedPort := startLocalTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
			targetHits.Add(1)
			w.WriteHeader(http.StatusOK)
		})
		_, allowedHost, allowedPort := startLocalTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, fmt.Sprintf("http://10.99.88.77:%s/secret", unallowedPort), http.StatusFound)
		})
		t.Setenv("CLIRELAY_API_CALL_ALLOW", allowedHost)

		svc := NewForTenant(identity.SystemTenantID, &config.Config{}, nil, Dependencies{})
		status, payload := svc.APICall(context.Background(), APICallRequest{
			Method: http.MethodGet,
			URL:    fmt.Sprintf("http://%s:%s/start", allowedHost, allowedPort),
		})
		if status != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; payload=%#v", status, payload)
		}
		if errPayload, ok := payload.(APIErrorPayload); !ok || errPayload.Error.Code != "blocked_redirect_target" {
			t.Fatalf("payload = %#v, want blocked_redirect_target", payload)
		}
		if targetHits.Load() != 0 {
			t.Fatalf("unallowed target received %d hits, want 0", targetHits.Load())
		}
	})

	t.Run("invalid entries are logged and ignored without widening access", func(t *testing.T) {
		logs := captureLogrus(t)
		_, host, port := startLocalTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		t.Setenv("CLIRELAY_API_CALL_ALLOW", "bad/cidr,http://10.0.0.1,*.internal,127.1,10.0.0.1:8080,fe80::1%en0")

		svc := NewForTenant(identity.SystemTenantID, &config.Config{}, nil, Dependencies{})
		status, payload := svc.APICall(context.Background(), APICallRequest{
			Method: http.MethodGet,
			URL:    fmt.Sprintf("http://%s:%s/v1/models", host, port),
		})
		if status != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; payload=%#v", status, payload)
		}
		out := logs.String()
		for _, bad := range []string{"bad/cidr", "http://10.0.0.1", "*.internal", "127.1", "10.0.0.1:8080", "fe80::1%en0"} {
			if !strings.Contains(out, bad) {
				t.Fatalf("expected invalid entry %q to be reported in logs, got: %s", bad, out)
			}
		}
	})

	t.Run("redirect to another allowed host pins new target and warns", func(t *testing.T) {
		logs := captureLogrus(t)
		_, destHost, destPort := startLocalTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":"redirected"}`))
		})
		_, srcHost, srcPort := startLocalTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, fmt.Sprintf("http://dest.internal:%s/final", destPort), http.StatusFound)
		})
		t.Setenv("CLIRELAY_API_CALL_ALLOW", "src.internal,dest.internal,"+srcHost+","+destHost)

		withMockAPICallLookup(t, func(_ context.Context, name string) ([]netip.Addr, error) {
			switch name {
			case "src.internal":
				return []netip.Addr{netip.MustParseAddr(srcHost)}, nil
			case "dest.internal":
				return []netip.Addr{netip.MustParseAddr(destHost)}, nil
			default:
				return nil, &net.DNSError{Err: "unexpected host", Name: name}
			}
		})

		svc := NewForTenant(identity.SystemTenantID, &config.Config{}, nil, Dependencies{})
		status, payload := svc.APICall(context.Background(), APICallRequest{
			Method: http.MethodGet,
			URL:    fmt.Sprintf("http://src.internal:%s/start", srcPort),
		})
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200; payload=%#v", status, payload)
		}
		if resp, ok := payload.(APICallResponse); !ok || !strings.Contains(resp.Body, "redirected") {
			t.Fatalf("unexpected response: %#v", payload)
		}
		out := logs.String()
		if !strings.Contains(out, "dest.internal") || !strings.Contains(out, "redirect=true") {
			t.Fatalf("expected redirect WARN log for dest.internal, got: %s", out)
		}
	})

	t.Run("explicit proxy still logs WARN when matching allowlist hostname", func(t *testing.T) {
		logs := captureLogrus(t)
		t.Setenv("CLIRELAY_API_CALL_ALLOW", "ollama.internal")
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"proxied-local"}]}`))
		}))
		t.Cleanup(proxy.Close)

		auth := &coreauth.Auth{
			ID:       "local-proxied.json",
			Provider: "openai",
			ProxyURL: proxy.URL,
		}
		idx := auth.EnsureIndex()
		manager := coreauth.NewManager(nil, nil, nil)
		if _, err := manager.Register(context.Background(), auth); err != nil {
			t.Fatalf("register auth: %v", err)
		}

		svc := NewForTenant(identity.SystemTenantID, &config.Config{}, manager, Dependencies{})
		status, payload := svc.APICall(context.Background(), APICallRequest{
			AuthIndexSnake: &idx,
			Method:         http.MethodGet,
			URL:            "http://ollama.internal/v1/models",
			Header:         map[string]string{"X-Api-Key": "proxy-secret-do-not-log"},
		})
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200; payload=%#v", status, payload)
		}
		out := logs.String()
		if !strings.Contains(out, "level=warning") || !strings.Contains(out, "ollama.internal") {
			t.Fatalf("expected WARN log for proxied allowlist hostname, got: %s", out)
		}
		if strings.Contains(out, "proxy-secret-do-not-log") {
			t.Fatalf("WARN log leaked secret header: %s", out)
		}
	})

	t.Run("CIDR rule resolves .internal and .local hosts while still blocking metadata and localhost", func(t *testing.T) {
		logs := captureLogrus(t)
		t.Setenv(APICallAllowEnvVar, "10.20.0.0/16,169.254.0.0/16,127.0.0.0/8")
		withMockAPICallLookup(t, func(_ context.Context, host string) ([]netip.Addr, error) {
			switch host {
			case "ollama.internal":
				return []netip.Addr{netip.MustParseAddr("10.20.3.4")}, nil
			case "vllm.local":
				return []netip.Addr{netip.MustParseAddr("10.20.3.5")}, nil
			case "outside.internal":
				return []netip.Addr{netip.MustParseAddr("10.99.0.1")}, nil
			case "imds.internal":
				return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
			case "loopback.local":
				return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
			case "metadata.google.internal", "localhost":
				t.Errorf("host %q must be blocked before DNS lookup", host)
				return []netip.Addr{netip.MustParseAddr("10.20.3.6")}, nil
			default:
				return nil, &net.DNSError{Err: "unexpected host", Name: host}
			}
		})

		svc := NewForTenant(identity.SystemTenantID, &config.Config{}, nil, Dependencies{})
		for _, tc := range []struct {
			rawURL    string
			wantBlock bool
		}{
			{"http://ollama.internal/v1/models", false},
			{"http://vllm.local/v1/models", false},
			{"http://outside.internal/v1/models", true},
			{"http://imds.internal/latest/meta-data/", true},
			{"http://loopback.local/v1/models", true},
			{"http://metadata.google.internal/computeMetadata/v1/", true},
			{"http://localhost/v1/models", true},
		} {
			status, payload := svc.APICall(canceledContext(), APICallRequest{
				Method: http.MethodGet,
				URL:    tc.rawURL,
			})
			if tc.wantBlock {
				if status != http.StatusBadRequest {
					t.Fatalf("%s: status = %d, want 400; payload=%#v", tc.rawURL, status, payload)
				}
				if errPayload, ok := payload.(APIErrorPayload); !ok || errPayload.Error.Code != "blocked_private_address" {
					t.Fatalf("%s: payload = %#v, want blocked_private_address", tc.rawURL, payload)
				}
			} else if status == http.StatusBadRequest {
				t.Fatalf("%s: expected CIDR allow-list to pass SSRF check, got 400: %#v", tc.rawURL, payload)
			}
		}
		out := logs.String()
		if !strings.Contains(out, "level=warning") || !strings.Contains(out, "ollama.internal") || !strings.Contains(out, "10.20.0.0/16") {
			t.Fatalf("expected WARN log mentioning ollama.internal and 10.20.0.0/16, got: %s", out)
		}
	})
}

func TestLogAPICallAllowlistStartupAndParserEdges(t *testing.T) {
	t.Run("startup logs disabled summary when empty", func(t *testing.T) {
		logs := captureLogrus(t)
		t.Setenv(APICallAllowEnvVar, "   ")
		LogAPICallAllowlistStartup()
		out := logs.String()
		if !strings.Contains(out, "enabled=false") || !strings.Contains(out, APICallAllowEnvVar) {
			t.Fatalf("unexpected startup log for empty allow-list: %s", out)
		}
	})

	t.Run("startup logs counts and invalid entries", func(t *testing.T) {
		logs := captureLogrus(t)
		t.Setenv(APICallAllowEnvVar, "Ollama.INTERNAL.,10.20.0.0/16,[::1],::ffff:192.168.1.5,bad/cidr,*.wild,10.0.0.1:8080,127.1,http://10.0.0.1,fe80::1%en0")
		LogAPICallAllowlistStartup()
		out := logs.String()
		for _, want := range []string{"enabled=true", "hostnames=1", "ips=2", "cidrs=1", "ignored=6", "system_tenant_only", "bad/cidr", "*.wild", "10.0.0.1:8080", "127.1", "http://10.0.0.1", "fe80::1%en0"} {
			if !strings.Contains(out, want) {
				t.Fatalf("expected startup log to contain %q, got: %s", want, out)
			}
		}
	})

	t.Run("table-driven valid and invalid entry parsing", func(t *testing.T) {
		cases := []struct {
			entry       string
			wantHosts   int
			wantIPs     int
			wantCIDRs   int
			wantInvalid int
		}{
			{"ollama", 1, 0, 0, 0},
			{"LLM.Internal.", 1, 0, 0, 0},
			{"10.20.30.40", 0, 1, 0, 0},
			{"[::1]", 0, 1, 0, 0},
			{"::ffff:10.0.0.9", 0, 1, 0, 0},
			{"10.20.0.0/16", 0, 0, 1, 0},
			{"::ffff:10.20.0.0/112", 0, 0, 1, 0},
			{"::ffff:10.20.0.0/80", 0, 0, 0, 1},
			{"bad/cidr", 0, 0, 0, 1},
			{"*.internal", 0, 0, 0, 1},
			{"-bad.internal", 0, 0, 0, 1},
			{"bad-.internal", 0, 0, 0, 1},
			{"127.1", 0, 0, 0, 1},
			{"2130706433", 0, 0, 0, 1},
			{"0x7f000001", 0, 0, 0, 1},
			{"0177.0.0.1", 0, 0, 0, 1},
			{"10.0.0.1:8080", 0, 0, 0, 1},
			{"https://ollama.internal", 0, 0, 0, 1},
			{"ollama.internal/v1", 0, 0, 0, 1},
			{"fe80::1%en0", 0, 0, 0, 1},
			{"[fe80::1%en0]", 0, 0, 0, 1},
			{"[not-ipv6]", 0, 0, 0, 1},
		}
		for _, tc := range cases {
			parsed := parseAPICallAllowlist(tc.entry)
			if len(parsed.hosts) != tc.wantHosts || len(parsed.ips) != tc.wantIPs || len(parsed.cidrs) != tc.wantCIDRs || len(parsed.invalid) != tc.wantInvalid {
				t.Errorf("parseAPICallAllowlist(%q) = hosts:%d ips:%d cidrs:%d invalid:%d; want %d/%d/%d/%d",
					tc.entry, len(parsed.hosts), len(parsed.ips), len(parsed.cidrs), len(parsed.invalid),
					tc.wantHosts, tc.wantIPs, tc.wantCIDRs, tc.wantInvalid)
			}
		}
	})

	t.Run("valid entry alongside invalid entry still works without widening access", func(t *testing.T) {
		logs := captureLogrus(t)
		_, host, port := startLocalTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		t.Setenv(APICallAllowEnvVar, "bad/cidr,"+host)
		svc := NewForTenant(identity.SystemTenantID, &config.Config{}, nil, Dependencies{})
		status, payload := svc.APICall(context.Background(), APICallRequest{
			Method: http.MethodGet,
			URL:    fmt.Sprintf("http://%s:%s/v1/models", host, port),
		})
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200; payload=%#v", status, payload)
		}
		if !strings.Contains(logs.String(), "bad/cidr") {
			t.Fatalf("expected invalid entry warning, got: %s", logs.String())
		}
	})

	t.Run("hostname matching allowlist still blocks unallowed loopback resolution", func(t *testing.T) {
		t.Setenv(APICallAllowEnvVar, "local.internal")
		withMockAPICallLookup(t, func(_ context.Context, _ string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		})
		svc := NewForTenant(identity.SystemTenantID, &config.Config{}, nil, Dependencies{})
		status, payload := svc.APICall(context.Background(), APICallRequest{
			Method: http.MethodGet,
			URL:    "http://local.internal/v1/models",
		})
		if status != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; payload=%#v", status, payload)
		}
		if errPayload, ok := payload.(APIErrorPayload); !ok || errPayload.Error.Code != "blocked_private_address" {
			t.Fatalf("payload = %#v, want blocked_private_address", payload)
		}
	})
}
