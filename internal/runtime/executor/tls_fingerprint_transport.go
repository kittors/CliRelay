package executor

import (
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/tlsfingerprint"
	internalusage "github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// providerTLSFingerprintConfig returns the TLS/HTTP2 fingerprint settings and
// provider-specific default profile that apply to this auth, and whether
// fingerprinting is active for it.
//
// Each provider keeps its own ClientHello/HTTP2 baseline because the wire
// fingerprint must agree with the application-layer identity headers (for
// example, official grok-build always speaks rustls 0.23 + hyper/h2).
func providerTLSFingerprintConfig(cfg *config.Config, auth *cliproxyauth.Auth) (tlsCfg config.TLSFingerprintConfig, defaultProfile string, active bool) {
	if cfg == nil || auth == nil {
		return config.TLSFingerprintConfig{}, "", false
	}
	switch normalizeExecutorProviderName(auth.Provider) {
	case "codex":
		tlsCfg = cfg.IdentityFingerprint.Codex.TLSFingerprint
		if !tlsCfg.Enabled {
			return config.TLSFingerprintConfig{}, "", false
		}
		return tlsCfg, tlsfingerprint.DefaultProfile, true
	case "xai":
		tlsCfg = cfg.IdentityFingerprint.XAI.TLSFingerprint
		if !tlsCfg.Enabled {
			return config.TLSFingerprintConfig{}, "", false
		}
		return tlsCfg, tlsfingerprint.DefaultXAIProfile, true
	default:
		return config.TLSFingerprintConfig{}, "", false
	}
}

func normalizeExecutorProviderName(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "xai", "x-ai", "x_ai", "grok":
		return "xai"
	case "codex":
		return "codex"
	default:
		return strings.ToLower(strings.TrimSpace(provider))
	}
}

// tlsFingerprintRoundTripper returns a cached, account-isolated fingerprinting
// round tripper for this auth, or nil when fingerprinting does not apply.
//
// A construction failure is logged and returns nil so the caller falls back to
// the standard transport: a misconfigured profile must not take upstream
// traffic down, it only means the ClientHello stays the Go default.
func tlsFingerprintRoundTripper(cfg *config.Config, auth *cliproxyauth.Auth, proxyURL string) http.RoundTripper {
	rt := tlsFingerprintRoundTripperTyped(cfg, auth, proxyURL)
	if rt == nil {
		return nil
	}
	return rt
}

// tlsFingerprintRoundTripperTyped returns the concrete *tlsfingerprint.RoundTripper
// so HTTP inference, model discovery, quota probes and WebSocket handshakes for
// one account share the exact same profile, proxy egress, TLS session cache and
// trust settings while staying isolated from every other account.
func tlsFingerprintRoundTripperTyped(cfg *config.Config, auth *cliproxyauth.Auth, proxyURL string) *tlsfingerprint.RoundTripper {
	tlsCfg, defaultProfile, ok := providerTLSFingerprintConfig(cfg, auth)
	if !ok {
		return nil
	}

	profile := tlsfingerprint.NormalizeProfileName(tlsCfg.Profile)
	if profile == "" {
		profile = defaultProfile
	}
	key := tlsfingerprint.PoolKey{
		Profile:    profile,
		ProxyURL:   strings.TrimSpace(proxyURL),
		AccountKey: internalusage.ResolveAccountTransportIsolationKey(auth),
	}
	// The fingerprint transport does its own TLS, so it has to honour the same
	// trust settings the standard transport applies via util.ApplyTLSConfig;
	// otherwise enabling fingerprinting would silently drop a configured CA
	// bundle or an operator's decision to skip verification.
	if sdkCfg := cfgToSDKCfg(cfg); sdkCfg != nil {
		key.PreferIPv4 = sdkCfg.PreferIPv4
		key.InsecureSkipVerify = sdkCfg.InsecureSkipVerify
		key.CACertPath = strings.TrimSpace(sdkCfg.CACert)
		key.CACertStat = util.CACertStatFingerprint(key.CACertPath)
	}

	rt, err := tlsfingerprint.DefaultPool().Get(key, 0)
	if err != nil {
		log.WithError(err).Warn("tls fingerprint: falling back to the default transport")
		return nil
	}
	return rt
}
