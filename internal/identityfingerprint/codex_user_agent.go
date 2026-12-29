package identityfingerprint

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/codexclientver"
)

// A Codex User-Agent names the client, the machine and, for most clients, the
// app around it:
//
//	Codex Desktop/0.180.0-alpha.5.1 (Mac OS 15.6.1; arm64) unknown (Codex Desktop; 26.1218.102019)
//	codex_exec/0.179.0 (Mac OS 27.2.1; arm64) unknown (codex_exec; 0.179.0)
//	codex_cli_rs/0.144.1 (Mac OS 26.5.2; arm64) iTerm.app/3.6.9
//
// The groups are: client and version, machine with its terminal, app name, app
// version.
var codexUserAgentRe = regexp.MustCompile(`^([^/()]+/\S+)( \([^()]*\)[^()]*?)?(?: \(([^();]+); ([^();]+)\))?$`)

type codexUserAgent struct {
	client     string
	machine    string
	app        string
	appVersion string
}

func parseCodexUserAgent(ua string) (codexUserAgent, bool) {
	groups := codexUserAgentRe.FindStringSubmatch(strings.TrimSpace(ua))
	if groups == nil {
		return codexUserAgent{}, false
	}
	return codexUserAgent{client: groups[1], machine: groups[2], app: groups[3], appVersion: groups[4]}, true
}

func (ua codexUserAgent) String() string {
	out := ua.client + ua.machine
	if ua.app != "" {
		out += " (" + ua.app + "; " + ua.appVersion + ")"
	}
	return out
}

func (ua codexUserAgent) version() string {
	return ua.client[strings.LastIndex(ua.client, "/")+1:]
}

// CodexUserAgentVersion returns the numeric client version inside a Codex
// User-Agent, or "" when it names no Codex client.
func CodexUserAgentVersion(ua string) string {
	_, version := codexProductVersion(ua)
	return version
}

// CodexUserAgentAtVersion returns ua as the same client and machine would send
// it after updating to version. A client that repeats its own version behind
// its name repeats the new one; an app version there is not the client's and
// stays. A prerelease suffix goes with the version it belonged to. ok is false
// when ua names no Codex client version to update.
func CodexUserAgentAtVersion(ua, version string) (string, bool) {
	version = strings.TrimSpace(version)
	loc := codexDesktopUARe.FindStringSubmatchIndex(ua)
	group := 1
	if loc == nil {
		loc = tokenVerRe.FindStringSubmatchIndex(ua)
		group = 2
	}
	if loc == nil || version == "" {
		return ua, false
	}
	start, end := loc[2*group], loc[1]
	previous, rest := ua[start:end], ua[end:]
	if tail := "; " + previous + ")"; strings.HasSuffix(rest, tail) {
		rest = strings.TrimSuffix(rest, tail) + "; " + version + ")"
	}
	return ua[:start] + version + rest, true
}

// CodexUserAgentAtCurrentRelease returns ua at the client version model requests
// present: its own, or the current release when its own is older. Everything
// sent for one account has to use it. Quota checks and token refreshes once
// kept the learned version while model requests of the same account were raised
// to the current one, so the account ran two client versions side by side.
func CodexUserAgentAtCurrentRelease(ua string) string {
	required := codexclientver.Required("")
	if own := CodexUserAgentVersion(ua); own != "" && codexclientver.Compare(own, required) >= 0 {
		return ua
	}
	raised, _ := CodexUserAgentAtVersion(ua, required)
	return raised
}

// codexObservationOnLearnedMachine decides what an account already known as one
// machine learns from another request, which may come from any other machine.
//
// One account serves many callers, and each caller's own computer is in its
// User-Agent. Copying the latest one made an account change computers with its
// callers: on 2026-12-29 the callers of each of five production accounts sat at
// 4 to 8 different machines and took turns 850 to 2,300 times. The account
// therefore keeps the machine it was first learned on and only moves forward to
// a newer client release. An operator who wants another machine deletes the
// profile, and the next caller defines it again.
//
// newer is false when the request teaches nothing beyond fields the record does
// not have yet.
func codexObservationOnLearnedMachine(learned *LearnedRecord, obs Observation) (merged Observation, newer bool) {
	learnedUA := learnedField(learned, FieldUserAgent)
	if learnedUA == "" {
		return obs, true
	}
	known, knownOK := parseCodexUserAgent(learnedUA)
	if plausible, _ := ValidateCodexClientIdentity(learnedUA, ""); !knownOK || !plausible {
		return obs, true
	}
	seen, seenOK := parseCodexUserAgent(obs.Fields[FieldUserAgent])
	if !seenOK || !seen.newerThan(known) {
		return obs, false
	}
	seen.machine = known.machine
	if known.app != "" && seen.app != "" {
		seen.app = known.app
	}
	fields := cloneStringMap(obs.Fields)
	fields[FieldUserAgent] = seen.String()
	obs.Fields = fields
	return obs, true
}

// fillLearnedCodexRecord notes that the account was used and adds the fields its
// record lacks. An identity learned from an HTTP request, for instance, has no
// WebSocket beta value until a WebSocket client brings one. What is already
// known does not change, the version included: it belongs to the User-Agent.
func fillLearnedCodexRecord(record *LearnedRecord, obs Observation, now time.Time) MergeResult {
	reason := "known_release_last_seen"
	for _, field := range []string{FieldCodexOriginator, FieldCodexWebsocketBeta, FieldCodexBetaFeatures} {
		value := strings.TrimSpace(obs.Fields[field])
		if value == "" || learnedField(record, field) != "" {
			continue
		}
		record.Fields[field] = value
		record.UpdatedAt = now.UTC()
		reason = "filled_missing_fields"
	}
	return MergeResult{Record: record, Changed: true, Reason: reason}
}

// newerThan orders two User-Agents of one client by release: the client version
// first, a final release after its prereleases, then the app build.
func (ua codexUserAgent) newerThan(other codexUserAgent) bool {
	core, pre, _ := strings.Cut(ua.version(), "-")
	otherCore, otherPre, _ := strings.Cut(other.version(), "-")
	if order := compareNumericParts(core, otherCore); order != 0 {
		return order > 0
	}
	if (pre == "") != (otherPre == "") {
		return pre == ""
	}
	if order := compareNumericParts(pre, otherPre); order != 0 {
		return order > 0
	}
	return compareNumericParts(ua.appVersion, other.appVersion) > 0
}

// compareNumericParts compares dotted versions by their numbers, so alpha.10
// follows alpha.9. Words are ignored.
func compareNumericParts(a, b string) int {
	left, right := numericParts(a), numericParts(b)
	for i := 0; i < len(left) || i < len(right); i++ {
		var l, r int
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		if l != r {
			if l > r {
				return 1
			}
			return -1
		}
	}
	return 0
}

func numericParts(version string) []int {
	var parts []int
	for _, part := range strings.Split(version, ".") {
		if n, err := strconv.Atoi(strings.TrimSpace(part)); err == nil {
			parts = append(parts, n)
		}
	}
	return parts
}
