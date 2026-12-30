package usage

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identityfingerprint"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// ResolveAccountTransportIsolationKey derives a stable, non-secret per-account
// key for TLS/HTTP2 connection pool and ClientSessionCache isolation.
//
// Distinct upstream accounts never share a TCP socket, HTTP/2 connection, or
// TLS session ticket, while all planes belonging to one account (inference,
// models, billing probes, quota recovery, OAuth refresh) converge onto that
// account's own pool entry just like a single official CLI install.
func ResolveAccountTransportIsolationKey(auth *coreauth.Auth) string {
	if auth == nil {
		return ""
	}
	if identity := ResolveAuthSubjectIdentity(auth); identity != nil {
		if id := strings.TrimSpace(identity.ID); id != "" {
			return id
		}
	}
	if id := strings.TrimSpace(auth.ID); id != "" {
		return id
	}
	return strings.TrimSpace(auth.EnsureIndex())
}

// ResolveXAIAccountClientIdentity returns a coherent (User-Agent,
// ClientIdentifier, ClientVersion, ClientMode) tuple for an xAI credential,
// matching the active learned bundle or configured template that inference
// presents upstream.
func ResolveXAIAccountClientIdentity(cfg *config.Config, auth *coreauth.Auth) (userAgent, clientIdentifier, clientVersion, clientMode string) {
	if cfg != nil && !cfg.IdentityFingerprint.XAI.Enabled {
		return identityfingerprint.XAIUserAgentAtCurrentRelease(config.DefaultXAIFingerprintUserAgent),
			config.DefaultXAIFingerprintClientIdentifier,
			identityfingerprint.XAIVersionAtCurrentRelease(""),
			""
	}

	xaiCfg := config.DefaultXAIIdentityFingerprint()
	if cfg != nil {
		xaiCfg = cfg.IdentityFingerprint.XAI
	}

	var learned *identityfingerprint.LearnedRecord
	if accountKey := ResolveAccountTransportIsolationKey(auth); accountKey != "" && ConfigStoreAvailable() {
		if rec, err := GetIdentityFingerprint(identityfingerprint.ProviderXAI, accountKey); err == nil && rec != nil {
			learned = rec
		}
	}

	resolved, effective := identityfingerprint.ResolveXAI(xaiCfg, learned)
	ua := strings.TrimSpace(resolved.UserAgent)
	identifier := strings.TrimSpace(resolved.ClientIdentifier)
	version := strings.TrimSpace(resolved.ClientVersion)
	mode := identityfingerprint.XAIClientMode(effective)

	if ua == "" {
		ua = identityfingerprint.XAIUserAgentAtCurrentRelease(config.DefaultXAIFingerprintUserAgent)
	}
	if identifier == "" {
		identifier = config.DefaultXAIFingerprintClientIdentifier
	}
	if version == "" {
		version = identityfingerprint.XAIVersionAtCurrentRelease("")
	}
	if mode == "" {
		mode = DefaultXAIClientMode(identifier)
	}
	return ua, identifier, version, mode
}

// DefaultXAIClientMode maps the Grok client product identifier onto the mode
// string official xai-org/grok-build emits when no learned mode overrides it.
func DefaultXAIClientMode(clientIdentifier string) string {
	if strings.EqualFold(strings.TrimSpace(clientIdentifier), "grok-pager") {
		return "interactive"
	}
	return "headless"
}
