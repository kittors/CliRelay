package executor

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identityfingerprint"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
)

// identityUpstream keeps the client identity of every request as it arrived.
// Header maps are not enough to check: what net/http adds on its own only
// shows on the wire.
type identityUpstream struct {
	server *httptest.Server
	mu     sync.Mutex
	seen   map[string]presentedIdentity
}

type presentedIdentity struct{ userAgent, originator, version, account string }

func newIdentityUpstream(t *testing.T) *identityUpstream {
	u := &identityUpstream{seen: map[string]presentedIdentity{}}
	u.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		kind := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/backend-api/codex")
		if r.Header.Get("Upgrade") != "" {
			kind = "websocket"
		}
		u.mu.Lock()
		u.seen[kind] = presentedIdentity{r.UserAgent(), r.Header.Get("Originator"), r.Header.Get("Version"), r.Header.Get("Chatgpt-Account-Id")}
		u.mu.Unlock()
		http.Error(w, `{"detail":"recorded"}`, http.StatusBadRequest)
	}))
	t.Cleanup(u.server.Close)
	return u
}

func (u *identityUpstream) take(t *testing.T, kind string) presentedIdentity {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	got, ok := u.seen[kind]
	if !ok {
		t.Fatalf("upstream saw no %q request, only %v", kind, u.seen)
	}
	delete(u.seen, kind)
	return got
}

func (u *identityUpstream) auth(id string) *cliproxyauth.Auth {
	return &cliproxyauth.Auth{
		ID: id, Provider: "codex", Status: cliproxyauth.StatusActive,
		Attributes: map[string]string{"base_url": u.server.URL + "/backend-api/codex"},
		Metadata:   map[string]any{"access_token": "token", "account_id": id + "-account"},
	}
}

func codexCallerHeaders(userAgent, originator string) http.Header {
	return http.Header{"User-Agent": {userAgent}, "Originator": {originator}}
}

const (
	macDesktopUA     = "Codex Desktop/0.180.0-alpha.5.1 (Mac OS 27.0.1; arm64) unknown (Codex Desktop; 26.1218.51550)"
	windowsDesktopUA = "Codex Desktop/0.180.0-alpha.5.1 (Windows 10.0.26300; x86_64) unknown (Codex Desktop; 26.1218.51550)"
	macExecUA        = "codex_exec/0.179.0 (Mac OS 27.2.1; arm64) unknown (codex_exec; 0.179.0)"
)

// Every way of reaching the backend has to present an account as one client:
// model requests over HTTP and over both WebSocket paths, the model list, and
// what quota checks, token refreshes and logins look up.
func TestCodexAccountPresentsOneIdentityOnEveryChannel(t *testing.T) {
	payload := []byte(`{"model":"gpt-5.4","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`)
	fingerprinted := config.IdentityFingerprintConfig{Codex: config.CodexIdentityFingerprintConfig{Enabled: true}}

	for _, tc := range []struct {
		name    string
		config  config.IdentityFingerprintConfig
		callers []http.Header
		want    presentedIdentity
	}{
		{
			name: "learned from the first caller", config: fingerprinted,
			callers: []http.Header{codexCallerHeaders(macDesktopUA, "Codex Desktop"), codexCallerHeaders(windowsDesktopUA, "Codex Desktop")},
			want:    presentedIdentity{userAgent: macDesktopUA, originator: "Codex Desktop", version: "0.180.0"},
		},
		{
			name: "learned from an older client", config: fingerprinted,
			callers: []http.Header{codexCallerHeaders("codex_exec/0.144.1 (Mac OS 26.5.2; arm64) unknown (codex_exec; 0.144.1)", "codex_exec")},
			want:    presentedIdentity{userAgent: "codex_exec/0.180.0 (Mac OS 26.5.2; arm64) unknown (codex_exec; 0.180.0)", originator: "codex_exec", version: "0.180.0"},
		},
		{
			name: "nothing learned", config: fingerprinted,
			callers: []http.Header{{"User-Agent": {"curl/8.7.1"}}},
			want:    presentedIdentity{userAgent: "codex_cli_rs/0.180.0 (Mac OS 26.3.1; arm64) iTerm.app/3.6.9", originator: "codex_cli_rs", version: "0.180.0"},
		},
		{
			name:    "fingerprint off",
			callers: []http.Header{{}},
			want:    presentedIdentity{userAgent: "codex_cli_rs/0.180.0 (Mac OS 26.3.1; arm64) iTerm.app/3.6.9", originator: "codex_cli_rs", version: "0.180.0"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			initIdentityFingerprintRuntimeDB(t)
			t.Cleanup(codexOfficialVersion("0.180.0"))
			upstream := newIdentityUpstream(t)
			auth := upstream.auth("one-identity")
			tc.want.account = "one-identity-account"
			cfg := &config.Config{IdentityFingerprint: tc.config}
			incrementalCfg := *cfg
			incrementalCfg.CodexUpstreamIncremental = config.CodexUpstreamIncrementalConfig{Mode: "on"}
			incremental := NewCodexExecutor(&incrementalCfg)
			incremental.incremental = newCodexIncrementalPool()
			t.Cleanup(incremental.incremental.closeAll)
			sockets := NewCodexWebsocketsExecutor(cfg)
			http1 := NewCodexExecutor(cfg)

			format := sdktranslator.FromString("openai-response")
			request := cliproxyexecutor.Request{Model: "gpt-5.4", Payload: payload, Format: format}
			options := cliproxyexecutor.Options{SourceFormat: format, Stream: true, OriginalRequest: payload}
			check := func(channel, kind string) {
				t.Helper()
				if got := upstream.take(t, kind); got != tc.want {
					t.Errorf("%s presented %+v\nwant %+v", channel, got, tc.want)
				}
			}
			for _, caller := range tc.callers {
				ctx := contextWithInboundHeaders(http.MethodPost, "/v1/responses", caller)
				_, _ = http1.ExecuteStream(ctx, auth, request, options)
				check("HTTP", "POST /responses")
				_, _ = incremental.ExecuteStream(ctx, auth, request, options)
				check("incremental WebSocket", "websocket")
				_, _ = sockets.ExecuteStream(ctx, auth, request, options)
				check("client WebSocket", "websocket")
				waitForIdentityLearning(t)
			}
			_, _ = requestCodexModelList(context.Background(), auth, cfg)
			check("model list", "GET /models")

			if ua, originator := codexAuthClientIdentity(cfg, auth, context.Background()); ua != tc.want.userAgent || originator != tc.want.originator {
				t.Errorf("token refresh presents %q / %q", ua, originator)
			}
			if ua, originator := usage.ResolveCodexAccountClientIdentity(cfg, auth); ua != tc.want.userAgent || originator != tc.want.originator {
				t.Errorf("quota check and login present %q / %q", ua, originator)
			}
		})
	}
}

// waitForIdentityLearning waits until what the last request taught is stored.
func waitForIdentityLearning(t *testing.T) {
	t.Helper()
	eventually(t, 5*time.Second, func() bool {
		runtimeIdentityFingerprintAsync.Lock()
		persisting := len(runtimeIdentityFingerprintAsync.persists)
		runtimeIdentityFingerprintAsync.Unlock()
		codexIdentityFingerprintSelectionCache.Lock()
		defer codexIdentityFingerprintSelectionCache.Unlock()
		return persisting == 0 && len(codexIdentityFingerprintSelectionCache.refreshing) == 0
	})
}

// After a restart the first requests, whoever sends them, already carry the
// identity stored for the account.
func TestCodexAccountKeepsItsIdentityAcrossARestart(t *testing.T) {
	initIdentityFingerprintRuntimeDB(t)
	t.Cleanup(codexOfficialVersion("0.180.0"))
	cfg := &config.Config{IdentityFingerprint: config.IdentityFingerprintConfig{Codex: config.CodexIdentityFingerprintConfig{Enabled: true}}}
	auth := &cliproxyauth.Auth{ID: "restart", Provider: "codex", Metadata: map[string]any{"access_token": "token", "account_id": "restart-account"}}
	accountKey := authSubjectKey(t, auth)
	for ua, originator := range map[string]string{macDesktopUA: "Codex Desktop", macExecUA: "codex_exec"} {
		if _, _, err := usage.ObserveIdentityFingerprint(identityfingerprint.LearnInput{
			Provider: identityfingerprint.ProviderCodex, AccountKey: accountKey, Headers: codexCallerHeaders(ua, originator), ObservedAt: time.Now().UTC(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := usage.SaveIdentityFingerprintAccountPolicy(identityfingerprint.AccountPolicy{
		Provider: identityfingerprint.ProviderCodex, AccountKey: accountKey,
		Strategy: identityfingerprint.AccountStrategyActiveProfile, ActiveProfileKey: identityfingerprint.ProfileKeyCodexDesktop,
	}, 0); err != nil {
		t.Fatal(err)
	}
	waitForIdentityLearning(t)
	resetIdentityFingerprintRuntimeStateForTest()

	var wg sync.WaitGroup
	for _, caller := range []http.Header{
		codexCallerHeaders(macExecUA, "codex_exec"),
		codexCallerHeaders(windowsDesktopUA, "Codex Desktop"),
		codexCallerHeaders("codex_vscode/0.181.0 (Ubuntu 24.4.0; x86_64) xterm-256color (VS Code; 26.1220.1)", "codex_vscode"),
		{},
	} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "https://chatgpt.com/backend-api/codex/responses", nil)
			applyCodexHeaders(req.WithContext(contextWithInboundHeaders(http.MethodPost, "/v1/responses", caller)), cfg, auth, "token", false)
			if got := req.Header.Get("User-Agent"); got != macDesktopUA {
				t.Errorf("caller %q: User-Agent = %q, want the stored %q", caller.Get("User-Agent"), got, macDesktopUA)
			}
		}()
	}
	wg.Wait()
	waitForIdentityLearning(t)
}
