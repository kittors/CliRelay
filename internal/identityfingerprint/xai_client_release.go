package identityfingerprint

import (
	"regexp"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/codexclientver"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/grokclientver"
)

// xaiProductReleaseRe matches one Grok product and its release in a User-Agent:
//
//	grok-pager/1.0.106 grok-shell/1.0.106 (macos; aarch64)
var xaiProductReleaseRe = regexp.MustCompile(`(?i)(\bgrok-[a-z0-9-]+/)(\d+(?:\.\d+)+)`)

// XAIUserAgentAtCurrentRelease returns ua as the same products and machine send
// it on the current CLI release. A newer release stays as it is.
func XAIUserAgentAtCurrentRelease(ua string) string {
	return xaiProductReleaseRe.ReplaceAllStringFunc(ua, func(product string) string {
		parts := xaiProductReleaseRe.FindStringSubmatch(product)
		return parts[1] + XAIVersionAtCurrentRelease(parts[2])
	})
}

// XAIVersionAtCurrentRelease returns version, or the current CLI release when
// version is older or empty.
func XAIVersionAtCurrentRelease(version string) string {
	current := grokclientver.Current()
	if version = strings.TrimSpace(version); version != "" && codexclientver.Compare(version, current) >= 0 {
		return version
	}
	return current
}

// keepLearnedXAIIdentity decides what an account that already presents a Grok
// client learns from another caller: nothing but the client mode, when the same
// client had not sent one yet. The caller sits at a computer of its own, and an
// account that copied each of them would change computers with its callers, as
// Codex accounts did until 2026-12-30. The release needs no learning either; it
// follows the stable CLI. An operator who wants another identity clears this
// one. ok is false when the record holds nothing to keep: no Grok client, or
// one too old to be replayed.
func keepLearnedXAIIdentity(record *LearnedRecord, obs Observation, now time.Time) (MergeResult, bool) {
	if coherentXAIBundle(record, config.DefaultXAIFingerprintClientVersion) == nil {
		return MergeResult{}, false
	}
	reason := "known_client_last_seen"
	mode := strings.TrimSpace(obs.Fields[FieldXAIClientMode])
	if mode != "" && learnedField(record, FieldXAIClientMode) == "" &&
		learnedField(record, FieldUserAgent) == strings.TrimSpace(obs.Fields[FieldUserAgent]) &&
		learnedField(record, FieldXAIClientIdentifier) == strings.TrimSpace(obs.Fields[FieldXAIClientIdentifier]) {
		record.Fields[FieldXAIClientMode] = mode
		record.UpdatedAt = now.UTC()
		reason = "filled_missing_fields"
	}
	return MergeResult{Record: record, Changed: true, Reason: reason}, true
}
