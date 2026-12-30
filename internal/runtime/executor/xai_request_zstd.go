package executor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	xaiauth "github.com/router-for-me/CLIProxyAPI/v6/internal/auth/xai"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// Grok request compression.
//
// The Grok CLI compresses a request body of 64 KiB or more with zstd level 3,
// but only while cli-chat-proxy lists "zstd" in accept_request_encodings of its
// /v1/settings (xai-org/grok-build, xai-grok-shell request_compression.rs). The
// same rule applies here: nothing is compressed until the proxy says it takes
// it, and never toward api.x.ai or a custom base URL.

const (
	xaiSettingsPath = "/settings"
	// xaiZstdMinBytes is the CLI's MIN_COMPRESS_BYTES.
	xaiZstdMinBytes = 64 << 10
	// xaiSettingsTTL is how long the CLI trusts a settings answer.
	xaiSettingsTTL     = time.Hour
	xaiSettingsRetry   = 10 * time.Minute
	xaiSettingsTimeout = 15 * time.Second
	// xaiZstdRefusedFor is how long bodies stay plain after a compressed one was
	// refused and the same body went through uncompressed.
	xaiZstdRefusedFor = 6 * time.Hour
)

// xaiRequestEncodings is what this process knows about cli-chat-proxy. The
// answer belongs to the proxy, so one value serves every account.
type xaiRequestEncodings struct {
	mu           sync.Mutex
	zstd         bool
	askAgainAt   time.Time
	refusedUntil time.Time
}

var xaiProxyEncodings xaiRequestEncodings

func (e *xaiRequestEncodings) acceptsZstd(now time.Time) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.zstd && !now.Before(e.refusedUntil)
}

// claim reports whether the settings are due and leaves them to the caller.
func (e *xaiRequestEncodings) claim(now time.Time) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if now.Before(e.askAgainAt) {
		return false
	}
	e.askAgainAt = now.Add(xaiSettingsRetry)
	return true
}

func (e *xaiRequestEncodings) learn(zstd bool, now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.zstd != zstd {
		log.Infof("xai executor: cli-chat-proxy accepts zstd request bodies: %t", zstd)
	}
	e.zstd, e.askAgainAt = zstd, now.Add(xaiSettingsTTL)
}

func (e *xaiRequestEncodings) refused(now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.refusedUntil = now.Add(xaiZstdRefusedFor)
}

func xaiUsesCLIChatProxy(auth *cliproxyauth.Auth) bool {
	return !xaiUsingAPI(auth) && xaiIsBaseURL(xaiChatBaseURL(auth), xaiauth.CLIChatProxyBaseURL)
}

// RefreshXAIRequestEncodings reads cli-chat-proxy's settings through an account
// that uses it, as the client that account is, when the last answer is old
// enough. A failure keeps what was known.
func RefreshXAIRequestEncodings(ctx context.Context, auth *cliproxyauth.Auth, cfg *config.Config) {
	token, _ := xaiCreds(auth)
	if token == "" || !xaiUsesCLIChatProxy(auth) {
		return
	}
	// The identity is only looked up: this request comes from no caller.
	fp, clientMode, ok := xaiIdentityFingerprint(cfg, auth, context.Background())
	if !ok || !xaiProxyEncodings.claim(time.Now()) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, xaiSettingsTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, xaiauth.CLIChatProxyBaseURL+xaiSettingsPath, nil)
	if err != nil {
		return
	}
	req = withXAIHeaderOrder(req)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(xaiTokenAuthHeader, xaiTokenAuthValue)
	if userID := xaiQuotaProbeUserID(auth); userID != "" {
		req.Header.Set("X-Userid", userID)
	}
	applyXAIIdentityFingerprintHeaders(req.Header, fp, clientMode)

	resp, err := newProxyAwareHTTPClient(ctx, cfg, auth, 0).Do(req)
	if err != nil {
		log.Debugf("xai executor: settings request failed: %v", err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	var settings struct {
		AcceptRequestEncodings []string `json:"accept_request_encodings"`
	}
	if resp.StatusCode != http.StatusOK {
		log.Debugf("xai executor: settings request answered status %d", resp.StatusCode)
		return
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&settings); err != nil {
		log.Debugf("xai executor: settings answer not understood: %v", err)
		return
	}
	zstd := false
	for _, encoding := range settings.AcceptRequestEncodings {
		zstd = zstd || strings.EqualFold(strings.TrimSpace(encoding), "zstd")
	}
	xaiProxyEncodings.learn(zstd, time.Now())
}

// doXAIResponses sends a /responses request, compressed when the CLI would. A
// compressed body the proxy cannot read is sent once more as plain JSON: the
// caller must not pay for an advertisement that turned out wrong.
func doXAIResponses(client *http.Client, req *http.Request, auth *cliproxyauth.Auth, body []byte) (*http.Response, error) {
	if len(body) < xaiZstdMinBytes || !xaiUsesCLIChatProxy(auth) || !xaiProxyEncodings.acceptsZstd(time.Now()) {
		return client.Do(req)
	}
	compressed, ok := encodeCodexZstd(body)
	if !ok {
		return client.Do(req)
	}
	plain := req.Clone(req.Context())
	setCodexRequestBody(req, compressed)
	req.Header.Set("Content-Encoding", "zstd")
	resp, err := client.Do(req)
	if err != nil || (resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusUnsupportedMediaType) {
		return resp, err
	}
	setCodexRequestBody(plain, body)
	again, errAgain := client.Do(plain)
	if errAgain != nil {
		return resp, nil
	}
	_ = resp.Body.Close()
	if again.StatusCode >= 200 && again.StatusCode < 300 {
		log.Warnf("xai executor: a zstd request body was refused with status %d and accepted as plain JSON; sending plain JSON for %s", resp.StatusCode, xaiZstdRefusedFor)
		xaiProxyEncodings.refused(time.Now())
	}
	return again, nil
}
