package executor

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	xaiauth "github.com/router-for-me/CLIProxyAPI/v6/internal/auth/xai"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/grokclientver"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
)

type settingsRoundTripper struct {
	status int
	body   string
	seen   []*http.Request
}

func (rt *settingsRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.seen = append(rt.seen, req)
	return &http.Response{StatusCode: rt.status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(rt.body)), Request: req}, nil
}

// The settings are read the way the Grok CLI reads them, as the client the
// account is, at most once per hour, and only a clear answer changes anything.
func TestRefreshXAIRequestEncodingsReadsTheProxysSettings(t *testing.T) {
	t.Cleanup(SetXAIProxyZstdForTest(false))
	cfg := &config.Config{IdentityFingerprint: config.IdentityFingerprintConfig{XAI: config.XAIIdentityFingerprintConfig{Enabled: true}}}
	auth := grokBuildOAuthAuth("xai-settings", "xai-settings@example.com")
	auth.Metadata["access_token"] = "token"
	rt := &settingsRoundTripper{status: http.StatusOK, body: `{"accept_request_encodings":["br","zstd"],"other":1}`}
	ctx := context.WithValue(context.Background(), util.ContextKeyRoundTripper, rt)
	due := func() {
		xaiProxyEncodings.mu.Lock()
		xaiProxyEncodings.askAgainAt = time.Time{}
		xaiProxyEncodings.mu.Unlock()
	}

	RefreshXAIRequestEncodings(ctx, auth, cfg)
	RefreshXAIRequestEncodings(ctx, auth, cfg)
	if !xaiProxyEncodings.acceptsZstd(time.Now()) || len(rt.seen) != 1 {
		t.Fatalf("zstd accepted = %t after %d requests, want true after one", xaiProxyEncodings.acceptsZstd(time.Now()), len(rt.seen))
	}
	req := rt.seen[0]
	if got := req.URL.String(); got != xaiauth.CLIChatProxyBaseURL+"/settings" {
		t.Fatalf("URL = %q", got)
	}
	for name, want := range map[string]string{
		"Authorization":            "Bearer token",
		xaiTokenAuthHeader:         xaiTokenAuthValue,
		"X-Userid":                 "xai-settings-subject",
		"X-Grok-Client-Version":    grokclientver.Current(),
		"X-Grok-Client-Identifier": "grok-shell",
		"X-Grok-Client-Mode":       "headless",
		"User-Agent":               "grok-shell/" + grokclientver.Current() + " (macos; aarch64)",
	} {
		if got := req.Header.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}

	for _, broken := range []settingsRoundTripper{{status: http.StatusBadGateway, body: "bad gateway"}, {status: http.StatusOK, body: "<html>"}} {
		due()
		rt.status, rt.body = broken.status, broken.body
		RefreshXAIRequestEncodings(ctx, auth, cfg)
		if !xaiProxyEncodings.acceptsZstd(time.Now()) {
			t.Fatalf("the answer %d %q took the known encoding away", broken.status, broken.body)
		}
	}
	due()
	rt.status, rt.body = http.StatusOK, `{}`
	RefreshXAIRequestEncodings(ctx, auth, cfg)
	if xaiProxyEncodings.acceptsZstd(time.Now()) {
		t.Fatal("the proxy no longer offers zstd, but it is still used")
	}

	before := len(rt.seen)
	due()
	auth.Attributes["using_api"] = "true"
	RefreshXAIRequestEncodings(ctx, auth, cfg)
	auth.Attributes["using_api"] = "false"
	RefreshXAIRequestEncodings(ctx, auth, &config.Config{})
	if len(rt.seen) != before {
		t.Fatal("settings were read for an account that does not appear as a Grok CLI")
	}
}

func TestXAIResponsesErrKeepsRealTokenFailures(t *testing.T) {
	auth := grokBuildOAuthAuth("xai-401", "xai-401@example.com")
	body := []byte(`{"error":"Authentication required"}`)
	at := func(expires time.Duration) string { return time.Now().Add(expires).UTC().Format(time.RFC3339) }
	for name, tc := range map[string]struct {
		expired string
		status  int
		waited  time.Duration
		want    int
	}{
		"slow upload, valid token":   {at(time.Hour), http.StatusUnauthorized, 66 * time.Second, http.StatusGatewayTimeout},
		"quick 401":                  {at(time.Hour), http.StatusUnauthorized, 40 * time.Second, http.StatusUnauthorized},
		"token ran out meanwhile":    {at(-time.Second), http.StatusUnauthorized, 90 * time.Second, http.StatusUnauthorized},
		"expiry unknown":             {"", http.StatusUnauthorized, 90 * time.Second, http.StatusUnauthorized},
		"another error after a wait": {at(time.Hour), http.StatusServiceUnavailable, 90 * time.Second, http.StatusServiceUnavailable},
	} {
		auth.Metadata["expired"] = tc.expired
		err := newXAIResponsesErr(auth, tc.status, body, http.Header{}, tc.waited, 3_400_000)
		if err.StatusCode() != tc.want || err.IsRequestFault() != (tc.want == http.StatusGatewayTimeout) {
			t.Errorf("%s: status %d, request fault %t, want status %d", name, err.StatusCode(), err.IsRequestFault(), tc.want)
		}
	}
}
