package usage

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identityfingerprint"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// ResolveCodexAccountClientIdentity returns a coherent (User-Agent, Originator)
// pair for a Codex credential, matching the active learned profile that Codex
// inference and token refresh present upstream.
//
// Background: management probes (wham/usage, accounts/check, reset-credits) and
// OAuth re-authorization previously fell back to mismatched pairs (such as a
// codex_cli_rs User-Agent paired with Originator: Codex Desktop). Resolving
// through the same profile selection keeps every plane for one account aligned,
// the client version included.
func ResolveCodexAccountClientIdentity(cfg *config.Config, auth *coreauth.Auth) (userAgent, originator string) {
	userAgent, originator = resolveCodexAccountProfileIdentity(cfg, auth)
	return identityfingerprint.CodexUserAgentAtCurrentRelease(userAgent), originator
}

func resolveCodexAccountProfileIdentity(cfg *config.Config, auth *coreauth.Auth) (userAgent, originator string) {
	if cfg != nil && !cfg.IdentityFingerprint.Codex.Enabled {
		return config.DefaultCodexFingerprintUserAgent, config.DefaultCodexFingerprintOriginator
	}

	codexCfg := config.DefaultCodexIdentityFingerprint()
	if cfg != nil {
		codexCfg = cfg.IdentityFingerprint.Codex
	}

	if accountKey := codexIdentityAccountKey(auth); accountKey != "" && ConfigStoreAvailable() {
		if profiles, err := ListIdentityFingerprintProfiles(identityfingerprint.ProviderCodex, accountKey); err == nil && len(profiles) > 0 {
			policy, _ := GetIdentityFingerprintAccountPolicy(identityfingerprint.ProviderCodex, accountKey)
			selection := identityfingerprint.SelectCodexProfile(profiles, policy)
			if selection.Profile != nil {
				resolved, _ := identityfingerprint.ResolveCodexProfile(codexCfg, selection.Profile)
				ua := strings.TrimSpace(resolved.UserAgent)
				orig := strings.TrimSpace(resolved.Originator)
				if ua != "" && orig != "" {
					return ua, orig
				}
			}
		}
	}

	resolved, _ := identityfingerprint.ResolveCodexSafeFallback(codexCfg)
	ua := strings.TrimSpace(resolved.UserAgent)
	orig := strings.TrimSpace(resolved.Originator)
	if ua == "" || orig == "" {
		return config.DefaultCodexFingerprintUserAgent, config.DefaultCodexFingerprintOriginator
	}
	return ua, orig
}

func codexIdentityAccountKey(auth *coreauth.Auth) string {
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
