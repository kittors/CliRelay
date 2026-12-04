package xai

import (
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/tlsfingerprint"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	log "github.com/sirupsen/logrus"
)

// xaiAuthSchemeSplitTransport routes HTTPS requests through the fingerprinted
// transport while keeping plaintext HTTP (e.g. unit-test servers) on the
// standard proxy-configured transport.
type xaiAuthSchemeSplitTransport struct {
	httpsRT  http.RoundTripper
	fallback http.RoundTripper
}

func (t *xaiAuthSchemeSplitTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req != nil && req.URL != nil && strings.EqualFold(req.URL.Scheme, "https") && t.httpsRT != nil {
		return t.httpsRT.RoundTrip(req)
	}
	if t.fallback != nil {
		return t.fallback.RoundTrip(req)
	}
	return http.DefaultTransport.RoundTrip(req)
}

func newXAIAuthHTTPClient(cfg *config.Config, sdkCfg *config.SDKConfig, accountKey string) *http.Client {
	client := util.SetProxy(sdkCfg, util.NewHTTPClient(util.DefaultHTTPClientTimeout))
	if cfg == nil || !cfg.IdentityFingerprint.XAI.TLSFingerprint.Enabled {
		return client
	}
	profile := tlsfingerprint.NormalizeProfileName(cfg.IdentityFingerprint.XAI.TLSFingerprint.Profile)
	if profile == "" {
		profile = tlsfingerprint.DefaultXAIProfile
	}
	fpRT := cachedXAITLSFingerprintTransport(profile, sdkCfg, accountKey)
	if fpRT == nil {
		return client
	}
	client.Transport = &xaiAuthSchemeSplitTransport{
		httpsRT:  fpRT,
		fallback: client.Transport,
	}
	return client
}

// newXAISSOHTTPClient builds a Chrome-fingerprinted HTTP client for the
// accounts.x.ai / auth.x.ai browser-session device-approval flow. Unlike the
// Grok Build CLI API plane (rustls), the web SSO exchange sends Chromium
// browser headers and therefore must present a matching Chrome TLS + HTTP/2
// fingerprint isolated per SSO session.
func newXAISSOHTTPClient(sdkCfg *config.SDKConfig, sessionKey string) *http.Client {
	client := util.SetProxy(sdkCfg, util.NewHTTPClient(util.DefaultHTTPClientTimeout))
	fpRT := cachedXAITLSFingerprintTransport(tlsfingerprint.ProfileChrome, sdkCfg, sessionKey)
	if fpRT == nil {
		return client
	}
	client.Transport = &xaiAuthSchemeSplitTransport{
		httpsRT:  fpRT,
		fallback: client.Transport,
	}
	return client
}

func cachedXAITLSFingerprintTransport(profileName string, sdkCfg *config.SDKConfig, accountKey string) *tlsfingerprint.RoundTripper {
	profile := tlsfingerprint.NormalizeProfileName(profileName)
	if profile == "" {
		profile = tlsfingerprint.DefaultXAIProfile
	}
	key := tlsfingerprint.PoolKey{
		Profile:    profile,
		AccountKey: strings.TrimSpace(accountKey),
	}
	if sdkCfg != nil {
		key.ProxyURL = strings.TrimSpace(sdkCfg.ProxyURL)
		key.PreferIPv4 = sdkCfg.PreferIPv4
		key.InsecureSkipVerify = sdkCfg.InsecureSkipVerify
		key.CACertPath = strings.TrimSpace(sdkCfg.CACert)
		key.CACertStat = util.CACertStatFingerprint(key.CACertPath)
	}
	rt, err := tlsfingerprint.DefaultPool().Get(key, util.DefaultHTTPClientTimeout)
	if err != nil {
		log.WithError(err).Warn("xai auth tls fingerprint: falling back to the default transport")
		return nil
	}
	return rt
}
