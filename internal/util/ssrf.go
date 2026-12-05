package util

import (
	"errors"
	"net"
	"net/netip"
	"strings"
	"syscall"
)

// ErrBlockedPrivateAddress is returned by PublicOnlyDialControl when a dial
// target resolves to a private, loopback, link-local, CGNAT, or otherwise
// reserved IP range, or cannot be parsed as an IP address.
var ErrBlockedPrivateAddress = errors.New("address is private or internal")

var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

// blockedPrivatePrefixes is the single authoritative list of non-public IP
// ranges blocked by outbound SSRF guards across the codebase (alerting
// webhooks, payment gateways, management /api-call, proxy pool probes, and
// TLS-fingerprinted transports).
var blockedPrivatePrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // RFC 1122 "this network"
	netip.MustParsePrefix("10.0.0.0/8"),      // RFC 1918 private
	cgnatPrefix,                              // RFC 6598 CGNAT / Tailscale
	netip.MustParsePrefix("127.0.0.0/8"),     // RFC 1122 loopback
	netip.MustParsePrefix("169.254.0.0/16"),  // RFC 3927 link-local / cloud metadata
	netip.MustParsePrefix("172.16.0.0/12"),   // RFC 1918 private
	netip.MustParsePrefix("192.0.0.0/24"),    // RFC 6890 IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // RFC 5737 TEST-NET-1
	netip.MustParsePrefix("192.168.0.0/16"),  // RFC 1918 private
	netip.MustParsePrefix("198.18.0.0/15"),   // RFC 2544 benchmarking / Fake-IP
	netip.MustParsePrefix("198.51.100.0/24"), // RFC 5737 TEST-NET-2
	netip.MustParsePrefix("203.0.113.0/24"),  // RFC 5737 TEST-NET-3
	netip.MustParsePrefix("224.0.0.0/4"),     // RFC 5771 multicast
	netip.MustParsePrefix("240.0.0.0/4"),     // RFC 1112 reserved
	netip.MustParsePrefix("255.255.255.255/32"),
	netip.MustParsePrefix("::/128"),          // IPv6 unspecified
	netip.MustParsePrefix("::1/128"),         // IPv6 loopback
	netip.MustParsePrefix("64:ff9b::/96"),    // RFC 6052 NAT64 well-known
	netip.MustParsePrefix("64:ff9b:1::/48"),  // RFC 8215 NAT64 local-use
	netip.MustParsePrefix("::ffff:0:0:0/96"), // RFC 2765 IPv4-translated
	netip.MustParsePrefix("2001:db8::/32"),   // RFC 3849 documentation
	netip.MustParsePrefix("fc00::/7"),        // RFC 4193 unique local
	netip.MustParsePrefix("fe80::/10"),       // RFC 4291 link-local
	netip.MustParsePrefix("ff00::/8"),        // RFC 4291 multicast
}

// IsBlockedPrivateAddr reports whether addr is invalid or falls into a
// private, loopback, link-local, multicast, unspecified, CGNAT, Fake-IP,
// documentation, or reserved range. IPv4-mapped IPv6 addresses and zoned IPv6
// addresses are normalized before matching.
func IsBlockedPrivateAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.WithZone("").Unmap()
	if addr.IsUnspecified() || addr.IsLoopback() || addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() {
		return true
	}
	for _, prefix := range blockedPrivatePrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// IsBlockedPrivateHost reports whether rawHost (an optional host:port, bracketed
// IPv6, IP literal, or hostname) targets a local, internal, reserved, or
// ambiguous non-standard numeric host. Empty/malformed inputs fail closed by
// returning true.
func IsBlockedPrivateHost(rawHost string) bool {
	host := strings.TrimSpace(rawHost)
	if host == "" {
		return true
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]"))
	if host == "" {
		return true
	}

	// Parse literal IPs first so zoned IPv6 (fe80::1%en0) and IPv4-mapped IPv6
	// (::ffff:127.0.0.1) are evaluated via IsBlockedPrivateAddr.
	if addr, err := netip.ParseAddr(host); err == nil {
		return IsBlockedPrivateAddr(addr)
	}

	lower := strings.ToLower(strings.TrimRight(host, "."))
	if lower == "" {
		return true
	}
	// Re-check IP literals after stripping trailing dots (e.g. "127.0.0.1.").
	if addr, err := netip.ParseAddr(lower); err == nil {
		return IsBlockedPrivateAddr(addr)
	}

	if lower == "localhost" ||
		strings.HasSuffix(lower, ".localhost") ||
		strings.HasSuffix(lower, ".local") ||
		strings.HasSuffix(lower, ".internal") ||
		lower == "metadata.google.internal" {
		return true
	}

	// Reject non-standard numeric IPv4 notations (shorthand "127.1", single
	// decimal "2130706433", hex "0x7f000001", octal "0177.0.0.1") that
	// netip.ParseAddr refuses but OS resolvers or upstream proxies may accept.
	if isNonStandardNumericHost(lower) {
		return true
	}

	return false
}

func isNonStandardNumericHost(lower string) bool {
	labels := strings.Split(lower, ".")
	if len(labels) == 0 {
		return false
	}
	for _, label := range labels {
		if !isNumericIPLabel(label) {
			return false
		}
	}
	return true
}

func isNumericIPLabel(label string) bool {
	if label == "" {
		return false
	}
	if strings.HasPrefix(label, "0x") {
		if len(label) <= 2 {
			return false
		}
		for i := 2; i < len(label); i++ {
			b := label[i]
			if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f')) {
				return false
			}
		}
		return true
	}
	for i := 0; i < len(label); i++ {
		if label[i] < '0' || label[i] > '9' {
			return false
		}
	}
	return true
}

// IsPrivateOrLoopbackPeer reports whether remoteAddr parses cleanly as a
// loopback, RFC 1918 / ULA private, link-local unicast, or CGNAT
// (100.64.0.0/10) TCP peer IP.
//
// Unlike IsBlockedPrivateHost (which fails closed for outbound targets by
// returning true on empty/malformed values), this helper is used for inbound
// reverse-proxy trust decisions and fails closed by returning false whenever
// remoteAddr is empty, unparseable, or a documentation/public IP.
func IsPrivateOrLoopbackPeer(remoteAddr string) bool {
	ipStr := RemoteAddrIP(remoteAddr)
	if ipStr == "" {
		return false
	}
	addr, err := netip.ParseAddr(ipStr)
	if err != nil || !addr.IsValid() {
		return false
	}
	addr = addr.WithZone("").Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() {
		return true
	}
	return cgnatPrefix.Contains(addr)
}

func parseDialControlAddr(address string) (netip.Addr, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return netip.Addr{}, err
	}
	host = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(host), "["), "]")
	return netip.ParseAddr(host)
}

// PublicOnlyDialControlWithError builds a net.Dialer Control hook that refuses
// to connect to any invalid or non-public IP address, using buildErr to format
// caller-specific errors when provided.
func PublicOnlyDialControlWithError(buildErr func(addr netip.Addr, parseErr error) error) func(network, address string, c syscall.RawConn) error {
	return func(_, address string, _ syscall.RawConn) error {
		addr, err := parseDialControlAddr(address)
		if err != nil {
			if buildErr != nil {
				return buildErr(netip.Addr{}, err)
			}
			return ErrBlockedPrivateAddress
		}
		if IsBlockedPrivateAddr(addr) {
			if buildErr != nil {
				return buildErr(addr, nil)
			}
			return ErrBlockedPrivateAddress
		}
		return nil
	}
}

// PublicOnlyDialControl is a net.Dialer Control hook that blocks dialing
// private, loopback, link-local, CGNAT, Fake-IP, or other reserved IP ranges.
func PublicOnlyDialControl(network, address string, c syscall.RawConn) error {
	return PublicOnlyDialControlWithError(nil)(network, address, c)
}
