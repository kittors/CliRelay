package apitools

import (
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strings"

	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// tokenTargetDomains lists, per provider, the domains its accounts' tokens may
// be sent to. A listed domain covers its subdomains. Without this list whoever
// may call /api-call could read any account's token by naming a server of
// their own as the target, which would make auth_files.export meaningless.
var tokenTargetDomains = map[string][]string{
	"claude":        {"anthropic.com", "claude.ai", "claude.com"},
	"codex":         {"chatgpt.com", "openai.com"},
	"gemini":        {"googleapis.com"},
	"gemini-cli":    {"googleapis.com"},
	"antigravity":   {"googleapis.com"},
	"vertex":        {"googleapis.com"},
	"aistudio":      {"googleapis.com"},
	"xai":           {"x.ai", "grok.com"},
	"qwen":          {"qwen.ai"},
	"kimi":          {"kimi.com"},
	"iflow":         {"iflow.cn"},
	"opencode-go":   {"opencode.ai"},
	"cline":         {"cline.bot"},
	"ollama-cloud":  {"ollama.com"},
	"commandcode":   {"commandcode.ai"},
	"minimax":       {"minimax.io", "minimaxi.com"},
	"minimax-oauth": {"minimax.io", "minimaxi.com"},
}

// awsServiceHost matches the regional AWS endpoints Kiro and Bedrock accounts
// use. amazonaws.com as a whole will not do: it also hosts everybody's own
// buckets, API gateways and virtual machines.
var awsServiceHost = regexp.MustCompile(`^(codewhisperer|q|oidc|bedrock|bedrock-runtime)\.[a-z0-9-]+\.amazonaws\.com$`)

// tokenTargetAllowed reports whether the token of auth may be sent to target:
// a domain of the account's own provider, the base URL the account is
// configured with, or a host the operator listed in CLIRELAY_API_CALL_ALLOW.
func tokenTargetAllowed(auth *coreauth.Auth, target *url.URL, allowlist *apiCallAllowlist) bool {
	if auth == nil || target == nil {
		return false
	}
	host := normalizeAllowlistHost(target.Hostname())
	if host == "" {
		return false
	}
	provider := strings.ToLower(strings.TrimSpace(auth.Provider))
	for _, domain := range tokenTargetDomains[provider] {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	if (provider == "kiro" || provider == "bedrock") && awsServiceHost.MatchString(host) {
		return true
	}
	if base := accountBaseHost(auth); base != "" && host == base {
		return true
	}
	if _, listed := allowlist.matchHost(host); listed {
		return true
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		_, listed := allowlist.matchAddr(addr)
		return listed
	}
	return false
}

// accountBaseHost is the host of the base URL an account is configured with.
func accountBaseHost(auth *coreauth.Auth) string {
	base := strings.TrimSpace(auth.Attributes["base_url"])
	if base == "" {
		base, _ = auth.Metadata["base_url"].(string)
	}
	parsed, err := url.Parse(strings.TrimSpace(base))
	if err != nil || parsed == nil {
		return ""
	}
	return normalizeAllowlistHost(parsed.Hostname())
}

func tokenTargetError(auth *coreauth.Auth, target *url.URL) APIErrorPayload {
	return NewAPIError(
		"token_target_not_allowed",
		fmt.Sprintf("为防止账号令牌外泄，不能把该账号的令牌发往 %q；只允许发往该账号所属上游的官方域名、账号自己配置的 base_url，或管理员在 %s 里登记的主机", target.Hostname(), APICallAllowEnvVar),
		map[string]any{"host": target.Hostname(), "provider": auth.Provider},
	)
}
