package xai

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/tlsfingerprint"
	"golang.org/x/net/html"
)

// Turning a Grok web session into Grok Build OAuth tokens.
//
// accounts.x.ai keeps a signed-in browser session in the sso (and sso-rw)
// cookie. xAI's OAuth server offers the device authorization grant for the
// Grok CLI client, so the account owner's session can do what they would do by
// hand: open the verification page, confirm the user code and approve it. The
// token endpoint then hands out the same token set the browser login produces.
// The session cookie is only ever sent to x.ai hosts over HTTPS.
//
// Because accounts.x.ai and auth.x.ai expect browser navigation traffic on this
// flow, requests use Chrome 133 TLS + Akamai HTTP/2 framing (matching utls
// HelloChrome_Auto = HelloChrome_133) paired with matching Chrome 133
// User-Agent, Chromium Client Hints, and Sec-Fetch navigation headers.
// Interactive anti-bot checks (such as Castle browser verification) are never
// bypassed: when xAI requires one, the flow fails fast and instructs the user
// to complete Device OAuth in a browser.

const (
	ssoAccountsURL   = "https://accounts.x.ai/"
	ssoDeviceCodeURL = Issuer + "/oauth2/device/code"
	ssoVerifyURL     = Issuer + "/oauth2/device/verify"
	ssoApproveURL    = Issuer + "/oauth2/device/approve"
	ssoTokenURL      = Issuer + "/oauth2/token"

	ssoMaxRedirects   = 8
	ssoMaxBody        = 2 << 20
	ssoMaxTokenLength = 16 << 10
	// ssoPollWindow bounds how long the token endpoint is polled after the
	// approval went through; the token is normally ready on the first poll.
	ssoPollWindow = 75 * time.Second

	// Pinned to Chrome 133 so User-Agent, Sec-Ch-Ua, HTTP/2 framing, and utls
	// HelloChrome_Auto (HelloChrome_133 in utls v1.8.2) stay 100% coherent.
	ssoChromeMajor    = "133"
	ssoUserAgent      = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/" + ssoChromeMajor + ".0.0.0 Safari/537.36"
	ssoSecChUA        = `"Not(A:Brand";v="99", "Google Chrome";v="` + ssoChromeMajor + `", "Chromium";v="` + ssoChromeMajor + `"`
	ssoAcceptLanguage = "en-US,en;q=0.9"
)

var (
	// ErrSSOInvalid: accounts.x.ai does not accept the session.
	ErrSSOInvalid = errors.New("grok web session is invalid or expired")
	// ErrSSODenied: xAI declined or expired the device authorization.
	ErrSSODenied = errors.New("xai declined the device authorization")
	// ErrSSOBrowserVerificationRequired: xAI demanded an interactive Castle
	// browser check on device approval; automated approval must fail fast.
	ErrSSOBrowserVerificationRequired = errors.New("xai device approval requires interactive browser verification; please use Device OAuth in your browser")

	ssoConsentTokenJSONRe = regexp.MustCompile(`(?i)\\?["']?(?:consentToken|consent_token)\\?["']?\s*[:=]\s*\\?["'](eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+)\\?["']`)

	ssoChromeNavHeaderOrder = []string{
		"sec-ch-ua",
		"sec-ch-ua-mobile",
		"sec-ch-ua-platform",
		"upgrade-insecure-requests",
		"user-agent",
		"accept",
		"sec-fetch-site",
		"sec-fetch-mode",
		"sec-fetch-user",
		"sec-fetch-dest",
		"referer",
		"accept-encoding",
		"accept-language",
		"cookie",
	}

	ssoChromeFormHeaderOrder = []string{
		"content-length",
		"cache-control",
		"sec-ch-ua",
		"sec-ch-ua-mobile",
		"sec-ch-ua-platform",
		"origin",
		"content-type",
		"upgrade-insecure-requests",
		"user-agent",
		"accept",
		"sec-fetch-site",
		"sec-fetch-mode",
		"sec-fetch-user",
		"sec-fetch-dest",
		"referer",
		"accept-encoding",
		"accept-language",
		"cookie",
	}
)

// ssoSleep waits between token polls; tests make it instant.
var ssoSleep = func(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// NormalizeSSOToken extracts the session token from what operators paste: the
// bare value, or a cookie header containing sso=… or sso-rw=…. It returns ""
// for anything that cannot be one.
func NormalizeSSOToken(value string) string {
	token, _ := ExtractSSOCookies(value)
	return token
}

// ExtractSSOCookies parses the sso/sso-rw session token and an optional
// cf_clearance cookie from a pasted cookie header or bare token string.
func ExtractSSOCookies(value string) (ssoToken string, cfClearance string) {
	value = strings.Trim(strings.TrimSpace(value), `"'`)
	if strings.HasPrefix(strings.ToLower(value), "cookie:") {
		value = strings.TrimSpace(value[len("cookie:"):])
	}
	if strings.Contains(value, "=") && (strings.Contains(value, ";") || strings.HasPrefix(strings.ToLower(value), "sso")) {
		for _, part := range strings.Split(value, ";") {
			name, token, found := strings.Cut(strings.TrimSpace(part), "=")
			if !found {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "sso", "sso-rw":
				if ssoToken == "" {
					ssoToken = sanitizeSSOToken(token)
				}
			case "cf_clearance":
				if cfClearance == "" {
					cfClearance = sanitizeSSOToken(token)
				}
			}
		}
		if ssoToken != "" || strings.Contains(value, ";") {
			return ssoToken, cfClearance
		}
	}
	return sanitizeSSOToken(value), ""
}

func sanitizeSSOToken(value string) string {
	value = strings.Trim(strings.TrimSpace(value), `"'`)
	if value == "" || len(value) > ssoMaxTokenLength || strings.ContainsAny(value, " \t\r\n\x00;,") {
		return ""
	}
	return value
}

func ssoHostAllowed(u *url.URL) bool {
	if u == nil || u.User != nil || u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "x.ai" || strings.HasSuffix(host, ".x.ai")
}

func ssoSessionPoolKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return "xai-sso:" + hex.EncodeToString(sum[:8])
}

// ConvertSSOToTokens runs the device authorization grant with a Grok web
// session and returns the tokens and the token endpoint they refresh against.
func (a *XAIAuth) ConvertSSOToTokens(ctx context.Context, ssoToken string) (*TokenData, string, error) {
	token, cfClearance := ExtractSSOCookies(ssoToken)
	if token == "" {
		return nil, "", ErrSSOInvalid
	}
	if ctx == nil {
		ctx = context.Background()
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, "", err
	}
	seedCookies := []*http.Cookie{
		{Name: "sso", Value: token, Path: "/", Secure: true, HttpOnly: true},
		{Name: "sso-rw", Value: token, Path: "/", Secure: true, HttpOnly: true},
	}
	if cfClearance != "" {
		seedCookies = append(seedCookies, &http.Cookie{
			Name: "cf_clearance", Value: cfClearance, Path: "/", Secure: true, HttpOnly: true,
		})
	}
	for _, raw := range []string{ssoAccountsURL, Issuer + "/"} {
		target, _ := url.Parse(raw)
		jar.SetCookies(target, seedCookies)
	}

	var baseClient *http.Client
	if a != nil && a.managedTransport {
		baseClient = newXAISSOHTTPClient(&a.sdkCfg, ssoSessionPoolKey(token))
	} else if a != nil && a.httpClient != nil {
		baseClient = a.httpClient
	} else {
		baseClient = &http.Client{}
	}
	client := *baseClient
	client.Jar = nil
	// Redirects are followed by hand so each hop's cookies are captured and
	// the session never leaves x.ai.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	flow := &ssoFlow{client: &client, jar: jar}

	status, finalURL, _, err := flow.doWithHeaders(ctx, http.MethodGet, ssoAccountsURL, nil, ssoBrowserNavHeaders("none", ""), ssoChromeNavHeaderOrder)
	if err != nil {
		return nil, "", err
	}
	if status == http.StatusUnauthorized || strings.Contains(finalURL, "sign-in") || strings.Contains(finalURL, "sign-up") {
		return nil, "", ErrSSOInvalid
	}
	if status >= 400 {
		return nil, "", fmt.Errorf("check the grok web session: status %d", status)
	}

	status, _, body, err := flow.doWithHeaders(ctx, http.MethodPost, ssoDeviceCodeURL, url.Values{
		"client_id": {ClientID},
		"scope":     {Scope},
	}, nil, xaiOAuthHeaderOrder)
	if err != nil {
		return nil, "", err
	}
	if status < 200 || status >= 300 {
		return nil, "", fmt.Errorf("start the device authorization: status %d", status)
	}
	var device struct {
		DeviceCode              string `json:"device_code"`
		UserCode                string `json:"user_code"`
		VerificationURIComplete string `json:"verification_uri_complete"`
		Interval                int    `json:"interval"`
		ExpiresIn               int    `json:"expires_in"`
	}
	if err = json.Unmarshal(body, &device); err != nil {
		return nil, "", fmt.Errorf("parse the device authorization: %w", err)
	}
	verification, errParse := url.Parse(strings.TrimSpace(device.VerificationURIComplete))
	if device.DeviceCode == "" || device.UserCode == "" || errParse != nil || !ssoHostAllowed(verification) {
		return nil, "", errors.New("the device authorization response is incomplete")
	}

	verifyPageURL := verification.String()
	if status, _, _, err = flow.doWithHeaders(ctx, http.MethodGet, verifyPageURL, nil, ssoBrowserNavHeaders("none", ""), ssoChromeNavHeaderOrder); err != nil {
		return nil, "", err
	} else if status >= 400 {
		return nil, "", fmt.Errorf("open the verification page: status %d", status)
	}

	verifyOrigin := verification.Scheme + "://" + verification.Host
	status, finalURL, consentBody, err := flow.doWithHeaders(ctx, http.MethodPost, ssoVerifyURL, url.Values{"user_code": {device.UserCode}},
		ssoBrowserFormHeaders(verifyOrigin, verifyPageURL, "same-origin"), ssoChromeFormHeaderOrder)
	if err != nil {
		return nil, "", err
	}
	if status == http.StatusUnauthorized || strings.Contains(finalURL, "sign-in") {
		return nil, "", ErrSSOInvalid
	}
	if status == http.StatusForbidden && isBrowserVerificationRequired(consentBody) {
		return nil, "", ErrSSOBrowserVerificationRequired
	}
	if status >= 400 || !strings.Contains(finalURL, "consent") {
		return nil, "", fmt.Errorf("confirm the user code: status %d", status)
	}

	// xAI binds device approval to an ES256 consent_token embedded on the
	// consent page (input[name="consent_token"] or inline RSC/JSON payload).
	// Extract and echo it when present; legacy consent responses without one
	// remain supported.
	approval := url.Values{
		"user_code":      {device.UserCode},
		"action":         {"allow"},
		"principal_type": {"User"},
		"principal_id":   {""},
	}
	consentToken := extractSSOConsentToken(consentBody)
	if consentToken != "" {
		pageUserCode := extractSSOConsentInput(consentBody, "user_code")
		if ssoConsentTokenValid(consentToken, device.DeviceCode, pageUserCode, device.UserCode, time.Now()) {
			approval.Set("consent_token", consentToken)
		}
	}

	consentOrigin := Issuer
	fetchSite := "same-origin"
	if parsedConsent, parseErr := url.Parse(finalURL); parseErr == nil && parsedConsent.Host != "" {
		consentOrigin = parsedConsent.Scheme + "://" + parsedConsent.Host
		if !strings.EqualFold(parsedConsent.Host, "auth.x.ai") {
			fetchSite = "same-site"
		}
	}
	status, finalURL, approveBody, err := flow.doWithHeaders(ctx, http.MethodPost, ssoApproveURL, approval,
		ssoBrowserFormHeaders(consentOrigin, finalURL, fetchSite), ssoChromeFormHeaderOrder)
	if err != nil {
		return nil, "", err
	}
	if status == http.StatusForbidden && isBrowserVerificationRequired(approveBody) {
		// xAI requires an interactive Castle browser token that only the
		// consent page's browser script can produce; fail fast instead of
		// misreporting the session as invalid.
		return nil, "", ErrSSOBrowserVerificationRequired
	}
	if status == http.StatusUnauthorized || strings.Contains(finalURL, "sign-in") {
		return nil, "", ErrSSOInvalid
	}
	if status >= 400 || !strings.Contains(finalURL, "done") {
		return nil, "", fmt.Errorf("%w: approval ended with status %d", ErrSSODenied, status)
	}

	interval := time.Duration(device.Interval) * time.Second
	if interval < time.Second {
		interval = 5 * time.Second
	}
	window := ssoPollWindow
	if expires := time.Duration(device.ExpiresIn) * time.Second; expires > 0 && expires < window {
		window = expires
	}
	tokenData, err := flow.pollToken(ctx, device.DeviceCode, interval, window)
	if err != nil {
		return nil, "", err
	}
	return tokenData, ssoTokenURL, nil
}

func ssoBrowserNavHeaders(fetchSite, referer string) http.Header {
	h := http.Header{
		"Accept":                    {"text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8"},
		"Accept-Language":           {ssoAcceptLanguage},
		"Sec-Ch-Ua":                 {ssoSecChUA},
		"Sec-Ch-Ua-Mobile":          {"?0"},
		"Sec-Ch-Ua-Platform":        {`"macOS"`},
		"Sec-Fetch-Dest":            {"document"},
		"Sec-Fetch-Mode":            {"navigate"},
		"Sec-Fetch-Site":            {fetchSite},
		"Sec-Fetch-User":            {"?1"},
		"Upgrade-Insecure-Requests": {"1"},
	}
	if referer != "" {
		h.Set("Referer", referer)
	}
	return h
}

func ssoBrowserFormHeaders(origin, referer, fetchSite string) http.Header {
	h := ssoBrowserNavHeaders(fetchSite, referer)
	h.Set("Cache-Control", "max-age=0")
	if origin != "" {
		h.Set("Origin", origin)
	}
	return h
}

type ssoFlow struct {
	client *http.Client
	jar    http.CookieJar
}

func (f *ssoFlow) pollToken(ctx context.Context, deviceCode string, interval, window time.Duration) (*TokenData, error) {
	deadline := time.Now().Add(window)
	for time.Now().Before(deadline) {
		if err := ssoSleep(ctx, interval); err != nil {
			return nil, err
		}
		status, _, body, err := f.doWithHeaders(ctx, http.MethodPost, ssoTokenURL, url.Values{
			"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
			"client_id":   {ClientID},
			"device_code": {deviceCode},
		}, nil, xaiOAuthHeaderOrder)
		if err != nil {
			return nil, err
		}
		var payload struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			IDToken      string `json:"id_token"`
			TokenType    string `json:"token_type"`
			ExpiresIn    int    `json:"expires_in"`
			Error        string `json:"error"`
		}
		if err = json.Unmarshal(body, &payload); err != nil {
			return nil, fmt.Errorf("parse the token response: %w", err)
		}
		if status >= 200 && status < 300 && strings.TrimSpace(payload.AccessToken) != "" {
			email, subject := parseJWTIdentity(payload.IDToken)
			return &TokenData{
				AccessToken:  strings.TrimSpace(payload.AccessToken),
				RefreshToken: strings.TrimSpace(payload.RefreshToken),
				IDToken:      strings.TrimSpace(payload.IDToken),
				TokenType:    strings.TrimSpace(payload.TokenType),
				ExpiresIn:    payload.ExpiresIn,
				Expire:       time.Now().Add(time.Duration(payload.ExpiresIn) * time.Second).UTC().Format(time.RFC3339),
				Email:        email,
				Subject:      subject,
			}, nil
		}
		switch payload.Error {
		case "authorization_pending":
			continue
		case "slow_down":
			interval += 5 * time.Second
			continue
		case "access_denied", "expired_token":
			return nil, ErrSSODenied
		}
		return nil, fmt.Errorf("token polling failed: status %d %s", status, payload.Error)
	}
	return nil, errors.New("token polling timed out")
}

// doWithHeaders sends one request and follows redirects within x.ai, returning
// the final status, the final URL and its body.
func (f *ssoFlow) doWithHeaders(ctx context.Context, method, endpoint string, form url.Values, extra http.Header, headerOrder []string) (int, string, []byte, error) {
	current, err := url.Parse(endpoint)
	if err != nil || !ssoHostAllowed(current) {
		return 0, endpoint, nil, errors.New("refusing to send the grok session outside x.ai")
	}
	curHeaders := extra
	curOrder := headerOrder
	for hop := 0; hop <= ssoMaxRedirects; hop++ {
		var body io.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		}
		reqCtx := tlsfingerprint.WithHeaderOrder(ctx, curOrder)
		req, errReq := http.NewRequestWithContext(reqCtx, method, current.String(), body)
		if errReq != nil {
			return 0, current.String(), nil, errReq
		}
		req.Header.Set("Accept", "application/json, text/html;q=0.9, */*;q=0.8")
		req.Header.Set("Accept-Language", ssoAcceptLanguage)
		req.Header.Set("User-Agent", ssoUserAgent)
		for k, vals := range curHeaders {
			if len(vals) > 0 {
				req.Header.Set(k, vals[0])
			}
		}
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if cookie := f.cookieHeader(current); cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		resp, errDo := f.client.Do(req)
		if errDo != nil {
			return 0, current.String(), nil, fmt.Errorf("xai request failed: %w", errDo)
		}
		f.jar.SetCookies(current, resp.Cookies())
		data, errRead := io.ReadAll(io.LimitReader(resp.Body, ssoMaxBody))
		_ = resp.Body.Close()
		if errRead != nil {
			return resp.StatusCode, current.String(), nil, errRead
		}
		if resp.StatusCode < 300 || resp.StatusCode > 399 {
			return resp.StatusCode, current.String(), data, nil
		}
		location, errLoc := current.Parse(strings.TrimSpace(resp.Header.Get("Location")))
		if errLoc != nil || resp.Header.Get("Location") == "" {
			return resp.StatusCode, current.String(), data, errors.New("xai redirect without a usable Location")
		}
		if !ssoHostAllowed(location) {
			return resp.StatusCode, location.String(), data, errors.New("xai redirected outside x.ai")
		}
		if resp.StatusCode == http.StatusSeeOther ||
			((resp.StatusCode == http.StatusMovedPermanently || resp.StatusCode == http.StatusFound) && method != http.MethodGet) {
			method, form = http.MethodGet, nil
			fetchSite := "same-origin"
			if !strings.EqualFold(current.Host, location.Host) {
				fetchSite = "same-site"
			}
			curHeaders = ssoBrowserNavHeaders(fetchSite, current.String())
			curOrder = ssoChromeNavHeaderOrder
		}
		current = location
	}
	return 0, current.String(), nil, errors.New("xai redirected too many times")
}

func (f *ssoFlow) cookieHeader(target *url.URL) string {
	cookies := f.jar.Cookies(target)
	sort.Slice(cookies, func(i, j int) bool { return cookies[i].Name < cookies[j].Name })
	parts := make([]string, 0, len(cookies))
	for _, cookie := range cookies {
		parts = append(parts, cookie.Name+"="+cookie.Value)
	}
	return strings.Join(parts, "; ")
}

func extractSSOConsentToken(body []byte) string {
	if val := extractSSOConsentInput(body, "consent_token"); val != "" {
		return val
	}
	if m := ssoConsentTokenJSONRe.FindSubmatch(body); len(m) == 2 {
		return string(m[1])
	}
	return ""
}

func extractSSOConsentInput(body []byte, field string) string {
	if len(body) == 0 {
		return ""
	}
	tokenizer := html.NewTokenizer(bytes.NewReader(body))
	for {
		tokenType := tokenizer.Next()
		if tokenType == html.ErrorToken {
			return ""
		}
		if tokenType != html.StartTagToken && tokenType != html.SelfClosingTagToken {
			continue
		}
		token := tokenizer.Token()
		if !strings.EqualFold(token.Data, "input") {
			continue
		}
		var name, value string
		for _, attr := range token.Attr {
			switch strings.ToLower(attr.Key) {
			case "name":
				name = attr.Val
			case "value":
				value = attr.Val
			}
		}
		if strings.EqualFold(name, field) && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
}

// ssoConsentTokenValid checks that an extracted consent_token is structurally
// bound to the active device flow: either its `dc` claim equals deviceCode, or
// it is an unexpired `consent+jwt` (`aud=consent`) from a form echoing our
// user_code. Non-JWT tokens from legacy/mock pages pass through unchanged.
func ssoConsentTokenValid(token, deviceCode, pageUserCode, userCode string, now time.Time) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] == "" || parts[2] == "" {
		return true
	}
	claims := decodeJWTClaims(token)
	if claims == nil {
		return false
	}
	dc, _ := claims["dc"].(string)
	if dc != "" && dc == deviceCode {
		return true
	}
	headerRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return false
	}
	var head struct {
		Typ string `json:"typ"`
	}
	if json.Unmarshal(headerRaw, &head) != nil || !strings.EqualFold(head.Typ, "consent+jwt") {
		return false
	}
	aud, _ := claims["aud"].(string)
	if aud != "consent" || dc == "" {
		return false
	}
	if pageUserCode != "" && !strings.EqualFold(strings.TrimSpace(pageUserCode), strings.TrimSpace(userCode)) {
		return false
	}
	if exp, ok := claims["exp"].(float64); ok && exp > 0 {
		return time.Unix(int64(exp), 0).After(now)
	}
	return true
}

func isBrowserVerificationRequired(body []byte) bool {
	text := strings.ToLower(string(body))
	return strings.Contains(text, "could not verify this browser") ||
		strings.Contains(text, "request could not be verified") ||
		strings.Contains(text, "browser verification required")
}
