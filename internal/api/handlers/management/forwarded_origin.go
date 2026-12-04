package management

import (
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
)

func (h *Handler) trustedProxies() []string {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cfg == nil || len(h.cfg.TrustedProxies) == 0 {
		return nil
	}
	return append([]string(nil), h.cfg.TrustedProxies...)
}

// isTrustedForwardedPeer reports whether the direct TCP peer may supply
// X-Forwarded-Host / X-Forwarded-Proto headers. It fails closed whenever
// remoteAddr is empty or cannot be parsed as a valid IP address, trusts
// loopback/private/link-local/CGNAT peers, and honors explicit IP/CIDR entries
// configured in trustedProxies (ignoring wildcard entries).
func isTrustedForwardedPeer(remoteAddr string, trustedProxies []string) bool {
	ipStr := util.RemoteAddrIP(remoteAddr)
	if ipStr == "" {
		return false
	}
	if util.IsPrivateOrLoopbackPeer(remoteAddr) {
		return true
	}
	if len(trustedProxies) == 0 {
		return false
	}
	peerAddr, err := netip.ParseAddr(ipStr)
	if err != nil || !peerAddr.IsValid() {
		return false
	}
	peerAddr = peerAddr.WithZone("").Unmap()
	for _, raw := range trustedProxies {
		entry := strings.TrimSpace(raw)
		if entry == "" || entry == "*" {
			continue
		}
		if strings.Contains(entry, "/") {
			prefix, perr := netip.ParsePrefix(entry)
			if perr != nil || prefix.Bits() == 0 {
				continue
			}
			// Normalize IPv4-mapped IPv6 prefixes when matching unmapped peerAddr.
			if prefix.Addr().Is4In6() {
				unmapped := prefix.Addr().Unmap()
				if bits := prefix.Bits() - 96; bits > 0 {
					prefix = netip.PrefixFrom(unmapped, bits)
				}
			}
			if prefix.Contains(peerAddr) {
				return true
			}
			continue
		}
		if addr, aerr := netip.ParseAddr(entry); aerr == nil && addr.IsValid() {
			if addr.WithZone("").Unmap() == peerAddr {
				return true
			}
		}
	}
	return false
}

// trustedRequestOrigin resolves the external (scheme, host) for r, honoring
// X-Forwarded-Host and X-Forwarded-Proto only when the immediate peer is a
// trusted reverse proxy.
func trustedRequestOrigin(r *http.Request, trustedProxies []string) (string, string) {
	if r == nil {
		return "", ""
	}
	trustedProxy := isTrustedForwardedPeer(r.RemoteAddr, trustedProxies)
	host := ""
	if trustedProxy {
		host = sanitizeForwardedHost(r.Header.Get("X-Forwarded-Host"))
	}
	if host == "" {
		host = sanitizeForwardedHost(r.Host)
	}
	if host == "" {
		return "", ""
	}
	scheme := ""
	if trustedProxy {
		scheme = sanitizeForwardedScheme(r.Header.Get("X-Forwarded-Proto"))
	}
	if scheme == "" {
		if r.TLS != nil {
			scheme = "https"
		} else {
			scheme = "http"
		}
	}
	return scheme, host
}

func (h *Handler) billingBaseURLFromRequest(c *gin.Context) string {
	return billingBaseURLFromRequestWithProxies(c, h.trustedProxies())
}

func billingBaseURLFromRequest(c *gin.Context) string {
	return billingBaseURLFromRequestWithProxies(c, nil)
}

func billingBaseURLFromRequestWithProxies(c *gin.Context, trustedProxies []string) string {
	if c == nil || c.Request == nil {
		return ""
	}
	scheme, host := trustedRequestOrigin(c.Request, trustedProxies)
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}

func (h *Handler) defaultProxyCheckURL(r *http.Request) string {
	return defaultProxyCheckURLWithProxies(r, h.trustedProxies())
}

func defaultProxyCheckURL(r *http.Request) string {
	return defaultProxyCheckURLWithProxies(r, nil)
}

func defaultProxyCheckURLWithProxies(r *http.Request, trustedProxies []string) string {
	scheme, host := trustedRequestOrigin(r, trustedProxies)
	if host == "" || util.IsBlockedPrivateHost(host) {
		return defaultProxyCheckFallbackURL
	}
	return scheme + "://" + host + defaultProxyCheckPublicPath
}

func sanitizeForwardedHost(raw string) string {
	host := strings.TrimSpace(raw)
	if idx := strings.IndexByte(host, ','); idx >= 0 {
		host = strings.TrimSpace(host[:idx])
	}
	if host == "" || strings.ContainsAny(host, " \t\r\n/?#@\\") {
		return ""
	}
	parsed, err := url.Parse("http://" + host)
	if err != nil || parsed.Host != host || parsed.Hostname() == "" || parsed.User != nil {
		return ""
	}
	return host
}

func sanitizeForwardedScheme(raw string) string {
	scheme := strings.TrimSpace(raw)
	if idx := strings.IndexByte(scheme, ','); idx >= 0 {
		scheme = strings.TrimSpace(scheme[:idx])
	}
	scheme = strings.ToLower(scheme)
	if scheme == "http" || scheme == "https" {
		return scheme
	}
	return ""
}
