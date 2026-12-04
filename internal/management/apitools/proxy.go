package apitools

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/errclassify"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/tlsfingerprint"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// Management probes must reuse transports by proxy/TLS config. Creating a new
// proxy transport per /api-call burns keep-alive pools and multiplies fds.
const maxManagementTransportEntries = 64

type managementTransportKey struct {
	profile            string
	proxyURL           string
	preferIPv4         bool
	insecureSkipVerify bool
	caCert             string
	// caCertStat changes when the bundle on disk is replaced. Both transport
	// kinds read it once at construction, so without this a rotated bundle
	// would keep being served by a transport pinned to the old trust root.
	caCertStat string
}

type managementTransportEntry struct {
	transport *http.Transport
	lastUsed  time.Time
}

var (
	managementTransportMu    sync.Mutex
	managementTransportCache = map[managementTransportKey]*managementTransportEntry{}
)

func newManagementTransportKey(proxyStr string, sdkCfg *config.SDKConfig) managementTransportKey {
	key := managementTransportKey{proxyURL: strings.TrimSpace(proxyStr)}
	if sdkCfg != nil {
		key.preferIPv4 = sdkCfg.PreferIPv4
		key.insecureSkipVerify = sdkCfg.InsecureSkipVerify
		key.caCert = strings.TrimSpace(sdkCfg.CACert)
		key.caCertStat = util.CACertStatFingerprint(key.caCert)
	}
	return key
}

func (s *Service) AuthByIndex(authIndex string) *coreauth.Auth {
	authIndex = strings.TrimSpace(authIndex)
	if authIndex == "" || s == nil || s.authManager == nil {
		return nil
	}
	auths := s.authManager.ListForTenant(s.tenantID)
	for _, auth := range auths {
		if auth == nil {
			continue
		}
		auth.EnsureIndex()
		if auth.Index == authIndex {
			return auth
		}
	}
	return nil
}

func (s *Service) APICallTransport(auth *coreauth.Auth) http.RoundTripper {
	return s.APICallTransportForURL(auth, nil)
}

type failClosedManagementTransport struct {
	err error
}

func (t failClosedManagementTransport) RoundTrip(_ *http.Request) (*http.Response, error) {
	return nil, t.err
}

func (s *Service) resolveProxyURLStrict(auth *coreauth.Auth) (string, error) {
	proxyID := ""
	fallbackURL := ""
	if auth != nil {
		proxyID = auth.ProxyID
		fallbackURL = auth.ProxyURL
	}
	if s != nil && s.cfg != nil {
		resolved, err := s.cfg.ResolveBoundProxyURL(proxyID, fallbackURL)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(resolved), nil
	}
	if strings.TrimSpace(proxyID) != "" && strings.TrimSpace(fallbackURL) == "" {
		return "", fmt.Errorf("%w: proxy_id %q (config unavailable)", config.ErrBoundProxyUnavailable, config.NormalizeProxyID(proxyID))
	}
	return strings.TrimSpace(fallbackURL), nil
}

func (s *Service) resolveProxyURL(auth *coreauth.Auth) string {
	resolved, err := s.resolveProxyURLStrict(auth)
	if err != nil {
		return ""
	}
	return resolved
}

// HasExplicitProxy reports whether outbound requests for auth are routed
// through an explicitly configured HTTP/SOCKS egress proxy (so domain DNS
// resolution is performed by the proxy rather than the host resolver).
func (s *Service) HasExplicitProxy(auth *coreauth.Auth) bool {
	proxyStr := s.resolveProxyURL(auth)
	if proxyStr == "" {
		return false
	}
	parsed, err := url.Parse(proxyStr)
	if err != nil || strings.TrimSpace(parsed.Scheme) == "" || strings.TrimSpace(parsed.Host) == "" {
		return false
	}
	return true
}

// ResolveProxyContext returns non-sensitive proxy metadata (ID, name, masked
// scheme://host:port) for error classification without ever exposing credentials.
func (s *Service) ResolveProxyContext(auth *coreauth.Auth) errclassify.Context {
	var ctx errclassify.Context
	if auth != nil {
		ctx.Provider = strings.TrimSpace(auth.Provider)
		if id := config.NormalizeProxyID(auth.ProxyID); id != "" {
			ctx.ProxyID = id
			ctx.UsingProxy = true
			if s != nil && s.cfg != nil {
				if entry := s.cfg.FindProxyPoolEntry(id); entry != nil {
					ctx.ProxyName = strings.TrimSpace(entry.Name)
					ctx.ProxyEndpoint = errclassify.MaskURL(entry.URL)
				}
			}
		}
	}
	if resolved, err := s.resolveProxyURLStrict(auth); err == nil && resolved != "" {
		ctx.UsingProxy = true
		if ctx.ProxyEndpoint == "" {
			ctx.ProxyEndpoint = errclassify.MaskURL(resolved)
		}
	}
	return ctx
}

func (s *Service) APICallTransportForURL(auth *coreauth.Auth, targetURL *url.URL) http.RoundTripper {
	proxyStr, errProxy := s.resolveProxyURLStrict(auth)
	if errProxy != nil {
		return failClosedManagementTransport{err: errProxy}
	}

	var sdkCfg *config.SDKConfig
	if s != nil && s.cfg != nil {
		sdkCfg = &s.cfg.SDKConfig
	}
	fpProfile, useTLSFingerprint := s.providerTLSFingerprintProfile(auth, targetURL)
	accountKey := usage.ResolveAccountTransportIsolationKey(auth)
	if proxyStr != "" {
		if useTLSFingerprint {
			if fpTransport := cachedManagementTLSFingerprintTransport(fpProfile, proxyStr, accountKey, sdkCfg); fpTransport != nil {
				return fpTransport
			}
		}
		transport, errTransport := cachedManagementProxyTransportWithError(proxyStr, sdkCfg)
		if errTransport == nil && transport != nil {
			return transport
		}
		if errTransport == nil {
			errTransport = fmt.Errorf("invalid proxy configuration: refusing to fall back to direct egress")
		}
		return failClosedManagementTransport{
			err: errTransport,
		}
	}
	if useTLSFingerprint {
		if fpTransport := cachedManagementTLSFingerprintTransport(fpProfile, "", accountKey, sdkCfg); fpTransport != nil {
			return fpTransport
		}
	}
	if sdkCfg != nil && (sdkCfg.PreferIPv4 || sdkCfg.InsecureSkipVerify || strings.TrimSpace(sdkCfg.CACert) != "") {
		if direct := cachedManagementDirectTransport(sdkCfg); direct != nil {
			return direct
		}
	}
	return nil
}

// guardedAPICallTransportForURL enforces dial-time public-IP checks on direct
// connections for caller-supplied /api-call URLs to close DNS-rebinding TOCTOU,
// without breaking fixed-upstream probes or local httptest servers on APICallTransportForURL.
func (s *Service) guardedAPICallTransportForURL(auth *coreauth.Auth, targetURL *url.URL) http.RoundTripper {
	proxyStr, errProxy := s.resolveProxyURLStrict(auth)
	if errProxy != nil {
		return failClosedManagementTransport{err: errProxy}
	}
	if proxyStr != "" {
		return s.APICallTransportForURL(auth, targetURL)
	}
	var sdkCfg *config.SDKConfig
	if s != nil && s.cfg != nil {
		sdkCfg = &s.cfg.SDKConfig
	}
	fpProfile, useTLSFingerprint := s.providerTLSFingerprintProfile(auth, targetURL)
	if useTLSFingerprint {
		accountKey := usage.ResolveAccountTransportIsolationKey(auth)
		if fpTransport := cachedManagementTLSFingerprintTransport(fpProfile, "", accountKey, sdkCfg); fpTransport != nil {
			return fpTransport
		}
	}
	return cachedGuardedDirectTransport(sdkCfg)
}

// providerTLSFingerprintProfile reports whether management requests to targetURL
// should use a uTLS + HTTP/2 fingerprint transport, matching the tenant's Codex
// or xAI TLSFingerprint setting rather than diverging from inference and OAuth.
func (s *Service) providerTLSFingerprintProfile(auth *coreauth.Auth, targetURL *url.URL) (string, bool) {
	if s == nil || s.cfg == nil || targetURL == nil || !strings.EqualFold(targetURL.Scheme, "https") {
		return "", false
	}
	switch {
	case isXAITargetURL(auth, targetURL):
		tlsCfg := s.cfg.IdentityFingerprint.XAI.TLSFingerprint
		if !tlsCfg.Enabled {
			return "", false
		}
		profile := tlsfingerprint.NormalizeProfileName(tlsCfg.Profile)
		if profile == "" {
			profile = tlsfingerprint.DefaultXAIProfile
		}
		return profile, true
	case isCodexTargetURL(auth, targetURL):
		tlsCfg := s.cfg.IdentityFingerprint.Codex.TLSFingerprint
		if !tlsCfg.Enabled {
			return "", false
		}
		profile := tlsfingerprint.NormalizeProfileName(tlsCfg.Profile)
		if profile == "" {
			profile = tlsfingerprint.DefaultProfile
		}
		return profile, true
	default:
		return "", false
	}
}

func isXAITargetURL(auth *coreauth.Auth, u *url.URL) bool {
	if u == nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "x.ai" || strings.HasSuffix(host, ".x.ai") ||
		host == "grok.com" || strings.HasSuffix(host, ".grok.com") {
		return true
	}
	if auth != nil {
		switch strings.ToLower(strings.TrimSpace(auth.Provider)) {
		case "xai", "x-ai", "x_ai", "grok":
			return true
		}
	}
	return false
}

func isCodexTargetURL(auth *coreauth.Auth, u *url.URL) bool {
	if u == nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "chatgpt.com" || strings.HasSuffix(host, ".chatgpt.com") ||
		host == "openai.com" || strings.HasSuffix(host, ".openai.com") {
		return true
	}
	if auth != nil && strings.EqualFold(strings.TrimSpace(auth.Provider), "codex") {
		return true
	}
	return false
}

func cachedManagementTLSFingerprintTransport(profile, proxyStr, accountKey string, sdkCfg *config.SDKConfig) http.RoundTripper {
	poolKey := tlsfingerprint.PoolKey{
		Profile:    tlsfingerprint.NormalizeProfileName(profile),
		ProxyURL:   strings.TrimSpace(proxyStr),
		AccountKey: strings.TrimSpace(accountKey),
	}
	if poolKey.Profile == "" {
		poolKey.Profile = tlsfingerprint.DefaultProfile
	}
	if sdkCfg != nil {
		poolKey.PreferIPv4 = sdkCfg.PreferIPv4
		poolKey.InsecureSkipVerify = sdkCfg.InsecureSkipVerify
		poolKey.CACertPath = strings.TrimSpace(sdkCfg.CACert)
		poolKey.CACertStat = util.CACertStatFingerprint(poolKey.CACertPath)
	}
	rt, err := tlsfingerprint.DefaultPool().Get(poolKey, 30*time.Second)
	if err != nil {
		// Not cached, like a failed standard transport: the caller falls back
		// to the standard path for this call.
		return nil
	}
	return rt
}

func cachedManagementProxyTransport(proxyStr string, sdkCfg *config.SDKConfig) *http.Transport {
	transport, _ := cachedManagementProxyTransportWithError(proxyStr, sdkCfg)
	return transport
}

func cachedManagementProxyTransportWithError(proxyStr string, sdkCfg *config.SDKConfig) (*http.Transport, error) {
	proxyStr = strings.TrimSpace(proxyStr)
	if proxyStr == "" {
		return nil, errclassify.ValidateProxyURL(proxyStr)
	}
	key := newManagementTransportKey(proxyStr, sdkCfg)

	now := time.Now()
	managementTransportMu.Lock()
	defer managementTransportMu.Unlock()
	if entry := managementTransportCache[key]; entry != nil {
		entry.lastUsed = now
		return entry.transport, nil
	}

	transport, err := util.BuildProxyTransportWithError(proxyStr, key.preferIPv4)
	if err != nil || transport == nil {
		return nil, err
	}
	util.ApplyTLSConfig(transport, sdkCfg)
	if len(managementTransportCache) >= maxManagementTransportEntries {
		var oldestKey managementTransportKey
		var oldest *managementTransportEntry
		for k, e := range managementTransportCache {
			if oldest == nil || e.lastUsed.Before(oldest.lastUsed) {
				oldestKey = k
				oldest = e
			}
		}
		if oldest != nil {
			delete(managementTransportCache, oldestKey)
			oldest.transport.CloseIdleConnections()
		}
	}
	managementTransportCache[key] = &managementTransportEntry{transport: transport, lastUsed: now}
	return transport, nil
}

func apiCallPublicOnlyControl(_, address string, _ syscall.RawConn) error {
	addrPort, err := netip.ParseAddrPort(address)
	if err != nil {
		return &apiCallURLBlockError{
			Code:    "blocked_private_address",
			Message: "出于安全策略，已拦截对无效地址的直连请求",
		}
	}
	if blockErr := validateAPICallAddr(addrPort.Addr().String(), addrPort.Addr(), true); blockErr != nil {
		return blockErr
	}
	return nil
}

func cachedManagementDirectTransport(sdkCfg *config.SDKConfig) *http.Transport {
	key := newManagementTransportKey("", sdkCfg)
	now := time.Now()
	managementTransportMu.Lock()
	defer managementTransportMu.Unlock()
	if entry := managementTransportCache[key]; entry != nil {
		entry.lastUsed = now
		return entry.transport
	}
	transport := util.NewDefaultTransport(key.preferIPv4)
	util.ApplyTLSConfig(transport, sdkCfg)
	managementTransportCache[key] = &managementTransportEntry{transport: transport, lastUsed: now}
	return transport
}

func cachedGuardedDirectTransport(sdkCfg *config.SDKConfig) *http.Transport {
	key := newManagementTransportKey("", sdkCfg)
	key.profile = "direct-ssrf-guarded"
	now := time.Now()
	managementTransportMu.Lock()
	defer managementTransportMu.Unlock()
	if entry := managementTransportCache[key]; entry != nil {
		entry.lastUsed = now
		return entry.transport
	}
	transport := util.NewDefaultTransport(key.preferIPv4)
	// Enforce dial-time IP blocking on direct management /api-call probes to close the
	// DNS-rebinding TOCTOU window between validateAPICallURL and TCP connect.
	dialer := &net.Dialer{
		Timeout:   util.DefaultHTTPDialTimeout,
		KeepAlive: 30 * time.Second,
		Control:   apiCallPublicOnlyControl,
	}
	if key.preferIPv4 {
		dialer.LocalAddr = &net.TCPAddr{IP: net.IPv4zero}
		transport.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp4", addr)
		}
	} else {
		transport.DialContext = dialer.DialContext
	}
	util.ApplyTLSConfig(transport, sdkCfg)
	managementTransportCache[key] = &managementTransportEntry{transport: transport, lastUsed: now}
	return transport
}
