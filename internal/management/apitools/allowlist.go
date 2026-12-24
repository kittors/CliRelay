package apitools

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	log "github.com/sirupsen/logrus"
)

// APICallAllowEnvVar configures the opt-in intranet allow-list for the
// management /api-call SSRF guard. Empty disables the allow-list entirely.
const APICallAllowEnvVar = "CLIRELAY_API_CALL_ALLOW"

var (
	// Additional cloud instance metadata endpoints outside link-local
	// 169.254.0.0/16 / fe80::/10 that must never be unlocked by broad CIDRs or
	// hostnames.
	extraExactIPOnlyAddrs = map[netip.Addr]struct{}{
		netip.MustParseAddr("100.100.100.200"):    {}, // Alibaba Cloud ECS metadata
		netip.MustParseAddr("fd00:ec2::254"):      {}, // AWS EC2 IMDSv2 IPv6
		netip.MustParseAddr("fd00:ec2::23"):       {}, // AWS EKS Pod Identity Agent IPv6
		netip.MustParseAddr("fd20:ce::254"):       {}, // GCP Compute Engine metadata IPv6
		netip.MustParseAddr("fd00:c1::a9fe:a9fe"): {}, // Oracle Cloud Infrastructure IMDS IPv6
		netip.MustParseAddr("fd00:a9fe:a9fe::1"):  {}, // Linode / Akamai metadata IPv6
		netip.MustParseAddr("fd00:42::42"):        {}, // Scaleway Instance Metadata IPv6
	}

	// NAT64 and IPv4-translated IPv6 prefixes can embed loopback or metadata
	// IPv4 addresses (e.g. 64:ff9b::a9fe:a9fe, 64:ff9b::7f00:1), so require
	// exact bare IP entries for every address inside them.
	exactIPOnlyPrefixes = []netip.Prefix{
		netip.MustParsePrefix("64:ff9b::/96"),     // RFC 6052 NAT64 well-known
		netip.MustParsePrefix("64:ff9b:1::/48"),   // RFC 8215 NAT64 local-use
		netip.MustParsePrefix("::ffff:0:0:0/96"),  // RFC 2765 IPv4-translated
	}

	apiCallAllowlistMu      sync.RWMutex
	apiCallAllowlistRaw     string
	apiCallAllowlistLoaded  bool
	apiCallAllowlistCurrent *apiCallAllowlist
)

type apiCallAllowlistInvalid struct {
	entry  string
	reason string
}

type apiCallAllowlist struct {
	raw     string
	hosts   map[string]struct{}
	ips     map[netip.Addr]struct{}
	cidrs   []netip.Prefix
	invalid []apiCallAllowlistInvalid
}

type apiCallAllowResult struct {
	matched bool
	rule    string
	addrs   []netip.Addr
}

func (a *apiCallAllowlist) isEmpty() bool {
	return a == nil || (len(a.hosts) == 0 && len(a.ips) == 0 && len(a.cidrs) == 0)
}

func (a *apiCallAllowlist) matchHost(normHost string) (string, bool) {
	if a == nil || normHost == "" {
		return "", false
	}
	if _, ok := a.hosts[normHost]; ok {
		return normHost, true
	}
	return "", false
}

// canDeferBlockedHostToCIDR reports whether a .internal/.local hostname may
// proceed to DNS resolution so CIDR rules can evaluate its resolved IPs.
// localhost, metadata.google.internal, and non-standard numeric hosts stay
// blocked before DNS lookup, and resolved IPs still obey requiresExactIPAllow.
func canDeferBlockedHostToCIDR(normHost string, allowlist *apiCallAllowlist) bool {
	if allowlist == nil || len(allowlist.cidrs) == 0 || normHost == "" {
		return false
	}
	if normHost == "localhost" ||
		strings.HasSuffix(normHost, ".localhost") ||
		normHost == "metadata.google.internal" ||
		strings.HasSuffix(normHost, ".metadata.google.internal") {
		return false
	}
	if !strings.HasSuffix(normHost, ".internal") && !strings.HasSuffix(normHost, ".local") {
		return false
	}
	_, invalidReason := validateAllowlistHostname(normHost)
	return invalidReason == ""
}

func (a *apiCallAllowlist) matchAddr(addr netip.Addr) (string, bool) {
	if a == nil || !addr.IsValid() {
		return "", false
	}
	unmapped := addr.WithZone("").Unmap()
	if _, ok := a.ips[unmapped]; ok {
		return unmapped.String(), true
	}
	if requiresExactIPAllow(unmapped) {
		return "", false
	}
	for _, prefix := range a.cidrs {
		if prefix.Contains(unmapped) {
			return prefix.String(), true
		}
	}
	return "", false
}

// requiresExactIPAllow reports addresses that are never unlocked by a CIDR
// (even /32 or /128) or a hostname match. Loopback, unspecified, link-local
// (covering 169.254.169.254 and fe80::/10), NAT64 / IPv4-translated prefixes,
// and known cloud metadata endpoints must be listed individually as bare IP
// literals.
func requiresExactIPAllow(addr netip.Addr) bool {
	addr = addr.WithZone("").Unmap()
	if !addr.IsValid() {
		return true
	}
	if addr.IsLoopback() || addr.IsUnspecified() || addr.IsLinkLocalUnicast() {
		return true
	}
	if _, extra := extraExactIPOnlyAddrs[addr]; extra {
		return true
	}
	for _, prefix := range exactIPOnlyPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func normalizeAllowlistHost(raw string) string {
	host := strings.TrimSpace(raw)
	host = strings.TrimRight(host, ".")
	return strings.ToLower(host)
}

func parseAllowlistIPLiteral(entry string) (netip.Addr, bool, string) {
	candidate := entry
	if strings.HasPrefix(candidate, "[") && strings.HasSuffix(candidate, "]") {
		inner := candidate[1 : len(candidate)-1]
		if !strings.Contains(inner, ":") {
			return netip.Addr{}, false, "invalid bracketed IPv6 literal"
		}
		candidate = inner
	}
	if strings.Contains(candidate, "%") {
		return netip.Addr{}, true, "IPv6 zone identifiers are not allowed"
	}
	if addr, err := netip.ParseAddr(candidate); err == nil {
		return addr.WithZone("").Unmap(), true, ""
	}
	trimmed := strings.TrimRight(candidate, ".")
	if trimmed != candidate && trimmed != "" {
		if addr, err := netip.ParseAddr(trimmed); err == nil {
			return addr.WithZone("").Unmap(), true, ""
		}
	}
	return netip.Addr{}, false, ""
}

func validateAllowlistHostname(entry string) (string, string) {
	lower := normalizeAllowlistHost(entry)
	if lower == "" {
		return "", "empty hostname"
	}
	if len(lower) > 253 {
		return "", "hostname exceeds 253 characters"
	}
	if strings.Contains(lower, "://") {
		return "", "scheme is not allowed (use host, IP, or CIDR)"
	}
	if strings.Contains(lower, "*") {
		return "", "wildcards are not allowed"
	}
	if strings.ContainsAny(lower, " \t\r\n:?#\\@%[]") {
		return "", "contains disallowed character (port, path, query, zone, or whitespace)"
	}
	labels := strings.Split(lower, ".")
	allNumeric := true
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return "", "hostname label length must be between 1 and 63"
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return "", "hostname label cannot start or end with '-'"
		}
		labelNumeric := true
		isHex := strings.HasPrefix(label, "0x") && len(label) > 2
		for i := 0; i < len(label); i++ {
			b := label[i]
			isDigit := b >= '0' && b <= '9'
			isAlpha := b >= 'a' && b <= 'z'
			isHexChar := isDigit || (b >= 'a' && b <= 'f')
			if !isDigit && !isAlpha && b != '-' {
				return "", "hostname contains invalid character"
			}
			if isHex {
				if i >= 2 && !isHexChar {
					labelNumeric = false
				}
			} else if !isDigit {
				labelNumeric = false
			}
		}
		if !labelNumeric {
			allNumeric = false
		}
	}
	if allNumeric {
		return "", "non-standard numeric IP notation is not allowed"
	}
	return lower, ""
}

func parseAPICallAllowlist(raw string) *apiCallAllowlist {
	parsed := &apiCallAllowlist{
		raw:   raw,
		hosts: make(map[string]struct{}),
		ips:   make(map[netip.Addr]struct{}),
	}
	if strings.TrimSpace(raw) == "" {
		return parsed
	}
	for _, segment := range strings.Split(raw, ",") {
		entry := strings.TrimSpace(segment)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			if strings.Contains(entry, "://") {
				parsed.invalid = append(parsed.invalid, apiCallAllowlistInvalid{entry: entry, reason: "scheme is not allowed (use host, IP, or CIDR)"})
				continue
			}
			if strings.Contains(entry, "%") {
				parsed.invalid = append(parsed.invalid, apiCallAllowlistInvalid{entry: entry, reason: "IPv6 zone identifiers are not allowed"})
				continue
			}
			prefix, err := netip.ParsePrefix(entry)
			if err != nil || !prefix.IsValid() || !prefix.Addr().IsValid() {
				reason := "invalid CIDR prefix"
				if err != nil {
					reason = err.Error()
				}
				parsed.invalid = append(parsed.invalid, apiCallAllowlistInvalid{entry: entry, reason: reason})
				continue
			}
			if prefix.Addr().Is4In6() {
				bits := prefix.Bits() - 96
				if bits < 0 {
					parsed.invalid = append(parsed.invalid, apiCallAllowlistInvalid{entry: entry, reason: "IPv4-mapped IPv6 CIDR prefix length must be >= 96"})
					continue
				}
				prefix = netip.PrefixFrom(prefix.Addr().Unmap(), bits)
			}
			parsed.cidrs = append(parsed.cidrs, prefix.Masked())
			continue
		}
		if addr, matched, reason := parseAllowlistIPLiteral(entry); matched {
			if reason != "" {
				parsed.invalid = append(parsed.invalid, apiCallAllowlistInvalid{entry: entry, reason: reason})
				continue
			}
			parsed.ips[addr] = struct{}{}
			continue
		}
		host, reason := validateAllowlistHostname(entry)
		if reason != "" {
			parsed.invalid = append(parsed.invalid, apiCallAllowlistInvalid{entry: entry, reason: reason})
			continue
		}
		parsed.hosts[host] = struct{}{}
	}
	return parsed
}

func logInvalidAllowlistEntries(parsed *apiCallAllowlist) {
	if parsed == nil {
		return
	}
	for _, inv := range parsed.invalid {
		log.WithFields(log.Fields{
			"env":    APICallAllowEnvVar,
			"entry":  inv.entry,
			"reason": inv.reason,
		}).Warn("ignoring invalid CLIRELAY_API_CALL_ALLOW entry")
	}
}

func loadAPICallAllowlist(forceReload bool) *apiCallAllowlist {
	raw := os.Getenv(APICallAllowEnvVar)
	if !forceReload {
		apiCallAllowlistMu.RLock()
		if apiCallAllowlistLoaded && apiCallAllowlistRaw == raw {
			cached := apiCallAllowlistCurrent
			apiCallAllowlistMu.RUnlock()
			return cached
		}
		apiCallAllowlistMu.RUnlock()
	}

	parsed := parseAPICallAllowlist(raw)
	apiCallAllowlistMu.Lock()
	apiCallAllowlistRaw = raw
	apiCallAllowlistLoaded = true
	apiCallAllowlistCurrent = parsed
	apiCallAllowlistMu.Unlock()

	logInvalidAllowlistEntries(parsed)
	return parsed
}

// LogAPICallAllowlistStartup parses CLIRELAY_API_CALL_ALLOW, warns for each
// invalid entry, and logs a single startup summary line.
func LogAPICallAllowlistStartup() {
	parsed := loadAPICallAllowlist(true)
	if parsed.isEmpty() && len(parsed.invalid) == 0 {
		log.WithFields(log.Fields{
			"env":     APICallAllowEnvVar,
			"enabled": false,
		}).Info("management api-call allow-list disabled (CLIRELAY_API_CALL_ALLOW is empty)")
		return
	}
	log.WithFields(log.Fields{
		"env":       APICallAllowEnvVar,
		"enabled":   !parsed.isEmpty(),
		"hostnames": len(parsed.hosts),
		"ips":       len(parsed.ips),
		"cidrs":     len(parsed.cidrs),
		"ignored":   len(parsed.invalid),
		"scope":     "system_tenant_only",
	}).Info("management api-call allow-list configured")
}

func (s *Service) effectiveAPICallAllowlist() *apiCallAllowlist {
	if s == nil || s.tenantID != identity.SystemTenantID {
		return nil
	}
	parsed := loadAPICallAllowlist(false)
	if parsed.isEmpty() {
		return nil
	}
	return parsed
}

func logAPICallAllowlistHit(tenantID, method string, parsedURL *url.URL, res apiCallAllowResult, isRedirect bool) {
	scheme := ""
	host := ""
	if parsedURL != nil {
		scheme = strings.ToLower(strings.TrimSpace(parsedURL.Scheme))
		host = normalizeAllowlistHost(parsedURL.Hostname())
	}
	ips := make([]string, 0, len(res.addrs))
	for _, addr := range res.addrs {
		ips = append(ips, addr.String())
	}
	// Never log headers, query strings, request bodies, or credentials here.
	log.WithFields(log.Fields{
		"tenant_id":    tenantID,
		"method":       method,
		"scheme":       scheme,
		"host":         host,
		"ips":          strings.Join(ips, ","),
		"matched_rule": res.rule,
		"redirect":     isRedirect,
	}).Warn("management api-call allowed by CLIRELAY_API_CALL_ALLOW")
}

type apiCallPinState struct {
	mu    sync.RWMutex
	hosts map[string][]netip.Addr
}

func newAPICallPinState() *apiCallPinState {
	return &apiCallPinState{hosts: make(map[string][]netip.Addr)}
}

func (p *apiCallPinState) set(rawHost string, addrs []netip.Addr) {
	if p == nil || len(addrs) == 0 {
		return
	}
	normHost := normalizeAllowlistHost(rawHost)
	if normHost == "" {
		return
	}
	copied := make([]netip.Addr, len(addrs))
	for i, addr := range addrs {
		copied[i] = addr.WithZone("").Unmap()
	}
	p.mu.Lock()
	p.hosts[normHost] = copied
	p.mu.Unlock()
}

func (p *apiCallPinState) lookup(rawHost string) []netip.Addr {
	if p == nil {
		return nil
	}
	normHost := normalizeAllowlistHost(rawHost)
	if normHost == "" {
		return nil
	}
	p.mu.RLock()
	addrs := p.hosts[normHost]
	p.mu.RUnlock()
	return addrs
}

func (p *apiCallPinState) allowsAddr(rawHost string, addr netip.Addr) bool {
	unmapped := addr.WithZone("").Unmap()
	for _, pinned := range p.lookup(rawHost) {
		if pinned == unmapped {
			return true
		}
	}
	return false
}

func newPinnedAPICallTransport(sdkCfg *config.SDKConfig, pinState *apiCallPinState) *http.Transport {
	preferIPv4 := sdkCfg != nil && sdkCfg.PreferIPv4
	transport := util.NewDefaultTransport(preferIPv4)
	// Direct pinned probes must never inherit HTTP_PROXY/HTTPS_PROXY from the
	// environment, and must never re-resolve hostnames during dialing.
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, _ string, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, &apiCallURLBlockError{
				Code:    "blocked_private_address",
				Message: "出于安全策略，已拦截对无效地址的直连请求",
			}
		}
		addrs := pinState.lookup(host)
		if len(addrs) == 0 {
			return nil, &apiCallURLBlockError{
				Code:    "blocked_private_address",
				Message: fmt.Sprintf("出于安全策略，已拦截对未完成预检校验地址 %q 的直连请求", host),
				Host:    host,
			}
		}
		ordered := orderPinnedAddrs(addrs, preferIPv4)
		var lastErr error
		for _, ip := range ordered {
			dialer := &net.Dialer{
				Timeout:   util.DefaultHTTPDialTimeout,
				KeepAlive: 30 * time.Second,
				Control: func(_, dialAddr string, _ syscall.RawConn) error {
					target, parseErr := parseDialAddr(dialAddr)
					if parseErr != nil || !pinState.allowsAddr(host, target) {
						return &apiCallURLBlockError{
							Code:    "blocked_private_address",
							Message: fmt.Sprintf("出于安全策略，已拦截偏离预检解析结果的直连地址 %q", dialAddr),
							Host:    host,
						}
					}
					return nil
				},
			}
			network := "tcp"
			if preferIPv4 && ip.Is4() {
				network = "tcp4"
				dialer.LocalAddr = &net.TCPAddr{IP: net.IPv4zero}
			}
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
	util.ApplyTLSConfig(transport, sdkCfg)
	return transport
}

func orderPinnedAddrs(addrs []netip.Addr, preferIPv4 bool) []netip.Addr {
	if !preferIPv4 {
		return addrs
	}
	v4 := make([]netip.Addr, 0, len(addrs))
	v6 := make([]netip.Addr, 0, len(addrs))
	for _, addr := range addrs {
		if addr.Is4() {
			v4 = append(v4, addr)
		} else {
			v6 = append(v6, addr)
		}
	}
	if len(v4) == 0 {
		return addrs
	}
	return append(v4, v6...)
}

func parseDialAddr(address string) (netip.Addr, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return netip.Addr{}, err
	}
	host = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(host), "["), "]")
	return netip.ParseAddr(host)
}
