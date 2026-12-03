package codex

import (
	"net/http"
	"strings"
	"sync"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/tlsfingerprint"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	log "github.com/sirupsen/logrus"
)

// codexAuthTLSTransportKey mirrors executor.tlsFingerprintTransportKey so auth
// exchanges and token refreshes cache fingerprinted HTTP/2 connections instead
// of leaking one connection per refresh.
type codexAuthTLSTransportKey struct {
	profile            string
	proxyURL           string
	preferIPv4         bool
	insecureSkipVerify bool
	caCert             string
	caCertStat         string
}

var codexAuthTLSTransports = struct {
	sync.Mutex
	entries map[codexAuthTLSTransportKey]*tlsfingerprint.RoundTripper
}{entries: map[codexAuthTLSTransportKey]*tlsfingerprint.RoundTripper{}}

// codexAuthSchemeSplitTransport routes HTTPS requests through the fingerprinted
// transport while keeping plaintext HTTP (e.g. unit-test servers) on the
// standard proxy-configured transport.
type codexAuthSchemeSplitTransport struct {
	httpsRT  http.RoundTripper
	fallback http.RoundTripper
}

func (t *codexAuthSchemeSplitTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req != nil && req.URL != nil && strings.EqualFold(req.URL.Scheme, "https") && t.httpsRT != nil {
		return t.httpsRT.RoundTrip(req)
	}
	if t.fallback != nil {
		return t.fallback.RoundTrip(req)
	}
	return http.DefaultTransport.RoundTrip(req)
}

func newCodexAuthHTTPClient(cfg *config.Config, sdkCfg *config.SDKConfig) *http.Client {
	client := util.SetProxy(sdkCfg, util.NewHTTPClient(util.DefaultHTTPClientTimeout))
	if cfg == nil || !cfg.IdentityFingerprint.Codex.TLSFingerprint.Enabled {
		return client
	}
	fpRT := cachedCodexAuthTLSFingerprintTransport(cfg.IdentityFingerprint.Codex.TLSFingerprint.Profile, sdkCfg)
	if fpRT == nil {
		return client
	}
	client.Transport = &codexAuthSchemeSplitTransport{
		httpsRT:  fpRT,
		fallback: client.Transport,
	}
	return client
}

func cachedCodexAuthTLSFingerprintTransport(profileName string, sdkCfg *config.SDKConfig) *tlsfingerprint.RoundTripper {
	profile := tlsfingerprint.NormalizeProfileName(profileName)
	if profile == "" {
		profile = tlsfingerprint.DefaultProfile
	}
	key := codexAuthTLSTransportKey{profile: profile}
	if sdkCfg != nil {
		key.proxyURL = strings.TrimSpace(sdkCfg.ProxyURL)
		key.preferIPv4 = sdkCfg.PreferIPv4
		key.insecureSkipVerify = sdkCfg.InsecureSkipVerify
		key.caCert = strings.TrimSpace(sdkCfg.CACert)
		key.caCertStat = util.CACertStatFingerprint(key.caCert)
	}

	codexAuthTLSTransports.Lock()
	defer codexAuthTLSTransports.Unlock()
	if cached, exists := codexAuthTLSTransports.entries[key]; exists {
		return cached
	}

	rt, err := tlsfingerprint.New(tlsfingerprint.Options{
		Profile:            key.profile,
		ProxyURL:           key.proxyURL,
		PreferIPv4:         key.preferIPv4,
		InsecureSkipVerify: key.insecureSkipVerify,
		CACertPath:         key.caCert,
	})
	if err != nil {
		log.WithError(err).Warn("codex auth tls fingerprint: falling back to the default transport")
		codexAuthTLSTransports.entries[key] = nil
		return nil
	}
	codexAuthTLSTransports.entries[key] = rt
	return rt
}
