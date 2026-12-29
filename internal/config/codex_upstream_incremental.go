package config

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strings"
	"time"
)

// Modes of codex-upstream-incremental.
const (
	// CodexUpstreamIncrementalOff leaves every Codex request on its usual
	// transport and keeps no per-conversation state.
	CodexUpstreamIncrementalOff = "off"
	// CodexUpstreamIncrementalShadow compares each request with the previous turn
	// of its conversation and records whether it could have gone out as an
	// increment, without changing what is sent.
	CodexUpstreamIncrementalShadow = "shadow"
	// CodexUpstreamIncrementalOn sends the requests of allowed API keys over a
	// websocket pinned to their conversation, carrying only what each turn adds;
	// every other request is compared as in shadow mode.
	CodexUpstreamIncrementalOn = "on"
)

const (
	// DefaultCodexUpstreamIncrementalMaxFirstRequestMB bounds the full request
	// that opens a chain over the websocket while the backend has not announced
	// its own message limit. It fits the 16 MiB the backend enforced before it
	// announced one.
	DefaultCodexUpstreamIncrementalMaxFirstRequestMB = 15
	// DefaultCodexUpstreamIncrementalMaxChains bounds the conversations that
	// keep an upstream websocket open between turns.
	DefaultCodexUpstreamIncrementalMaxChains = 256
	// DefaultCodexUpstreamIncrementalMaxChainsPerAuth bounds the open upstream
	// websockets one account carries.
	DefaultCodexUpstreamIncrementalMaxChainsPerAuth = 16
	// DefaultCodexUpstreamIncrementalIdleTimeout frees a conversation's upstream
	// websocket after this long without a turn. 98% of the gaps between turns
	// measured on 2026-11-18 were under 30 seconds.
	DefaultCodexUpstreamIncrementalIdleTimeout = 5 * time.Minute
	// DefaultCodexUpstreamIncrementalConnMaxAge retires a reused upstream
	// websocket between turns before the backend's observed 10–20 minute rolling
	// restarts/rebalances (close 1012 / close 1000 / close 1006, 2026-12-01..04).
	DefaultCodexUpstreamIncrementalConnMaxAge = 8 * time.Minute
	// MaxCodexUpstreamIncrementalConnMaxAge caps operator overrides below the
	// ChatGPT backend's 60-minute hard websocket connection limit.
	MaxCodexUpstreamIncrementalConnMaxAge = 55 * time.Minute
	// DefaultCodexUpstreamIncrementalConnMaxTurns retires a reused upstream
	// websocket between turns after this many incremental turns so long coding
	// sessions rotate cleanly instead of riding one socket for 100+ turns.
	DefaultCodexUpstreamIncrementalConnMaxTurns = 20
)

// CodexUpstreamIncrementalConfig controls incremental requests to the Codex
// upstream (codex-upstream-incremental).
//
// Over HTTP a Codex request carries the whole conversation every turn, and with
// store=false so does the request this relay sends on: screenshots included,
// the same bytes leave the relay's egress every turn (94% of them repeats on
// 2026-11-18). On one upstream websocket the backend keeps the last response in
// memory, so a turn can send only its new input plus previous_response_id. The
// relay does that comparison itself, so clients that resend everything (HTTP
// Responses, Chat Completions) benefit without changing anything.
type CodexUpstreamIncrementalConfig struct {
	// Mode is off (the default), shadow or on; see the constants above.
	Mode string `yaml:"mode,omitempty" json:"mode,omitempty"`
	// AllowKeys limits "on" to these downstream API keys; requests of any other
	// key are only compared, as in shadow mode. Empty means every key. Entries
	// are the key itself or "sha256:" followed by the hex SHA-256 of the key,
	// which keeps the key out of the config file.
	AllowKeys []string `yaml:"allow-keys,omitempty" json:"allow-keys,omitempty"`
	// MaxFirstRequestMB caps the full request that starts a chain over the
	// websocket; larger ones go over HTTP. 0 means the limit the backend
	// announces on the handshake, or 15 while it announces none. An announced
	// limit below this value wins.
	MaxFirstRequestMB int `yaml:"max-first-request-mb,omitempty" json:"max-first-request-mb,omitempty"`
	// MaxFirstRequestExemptKeys are downstream API keys, written as in AllowKeys,
	// that MaxFirstRequestMB does not apply to: their requests go by the
	// announced limit. For trying large requests on one key before every key.
	MaxFirstRequestExemptKeys []string `yaml:"max-first-request-exempt-keys,omitempty" json:"max-first-request-exempt-keys,omitempty"`
	// MaxChains caps the conversations holding an upstream websocket; 0 means
	// the default (256).
	MaxChains int `yaml:"max-chains,omitempty" json:"max-chains,omitempty"`
	// MaxChainsPerAuth caps the upstream websockets one account holds; 0 means
	// the default (16).
	MaxChainsPerAuth int `yaml:"max-chains-per-auth,omitempty" json:"max-chains-per-auth,omitempty"`
	// IdleTimeoutSeconds closes a conversation's upstream websocket after this
	// long without a turn; 0 means the default (300).
	IdleTimeoutSeconds int `yaml:"idle-timeout-seconds,omitempty" json:"idle-timeout-seconds,omitempty"`
	// ConnMaxAgeSeconds retires an upstream websocket between turns once it
	// reaches this age (with slight per-connection jitter to stagger rotations);
	// 0 means the default (480 / 8m), capped at 3300 (55m).
	ConnMaxAgeSeconds int `yaml:"conn-max-age-seconds,omitempty" json:"conn-max-age-seconds,omitempty"`
	// ConnMaxTurns retires an upstream websocket between turns after this many
	// incremental turns; 0 means the default (20).
	ConnMaxTurns int `yaml:"conn-max-turns,omitempty" json:"conn-max-turns,omitempty"`
}

// CodexUpstreamIncrementalMode returns the configured mode, off for anything it
// does not recognise.
func (c *Config) CodexUpstreamIncrementalMode() string {
	if c == nil {
		return CodexUpstreamIncrementalOff
	}
	switch mode := strings.ToLower(strings.TrimSpace(c.CodexUpstreamIncremental.Mode)); mode {
	case CodexUpstreamIncrementalShadow, CodexUpstreamIncrementalOn:
		return mode
	default:
		return CodexUpstreamIncrementalOff
	}
}

// CodexUpstreamIncrementalAllowsKey reports whether requests of this downstream
// API key may use the incremental websocket transport in "on" mode.
func (c *Config) CodexUpstreamIncrementalAllowsKey(apiKey string) bool {
	if c == nil {
		return false
	}
	return allowKeyMatches(c.CodexUpstreamIncremental.AllowKeys, apiKey)
}

// allowKeyMatches reports whether apiKey matches an allow-keys list. An empty
// list allows every key (including an empty one); non-empty entries match
// either verbatim or as "sha256:" followed by the hex SHA-256 of the key.
func allowKeyMatches(entries []string, apiKey string) bool {
	if len(entries) == 0 {
		return true
	}
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return false
	}
	var digest string
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if hexDigest, ok := strings.CutPrefix(entry, "sha256:"); ok {
			if digest == "" {
				sum := sha256.Sum256([]byte(apiKey))
				digest = hex.EncodeToString(sum[:])
			}
			if subtle.ConstantTimeCompare([]byte(strings.ToLower(strings.TrimSpace(hexDigest))), []byte(digest)) == 1 {
				return true
			}
			continue
		}
		if subtle.ConstantTimeCompare([]byte(entry), []byte(apiKey)) == 1 {
			return true
		}
	}
	return false
}

// CodexUpstreamIncrementalMaxFirstRequestBytes returns the operator's bound on
// the full request that may open a chain over the websocket for this downstream
// API key, 0 when only the backend's own limit applies.
func (c *Config) CodexUpstreamIncrementalMaxFirstRequestBytes(apiKey string) int {
	if c == nil || c.CodexUpstreamIncremental.MaxFirstRequestMB <= 0 {
		return 0
	}
	if exempt := c.CodexUpstreamIncremental.MaxFirstRequestExemptKeys; len(exempt) > 0 && allowKeyMatches(exempt, apiKey) {
		return 0
	}
	return c.CodexUpstreamIncremental.MaxFirstRequestMB << 20
}

// CodexUpstreamIncrementalMaxChains returns how many conversations may hold an
// upstream websocket at once.
func (c *Config) CodexUpstreamIncrementalMaxChains() int {
	if c != nil && c.CodexUpstreamIncremental.MaxChains > 0 {
		return c.CodexUpstreamIncremental.MaxChains
	}
	return DefaultCodexUpstreamIncrementalMaxChains
}

// CodexUpstreamIncrementalMaxChainsPerAuth returns how many upstream websockets
// one account may hold.
func (c *Config) CodexUpstreamIncrementalMaxChainsPerAuth() int {
	if c != nil && c.CodexUpstreamIncremental.MaxChainsPerAuth > 0 {
		return c.CodexUpstreamIncremental.MaxChainsPerAuth
	}
	return DefaultCodexUpstreamIncrementalMaxChainsPerAuth
}

// CodexUpstreamIncrementalIdleTimeout returns how long a conversation keeps its
// upstream websocket between turns.
func (c *Config) CodexUpstreamIncrementalIdleTimeout() time.Duration {
	if c != nil && c.CodexUpstreamIncremental.IdleTimeoutSeconds > 0 {
		return time.Duration(c.CodexUpstreamIncremental.IdleTimeoutSeconds) * time.Second
	}
	return DefaultCodexUpstreamIncrementalIdleTimeout
}

// CodexUpstreamIncrementalConnMaxAge returns the maximum age of an upstream
// incremental websocket before it is proactively rotated between turns.
func (c *Config) CodexUpstreamIncrementalConnMaxAge() time.Duration {
	if c != nil && c.CodexUpstreamIncremental.ConnMaxAgeSeconds > 0 {
		age := time.Duration(c.CodexUpstreamIncremental.ConnMaxAgeSeconds) * time.Second
		if age > MaxCodexUpstreamIncrementalConnMaxAge {
			return MaxCodexUpstreamIncrementalConnMaxAge
		}
		return age
	}
	return DefaultCodexUpstreamIncrementalConnMaxAge
}

// CodexUpstreamIncrementalConnMaxTurns returns the maximum incremental turns
// sent on one upstream websocket before it is proactively rotated between turns.
func (c *Config) CodexUpstreamIncrementalConnMaxTurns() int {
	if c != nil && c.CodexUpstreamIncremental.ConnMaxTurns > 0 {
		return c.CodexUpstreamIncremental.ConnMaxTurns
	}
	return DefaultCodexUpstreamIncrementalConnMaxTurns
}
