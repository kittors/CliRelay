package executor

import (
	"compress/flate"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/misc"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// extractAndRemoveBetas extracts the "betas" array from the body and removes it.
// Returns the extracted betas as a string slice and the modified body.
func extractAndRemoveBetas(body []byte) ([]string, []byte) {
	betasResult := gjson.GetBytes(body, "betas")
	if !betasResult.Exists() {
		return nil, body
	}
	var betas []string
	if betasResult.IsArray() {
		for _, item := range betasResult.Array() {
			if s := strings.TrimSpace(item.String()); s != "" {
				betas = append(betas, s)
			}
		}
	} else if s := strings.TrimSpace(betasResult.String()); s != "" {
		betas = append(betas, s)
	}
	body, _ = sjson.DeleteBytes(body, "betas")
	return betas, body
}

// disableThinkingIfToolChoiceForced checks if tool_choice forces tool use and disables thinking.
// Anthropic API does not allow thinking when tool_choice is set to "any" or a specific tool.
// See: https://docs.anthropic.com/en/docs/build-with-claude/extended-thinking#important-considerations
func disableThinkingIfToolChoiceForced(body []byte) []byte {
	toolChoiceType := gjson.GetBytes(body, "tool_choice.type").String()
	if toolChoiceType == "any" || toolChoiceType == "tool" {
		body, _ = sjson.DeleteBytes(body, "thinking")
	}
	return body
}

type compositeReadCloser struct {
	io.Reader
	closers []func() error
}

func (c *compositeReadCloser) Close() error {
	var firstErr error
	for i := range c.closers {
		if c.closers[i] == nil {
			continue
		}
		if err := c.closers[i](); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func decodeResponseBody(body io.ReadCloser, contentEncoding string) (io.ReadCloser, error) {
	if body == nil {
		return nil, fmt.Errorf("response body is nil")
	}
	if contentEncoding == "" {
		return body, nil
	}
	encodings := strings.Split(contentEncoding, ",")
	for _, raw := range encodings {
		encoding := strings.TrimSpace(strings.ToLower(raw))
		switch encoding {
		case "", "identity":
			continue
		case "gzip":
			gzipReader, err := gzip.NewReader(body)
			if err != nil {
				_ = body.Close()
				return nil, fmt.Errorf("failed to create gzip reader: %w", err)
			}
			return &compositeReadCloser{
				Reader: gzipReader,
				closers: []func() error{
					gzipReader.Close,
					func() error { return body.Close() },
				},
			}, nil
		case "deflate":
			deflateReader := flate.NewReader(body)
			return &compositeReadCloser{
				Reader: deflateReader,
				closers: []func() error{
					deflateReader.Close,
					func() error { return body.Close() },
				},
			}, nil
		case "br":
			return &compositeReadCloser{
				Reader: brotli.NewReader(body),
				closers: []func() error{
					func() error { return body.Close() },
				},
			}, nil
		case "zstd":
			decoder, err := zstd.NewReader(body)
			if err != nil {
				_ = body.Close()
				return nil, fmt.Errorf("failed to create zstd reader: %w", err)
			}
			return &compositeReadCloser{
				Reader: decoder,
				closers: []func() error{
					func() error { decoder.Close(); return nil },
					func() error { return body.Close() },
				},
			}, nil
		default:
			continue
		}
	}
	return body, nil
}

// mapStainlessOS maps runtime.GOOS to Stainless SDK OS names.
func mapStainlessOS() string {
	switch runtime.GOOS {
	case "darwin":
		return "MacOS"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	case "freebsd":
		return "FreeBSD"
	default:
		return "Other::" + runtime.GOOS
	}
}

// mapStainlessArch maps runtime.GOARCH to Stainless SDK architecture names.
func mapStainlessArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x64"
	case "arm64":
		return "arm64"
	case "386":
		return "x86"
	default:
		return "other::" + runtime.GOARCH
	}
}

func applyClaudeHeaders(r *http.Request, auth *cliproxyauth.Auth, apiKey string, stream bool, extraBetas []string, cfg *config.Config, claudeFP config.ClaudeIdentityFingerprintConfig, claudeFPEnabled bool, claudeFPSessionID string) {
	hdrDefault := func(cfgVal, fallback string) string {
		if cfgVal != "" {
			return cfgVal
		}
		return fallback
	}

	var hd config.ClaudeHeaderDefaults
	if cfg != nil {
		hd = cfg.ClaudeHeaderDefaults
	}

	useAPIKey := auth != nil && auth.Attributes != nil && strings.TrimSpace(auth.Attributes["api_key"]) != ""
	isAnthropicBase := r.URL != nil && strings.EqualFold(r.URL.Scheme, "https") && strings.EqualFold(r.URL.Host, "api.anthropic.com")
	if isAnthropicBase && useAPIKey {
		r.Header.Del("Authorization")
		r.Header.Set("x-api-key", apiKey)
	} else {
		r.Header.Set("Authorization", "Bearer "+apiKey)
	}
	r.Header.Set("Content-Type", "application/json")

	var attrs map[string]string
	if auth != nil {
		attrs = auth.Attributes
	}
	if claudeFPEnabled {
		util.ApplyCustomHeadersFromAttrs(r, attrs)
		applyClaudeIdentityFingerprintHeaders(r.Header, claudeFP, stream, extraBetas, claudeFPSessionID)
		// A pinned fingerprint is left alone even when its version sits below the
		// gate: UA, Stainless versions and betas are pinned as one identity, and
		// upgrading the UA alone would emit a combination no real client sends.
		warnIfClaudeFingerprintBelowVersionGate(authIdentifier(auth), r.Header.Get("User-Agent"))
		r.Header.Set("Connection", "keep-alive")
		r.Header.Set("Accept-Encoding", "gzip, deflate, br, zstd")
		return
	}

	var ginHeaders http.Header
	if ginCtx, ok := r.Context().Value(util.ContextKeyGin).(*gin.Context); ok && ginCtx != nil && ginCtx.Request != nil {
		ginHeaders = ginCtx.Request.Header
	}

	baseBetas := config.DefaultClaudeFingerprintAnthropicBeta
	if val := strings.TrimSpace(ginHeaders.Get("Anthropic-Beta")); val != "" {
		baseBetas = val
		if !strings.Contains(val, "oauth") {
			baseBetas += ",oauth-2025-04-20"
		}
	}

	if len(extraBetas) > 0 {
		existingSet := make(map[string]bool)
		for _, b := range strings.Split(baseBetas, ",") {
			existingSet[strings.TrimSpace(b)] = true
		}
		for _, beta := range extraBetas {
			beta = strings.TrimSpace(beta)
			if beta != "" && !existingSet[beta] {
				baseBetas += "," + beta
				existingSet[beta] = true
			}
		}
	}
	r.Header.Set("Anthropic-Beta", baseBetas)

	misc.EnsureHeader(r.Header, ginHeaders, "Anthropic-Version", "2023-06-01")
	misc.EnsureHeader(r.Header, ginHeaders, "Anthropic-Dangerous-Direct-Browser-Access", "true")
	misc.EnsureHeader(r.Header, ginHeaders, "X-App", "cli")
	misc.EnsureHeader(r.Header, ginHeaders, "X-Stainless-Helper-Method", "stream")
	misc.EnsureHeader(r.Header, ginHeaders, "X-Stainless-Retry-Count", "0")
	misc.EnsureHeader(r.Header, ginHeaders, "X-Stainless-Runtime-Version", hdrDefault(hd.RuntimeVersion, config.DefaultClaudeFingerprintStainlessRuntimeVersion))
	misc.EnsureHeader(r.Header, ginHeaders, "X-Stainless-Package-Version", hdrDefault(hd.PackageVersion, config.DefaultClaudeFingerprintStainlessPackageVersion))
	misc.EnsureHeader(r.Header, ginHeaders, "X-Stainless-Runtime", "node")
	misc.EnsureHeader(r.Header, ginHeaders, "X-Stainless-Lang", "js")
	misc.EnsureHeader(r.Header, ginHeaders, "X-Stainless-Arch", mapStainlessArch())
	misc.EnsureHeader(r.Header, ginHeaders, "X-Stainless-Os", mapStainlessOS())
	misc.EnsureHeader(r.Header, ginHeaders, "X-Stainless-Timeout", hdrDefault(hd.Timeout, config.DefaultClaudeFingerprintStainlessTimeout))
	// Anthropic gates newer models (e.g. claude-fable-5-1, claude-fable-5-2) on the reported
	// Claude Code version and on the canonical
	// "claude-cli/<version> (external, <entrypoint>)" User-Agent shape. A
	// client that sends its own agent (curl, a bare "claude-cli/x.y.z"
	// without the suffix, or an outdated version) would otherwise be
	// forwarded verbatim and rejected with claude_code_version_too_old.
	// Forward a client agent only when it satisfies the gate, and hold the
	// configured default to the same floor.
	canonicalUA := claudeUserAgentAtVersionFloor(hd.UserAgent)
	if ua := strings.TrimSpace(ginHeaders.Get("User-Agent")); claudeUserAgentMeetsGate(ua) {
		canonicalUA = ua
	}
	r.Header.Set("User-Agent", canonicalUA)
	r.Header.Set("Connection", "keep-alive")
	r.Header.Set("Accept-Encoding", "gzip, deflate, br, zstd")
	if stream {
		r.Header.Set("Accept", "text/event-stream")
	} else {
		r.Header.Set("Accept", "application/json")
	}
	util.ApplyCustomHeadersFromAttrs(r, attrs)
}

func claudeCreds(a *cliproxyauth.Auth) (apiKey, baseURL string) {
	if a == nil {
		return "", ""
	}
	if a.Attributes != nil {
		apiKey = a.Attributes["api_key"]
		baseURL = a.Attributes["base_url"]
	}
	if apiKey == "" && a.Metadata != nil {
		if v, ok := a.Metadata["access_token"].(string); ok {
			apiKey = v
		}
	}
	return
}

// claudeGateUARe matches the canonical Claude Code User-Agent shape that
// Anthropic parses for its minimum-version model gate.
var claudeGateUARe = regexp.MustCompile(`(?i)^claude-cli/([0-9]+(?:\.[0-9]+){0,3})\s+\(external,\s*[^)]+\)`)

// warnIfClaudeFingerprintBelowVersionGate reports a pinned fingerprint whose
// version Anthropic will refuse for the gated models. Never rewrites the header;
// the operator has to re-enrol the account or raise its configured version.
//
// Logged at Warn, once per (account, agent) pair: this is an operator action
// item, not a per-request trace, and repeating it on every request would bury
// the log.
func warnIfClaudeFingerprintBelowVersionGate(authID, ua string) {
	if claudeUserAgentMeetsGate(ua) {
		return
	}
	ua = strings.TrimSpace(ua)
	if _, seen := claudeFingerprintGateWarned.LoadOrStore(authID+"\x00"+ua, struct{}{}); seen {
		return
	}
	log.Warnf("claude identity fingerprint for account %q reports %q, below the %s gate: models gated on a newer Claude Code version will be refused for this account until it is re-enrolled or its configured version is raised",
		authID, ua, config.DefaultClaudeFingerprintCLIVersion)
}

// claudeFingerprintGateWarned de-duplicates the version-gate warning per
// (account, agent) pair for the life of the process.
var claudeFingerprintGateWarned sync.Map

// authIdentifier renders an auth for log lines without dereferencing nil.
func authIdentifier(auth *cliproxyauth.Auth) string {
	if auth == nil {
		return ""
	}
	return strings.TrimSpace(auth.ID)
}

// claudeUserAgentAtVersionFloor returns ua when it satisfies the gate, otherwise
// the canonical current agent. Non-fingerprint path only — there the agent string
// is not part of a pinned identity.
func claudeUserAgentAtVersionFloor(ua string) string {
	if claudeUserAgentMeetsGate(ua) {
		return strings.TrimSpace(ua)
	}
	return config.BuildClaudeFingerprintUserAgent(
		config.DefaultClaudeFingerprintCLIVersion,
		config.DefaultClaudeFingerprintEntrypoint,
	)
}

// claudeUserAgentMeetsGate reports whether a client-supplied User-Agent is a
// well-formed Claude Code agent at or above the configured minimum version.
func claudeUserAgentMeetsGate(ua string) bool {
	m := claudeGateUARe.FindStringSubmatch(strings.TrimSpace(ua))
	if m == nil {
		return false
	}
	return compareClaudeVersions(m[1], config.DefaultClaudeFingerprintCLIVersion) >= 0
}

// compareClaudeVersions compares dotted numeric versions, treating missing
// components as zero. Returns -1, 0 or 1.
func compareClaudeVersions(a, b string) int {
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		var av, bv int
		if i < len(as) {
			av, _ = strconv.Atoi(strings.TrimSpace(as[i]))
		}
		if i < len(bs) {
			bv, _ = strconv.Atoi(strings.TrimSpace(bs[i]))
		}
		if av != bv {
			if av < bv {
				return -1
			}
			return 1
		}
	}
	return 0
}
