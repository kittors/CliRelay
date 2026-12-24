package executor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identityfingerprint"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const claudeFingerprintSalt = "59cf53e54c78"

var (
	claudeServerSessionOnce sync.Once
	claudeServerSessionID   string
)

type claudeFingerprintUserID struct {
	DeviceID    string `json:"device_id"`
	AccountUUID string `json:"account_uuid"`
	SessionID   string `json:"session_id"`
}

func claudeIdentityFingerprint(cfg *config.Config, auth *cliproxyauth.Auth, ctx context.Context) (config.ClaudeIdentityFingerprintConfig, bool) {
	if cfg == nil || !cfg.IdentityFingerprint.Claude.Enabled {
		return config.ClaudeIdentityFingerprintConfig{}, false
	}
	learned := observeRuntimeIdentityFingerprint(identityfingerprint.ProviderClaude, auth, ctx)
	if !claudeLearnedFingerprintMeetsGate(learned) {
		learned = nil
	}
	resolved, _ := identityfingerprint.ResolveClaude(cfg.IdentityFingerprint.Claude, learned)
	return resolved, true
}

// claudeLearnedFingerprintMeetsGate reports whether a learned Claude Code record
// may shape outbound requests. A record learned from a client older than the
// version gate (a stale entry, or traffic from an outdated CLI) would make every
// gated model refuse the account, so it is ignored and the operator preset or the
// builtin template applies instead. The record is kept in storage: it is replaced
// as soon as a current client is observed. Pinned presets are not affected; those
// are still reported by warnIfClaudeFingerprintBelowVersionGate.
func claudeLearnedFingerprintMeetsGate(learned *identityfingerprint.LearnedRecord) bool {
	if learned == nil {
		return true
	}
	version := strings.TrimSpace(learned.Fields[identityfingerprint.FieldClaudeCLIVersion])
	if version == "" {
		version = strings.TrimSpace(learned.Version)
	}
	if version != "" && compareClaudeVersions(version, config.DefaultClaudeFingerprintCLIVersion) < 0 {
		return false
	}
	if ua := strings.TrimSpace(learned.Fields[identityfingerprint.FieldUserAgent]); ua != "" && !claudeUserAgentMeetsGate(ua) {
		return false
	}
	return true
}

func claudeServerStableSessionID() string {
	claudeServerSessionOnce.Do(func() {
		claudeServerSessionID = uuid.NewString()
	})
	return claudeServerSessionID
}

func claudeFingerprintSessionID(fp config.ClaudeIdentityFingerprintConfig) string {
	switch strings.TrimSpace(strings.ToLower(fp.SessionMode)) {
	case "fixed":
		if strings.TrimSpace(fp.SessionID) != "" {
			return strings.TrimSpace(fp.SessionID)
		}
		return claudeServerStableSessionID()
	case "server-stable":
		return claudeServerStableSessionID()
	default:
		return uuid.NewString()
	}
}

func applyClaudeIdentityFingerprintHeaders(headers http.Header, fp config.ClaudeIdentityFingerprintConfig, stream bool, extraBetas []string, sessionID string) {
	if headers == nil {
		return
	}
	headers.Set("Anthropic-Beta", mergeClaudeBetaHeader(fp.AnthropicBeta, extraBetas))
	headers.Set("Anthropic-Version", "2023-06-01")
	headers.Set("Anthropic-Dangerous-Direct-Browser-Access", "true")
	headers.Set("User-Agent", fp.UserAgent)
	headers.Set("X-App", fp.Entrypoint)
	headers.Set("X-Claude-Code-Session-Id", sessionID)
	headers.Set("X-Client-Request-Id", uuid.NewString())
	headers.Set("X-Stainless-Helper-Method", "stream")
	headers.Set("X-Stainless-Retry-Count", "0")
	headers.Set("X-Stainless-Runtime-Version", fp.StainlessRuntimeVersion)
	headers.Set("X-Stainless-Package-Version", fp.StainlessPackageVersion)
	headers.Set("X-Stainless-Runtime", "node")
	headers.Set("X-Stainless-Lang", "js")
	headers.Set("X-Stainless-Arch", mapStainlessArch())
	headers.Set("X-Stainless-Os", mapStainlessOS())
	headers.Set("X-Stainless-Timeout", fp.StainlessTimeout)
	if stream {
		headers.Set("Accept", "text/event-stream")
	} else {
		headers.Set("Accept", "application/json")
	}
	for key, value := range fp.CustomHeaders {
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if key != "" && value != "" && !isClaudeFingerprintRuntimeBlockedHeader(key) {
			headers.Set(key, value)
		}
	}
}

func mergeClaudeBetaHeader(base string, extraBetas []string) string {
	seen := make(map[string]bool)
	var out []string
	add := func(raw string) {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part != "" && !seen[part] {
				seen[part] = true
				out = append(out, part)
			}
		}
	}
	add(base)
	for _, beta := range extraBetas {
		add(beta)
	}
	if !seen["oauth-2025-04-20"] {
		out = append([]string{"oauth-2025-04-20"}, out...)
	}
	return strings.Join(out, ",")
}

func applyClaudeIdentityFingerprintPayload(auth *cliproxyauth.Auth, payload []byte, fp config.ClaudeIdentityFingerprintConfig, sessionID string) []byte {
	payload = applyClaudeFingerprintSystem(payload, fp)
	userID, err := json.Marshal(claudeFingerprintUserID{
		DeviceID:    claudeFingerprintDeviceID(auth, fp),
		AccountUUID: claudeFingerprintAccountUUID(auth),
		SessionID:   sessionID,
	})
	if err == nil {
		payload, _ = sjson.SetBytes(payload, "metadata.user_id", string(userID))
	}
	return payload
}

// claudeCodeIdentityText is the system line the identity fingerprint prepends,
// with a cache_control breakpoint of its own.
const claudeCodeIdentityText = "You are Claude Code, Anthropic's official CLI for Claude."

func applyClaudeFingerprintSystem(payload []byte, fp config.ClaudeIdentityFingerprintConfig) []byte {
	system := gjson.GetBytes(payload, "system")
	billing := buildClaudeBillingHeader(payload, fp)
	isBilling := func(text string) bool {
		return text == billing || isClaudeFingerprintBillingText(text)
	}
	remaining := make([]map[string]any, 0)
	var identityCacheControl any
	hasIdentityCacheControl := false
	appendText := func(text string, cache bool) {
		if text == "" || isBilling(text) || isClaudeFingerprintPrefixText(text) {
			return
		}
		block := map[string]any{"type": "text", "text": text}
		if cache {
			block["cache_control"] = map[string]string{"type": "ephemeral"}
		}
		remaining = append(remaining, block)
	}
	if system.IsArray() {
		for _, item := range system.Array() {
			text := item.Get("text").String()
			if item.Get("type").String() == "text" && item.Get("text").Type == gjson.String &&
				(isBilling(text) || isClaudeFingerprintPrefixText(text)) {
				// Preserve the client's cache_control (for example ttl="1h") when it already
				// provided the Claude Code identity block instead of downgrading it to 5m.
				if !hasIdentityCacheControl &&
					strings.TrimSpace(text) == claudeCodeIdentityText &&
					item.Get("cache_control").IsObject() {
					var cc map[string]any
					if err := json.Unmarshal([]byte(item.Get("cache_control").Raw), &cc); err == nil && len(cc) > 0 {
						identityCacheControl = cc
						hasIdentityCacheControl = true
					}
				}
				continue
			}
			var block map[string]any
			if err := json.Unmarshal([]byte(item.Raw), &block); err == nil {
				remaining = append(remaining, block)
			}
		}
	} else if system.Type == gjson.String {
		appendText(system.String(), false)
	}

	if !hasIdentityCacheControl {
		identityCacheControl = map[string]string{"type": "ephemeral"}
	}
	next := []map[string]any{
		{"type": "text", "text": billing},
		{
			"type":          "text",
			"text":          claudeCodeIdentityText,
			"cache_control": identityCacheControl,
		},
	}
	next = append(next, remaining...)
	raw, err := json.Marshal(next)
	if err != nil {
		return payload
	}
	payload, _ = sjson.SetRawBytes(payload, "system", raw)
	return payload
}

func buildClaudeBillingHeader(payload []byte, fp config.ClaudeIdentityFingerprintConfig) string {
	fingerprint := computeClaudeBillingFingerprint(firstClaudeUserMessageText(payload), fp.CLIVersion)
	return fmt.Sprintf("x-anthropic-billing-header: cc_version=%s.%s; cc_entrypoint=%s;", fp.CLIVersion, fingerprint, fp.Entrypoint)
}

func firstClaudeUserMessageText(payload []byte) string {
	messages := gjson.GetBytes(payload, "messages")
	for _, msg := range messages.Array() {
		if msg.Get("role").String() != "user" {
			continue
		}
		content := msg.Get("content")
		if content.Type == gjson.String {
			return content.String()
		}
		if content.IsArray() {
			for _, block := range content.Array() {
				if block.Get("type").String() == "text" {
					return block.Get("text").String()
				}
			}
		}
	}
	return ""
}

func computeClaudeBillingFingerprint(messageText, version string) string {
	chars := []rune(messageText)
	pick := func(index int) rune {
		if index >= 0 && index < len(chars) {
			return chars[index]
		}
		return '0'
	}
	input := fmt.Sprintf("%s%c%c%c%s", claudeFingerprintSalt, pick(4), pick(7), pick(20), version)
	sum := sha256.Sum256([]byte(input))
	return hex.EncodeToString(sum[:])[:3]
}

func claudeFingerprintDeviceID(auth *cliproxyauth.Auth, fp config.ClaudeIdentityFingerprintConfig) string {
	if isClaudeFingerprintDeviceID(fp.DeviceID) {
		return strings.ToLower(fp.DeviceID)
	}
	seed := claudeFingerprintAccountUUID(auth)
	if seed == "" && auth != nil {
		seed = auth.ID
	}
	if seed == "" {
		seed = "claude-oauth"
	}
	sum := sha256.Sum256([]byte("claude-device:" + seed))
	return hex.EncodeToString(sum[:])
}

func claudeFingerprintAccountUUID(auth *cliproxyauth.Auth) string {
	if auth == nil {
		return ""
	}
	for _, key := range []string{"account_uuid", "account_id", "uuid"} {
		if auth.Metadata != nil {
			if value, ok := auth.Metadata[key].(string); ok && strings.TrimSpace(value) != "" {
				return strings.TrimSpace(value)
			}
		}
		if auth.Attributes != nil {
			if value := strings.TrimSpace(auth.Attributes[key]); value != "" {
				return value
			}
		}
	}
	return auth.ID
}

func isClaudeFingerprintDeviceID(value string) bool {
	value = strings.TrimSpace(value)
	if len(value) != 64 {
		return false
	}
	for _, r := range value {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F' {
			continue
		}
		return false
	}
	return true
}

// Recognize only complete billing lines in the known generated format.
// Unknown formats are preserved rather than risking removal of user instructions.
var claudeBillingLinePattern = regexp.MustCompile(`^x-anthropic-billing-header: cc_version=[0-9]+(?:\.[0-9]+){0,3}\.[0-9a-f]{3}; cc_entrypoint=[A-Za-z0-9_.-]+;$`)

func isClaudeFingerprintBillingText(text string) bool {
	return claudeBillingLinePattern.MatchString(strings.TrimSpace(text))
}

func isClaudeFingerprintPrefixText(text string) bool {
	return strings.TrimSpace(text) == claudeCodeIdentityText
}

func isClaudeFingerprintRuntimeBlockedHeader(key string) bool {
	key = strings.ToLower(strings.TrimSpace(key))
	if strings.HasPrefix(key, "x-stainless-") {
		return true
	}
	switch key {
	case "authorization", "content-type", "accept", "connection", "x-api-key",
		"anthropic-beta", "anthropic-version", "anthropic-dangerous-direct-browser-access",
		"user-agent", "x-app", "x-client-request-id", "x-claude-code-session-id":
		return true
	default:
		return false
	}
}
