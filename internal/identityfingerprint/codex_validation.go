package identityfingerprint

import (
	"regexp"
	"strconv"
	"strings"
)

const (
	// MinCodexFingerprintVersion is the lowest Codex client version accepted for
	// identity learning and outbound replay.
	//
	// Third-party wrappers frequently spoof ancient versions such as
	// `codex_cli_rs/0.80.0 (Windows 15.7.2; x86_64) Terminal`. Learning such a
	// profile poisons an account under `cli_preferred`, overriding genuine
	// Codex Desktop traffic with a synthetic identity that triggers upstream
	// session revocation.
	MinCodexFingerprintVersion = "0.100.0"

	minPlausibleWindowsMajor = 6
	maxPlausibleWindowsMajor = 11
)

var codexWindowsVersionRe = regexp.MustCompile(`(?i)\bwindows(?:\s+nt)?\s+([0-9]+)(?:\.[0-9]+)*\b`)

// ValidateCodexClientIdentity checks whether a Codex User-Agent/version pair
// looks like a plausible official Codex client rather than a spoofed or
// ancient third-party wrapper.
//
// It returns (true, "") when accepted, or (false, reason) when rejected.
func ValidateCodexClientIdentity(userAgent, version string) (bool, string) {
	ua := strings.TrimSpace(userAgent)
	if ua != "" && HasImpossibleCodexWindowsVersion(ua) {
		return false, "untrustworthy_os_version"
	}

	effectiveVersion := strings.TrimSpace(version)
	if _, uaVersion := codexProductVersion(ua); uaVersion != "" {
		effectiveVersion = uaVersion
	}
	if effectiveVersion != "" && isCodexVersionBelowFloor(effectiveVersion, MinCodexFingerprintVersion) {
		return false, "version_below_floor"
	}
	return true, ""
}

// HasImpossibleCodexWindowsVersion reports whether ua claims a Windows major
// version outside plausible OS releases (NT 6.x through Windows 11), such as
// "Windows 15.7.2" produced by spoofing tools that splice macOS versions onto
// a Windows template.
func HasImpossibleCodexWindowsVersion(ua string) bool {
	matches := codexWindowsVersionRe.FindStringSubmatch(strings.TrimSpace(ua))
	if len(matches) < 2 {
		return false
	}
	major, err := strconv.Atoi(matches[1])
	if err != nil {
		return false
	}
	return major < minPlausibleWindowsMajor || major > maxPlausibleWindowsMajor
}

// isCodexVersionBelowFloor reports whether candidate is strictly older than
// floor, ignoring prerelease suffixes like "-alpha.13". Unparseable values
// return false so callers fail through their normal header checks.
func isCodexVersionBelowFloor(candidate, floor string) bool {
	core := stripVersionPrerelease(candidate)
	if core == "" {
		return false
	}
	candParts := parseVersionParts(core)
	floorParts := parseVersionParts(stripVersionPrerelease(floor))
	if len(candParts) == 0 || len(floorParts) == 0 {
		return false
	}
	return isNewerVersion(stripVersionPrerelease(floor), core)
}

func stripVersionPrerelease(version string) string {
	version = strings.TrimSpace(version)
	if idx := strings.IndexAny(version, "-+"); idx >= 0 {
		version = version[:idx]
	}
	return strings.TrimSpace(version)
}
