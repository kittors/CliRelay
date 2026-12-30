package xai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/auth/refreshguard"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identityfingerprint"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/tlsfingerprint"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

var xaiOAuthHeaderOrder = []string{
	"content-type",
	"accept",
	"user-agent",
	"content-length",
}

type XAIAuth struct {
	httpClient       *http.Client
	sdkCfg           config.SDKConfig
	userAgent        string
	managedTransport bool
}

func NewXAIAuth(cfg *config.Config) *XAIAuth {
	return NewXAIAuthWithOptions(cfg, "", "", "")
}

func NewXAIAuthWithProxyURL(cfg *config.Config, proxyURL string) *XAIAuth {
	return NewXAIAuthWithOptions(cfg, proxyURL, "", "")
}

// NewXAIAuthWithOptions creates an xAI OAuth helper using the tenant's xAI TLS
// fingerprint (rustls by default), an account-isolated connection pool, and the
// account's coherent Grok CLI User-Agent so OAuth discovery and token refresh
// match inference instead of sending Go's default TLS and Go-http-client UA.
func NewXAIAuthWithOptions(cfg *config.Config, proxyURL, accountKey, userAgent string) *XAIAuth {
	effectiveProxyURL := strings.TrimSpace(proxyURL)
	var sdkCfg config.SDKConfig
	if cfg != nil {
		sdkCfg = cfg.SDKConfig
		if effectiveProxyURL == "" {
			effectiveProxyURL = strings.TrimSpace(cfg.ProxyURL)
		}
		if strings.TrimSpace(userAgent) == "" {
			userAgent = strings.TrimSpace(cfg.IdentityFingerprint.XAI.UserAgent)
		}
	}
	if strings.TrimSpace(userAgent) == "" {
		userAgent = config.DefaultXAIFingerprintUserAgent
	}
	userAgent = identityfingerprint.XAIUserAgentAtCurrentRelease(userAgent)
	sdkCfg.ProxyURL = effectiveProxyURL
	return &XAIAuth{
		httpClient:       newXAIAuthHTTPClient(cfg, &sdkCfg, accountKey),
		sdkCfg:           sdkCfg,
		userAgent:        strings.TrimSpace(userAgent),
		managedTransport: true,
	}
}

func (a *XAIAuth) effectiveUserAgent() string {
	if a != nil && strings.TrimSpace(a.userAgent) != "" {
		return strings.TrimSpace(a.userAgent)
	}
	return identityfingerprint.XAIUserAgentAtCurrentRelease(config.DefaultXAIFingerprintUserAgent)
}

func ValidateOAuthEndpoint(rawURL string, field string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", fmt.Errorf("xai discovery %s is empty", field)
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("xai discovery %s is invalid: %w", field, err)
	}
	if parsed.Scheme != "https" {
		return "", fmt.Errorf("xai discovery %s must use https: %q", field, rawURL)
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if host != "x.ai" && !strings.HasSuffix(host, ".x.ai") {
		return "", fmt.Errorf("xai discovery %s host %q is not on x.ai", field, host)
	}
	return rawURL, nil
}

func BuildAuthorizeURL(params AuthorizeURLParams) (string, error) {
	endpoint, err := ValidateOAuthEndpoint(params.AuthorizationEndpoint, "authorization_endpoint")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(params.RedirectURI) == "" {
		return "", fmt.Errorf("xai authorize URL: redirect URI is required")
	}
	if strings.TrimSpace(params.CodeChallenge) == "" {
		return "", fmt.Errorf("xai authorize URL: code challenge is required")
	}
	if strings.TrimSpace(params.State) == "" {
		return "", fmt.Errorf("xai authorize URL: state is required")
	}
	if strings.TrimSpace(params.Nonce) == "" {
		return "", fmt.Errorf("xai authorize URL: nonce is required")
	}
	values := url.Values{
		"response_type":         {"code"},
		"client_id":             {ClientID},
		"redirect_uri":          {strings.TrimSpace(params.RedirectURI)},
		"scope":                 {Scope},
		"code_challenge":        {strings.TrimSpace(params.CodeChallenge)},
		"code_challenge_method": {"S256"},
		"state":                 {strings.TrimSpace(params.State)},
		"nonce":                 {strings.TrimSpace(params.Nonce)},
		"plan":                  {"generic"},
	}
	return endpoint + "?" + values.Encode(), nil
}

func (a *XAIAuth) Discover(ctx context.Context) (*Discovery, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx := tlsfingerprint.WithHeaderOrder(ctx, xaiOAuthHeaderOrder)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, DiscoveryURL, nil)
	if err != nil {
		return nil, fmt.Errorf("xai discovery: create request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", a.effectiveUserAgent())
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("xai discovery: request failed: %w", err)
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Errorf("xai discovery: close response body error: %v", errClose)
		}
	}()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("xai discovery: read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("xai discovery failed with status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload struct {
		AuthorizationEndpoint string `json:"authorization_endpoint"`
		TokenEndpoint         string `json:"token_endpoint"`
	}
	if err = json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("xai discovery: parse response: %w", err)
	}
	authorizationEndpoint, err := ValidateOAuthEndpoint(payload.AuthorizationEndpoint, "authorization_endpoint")
	if err != nil {
		return nil, err
	}
	tokenEndpoint, err := ValidateOAuthEndpoint(payload.TokenEndpoint, "token_endpoint")
	if err != nil {
		return nil, err
	}
	return &Discovery{AuthorizationEndpoint: authorizationEndpoint, TokenEndpoint: tokenEndpoint}, nil
}

func (a *XAIAuth) ExchangeCodeForTokens(ctx context.Context, code, redirectURI string, pkceCodes *PKCECodes, tokenEndpoint string) (*AuthBundle, error) {
	if pkceCodes == nil {
		return nil, fmt.Errorf("xai token exchange: PKCE codes are required")
	}
	if strings.TrimSpace(code) == "" {
		return nil, fmt.Errorf("xai token exchange: authorization code is required")
	}
	if strings.TrimSpace(redirectURI) == "" {
		return nil, fmt.Errorf("xai token exchange: redirect URI is required")
	}
	if strings.TrimSpace(tokenEndpoint) == "" {
		discovery, errDiscover := a.Discover(ctx)
		if errDiscover != nil {
			return nil, errDiscover
		}
		tokenEndpoint = discovery.TokenEndpoint
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {strings.TrimSpace(code)},
		"redirect_uri":  {strings.TrimSpace(redirectURI)},
		"client_id":     {ClientID},
		"code_verifier": {pkceCodes.CodeVerifier},
	}
	tokenData, err := a.postTokenForm(ctx, tokenEndpoint, form)
	if err != nil {
		return nil, err
	}
	return &AuthBundle{
		TokenData:     *tokenData,
		LastRefresh:   time.Now().UTC().Format(time.RFC3339),
		BaseURL:       DefaultAPIBaseURL,
		RedirectURI:   strings.TrimSpace(redirectURI),
		TokenEndpoint: strings.TrimSpace(tokenEndpoint),
	}, nil
}

func (a *XAIAuth) RefreshTokens(ctx context.Context, refreshToken, tokenEndpoint string) (*TokenData, error) {
	if strings.TrimSpace(refreshToken) == "" {
		return nil, fmt.Errorf("xai token refresh: refresh token is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	refreshToken = strings.TrimSpace(refreshToken)
	if strings.TrimSpace(tokenEndpoint) == "" {
		discovery, errDiscover := a.Discover(ctx)
		if errDiscover != nil {
			return nil, errDiscover
		}
		tokenEndpoint = discovery.TokenEndpoint
	}
	tokenEndpoint = strings.TrimSpace(tokenEndpoint)

	// xAI rotates refresh tokens; see refreshguard for why the exchange must
	// outlive ctx and run once per token.
	tokenData, err := refreshguard.Exchange(ctx, "xai", refreshToken, func(ctx context.Context) (*TokenData, error) {
		return a.refreshTokensSingleFlight(ctx, refreshToken, tokenEndpoint)
	})
	if err != nil {
		return nil, err
	}
	if tokenData == nil {
		return nil, fmt.Errorf("xai token refresh failed: invalid single-flight result")
	}
	return tokenData, nil
}

func (a *XAIAuth) refreshTokensSingleFlight(ctx context.Context, refreshToken, tokenEndpoint string) (*TokenData, error) {
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {ClientID},
		"refresh_token": {refreshToken},
	}
	return a.postTokenForm(ctx, tokenEndpoint, form)
}

func (a *XAIAuth) postTokenForm(ctx context.Context, tokenEndpoint string, form url.Values) (*TokenData, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx := tlsfingerprint.WithHeaderOrder(ctx, xaiOAuthHeaderOrder)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, strings.TrimSpace(tokenEndpoint), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("xai token request: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", a.effectiveUserAgent())
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("xai token request failed: %w", err)
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Errorf("xai token request: close response body error: %v", errClose)
		}
	}()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("xai token response: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		trimmedBody := strings.TrimSpace(string(body))
		baseErr := fmt.Errorf("xai token request failed with status %d: %s", resp.StatusCode, trimmedBody)
		if form.Get("grant_type") == "refresh_token" {
			if reason, permanent := permanentXAIRefreshErrorReason(resp.StatusCode, trimmedBody); permanent {
				return nil, &cliproxyauth.PermanentAuthError{
					Reason: reason,
					Cause:  baseErr,
				}
			}
		}
		return nil, baseErr
	}
	var payload struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if err = json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("xai token response: parse body: %w", err)
	}
	if strings.TrimSpace(payload.AccessToken) == "" {
		return nil, fmt.Errorf("xai token response missing access_token")
	}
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

func (a *XAIAuth) CreateTokenStorage(bundle *AuthBundle) *TokenStorage {
	if bundle == nil {
		return nil
	}
	return &TokenStorage{
		Type:          "xai",
		AccessToken:   bundle.TokenData.AccessToken,
		RefreshToken:  bundle.TokenData.RefreshToken,
		IDToken:       bundle.TokenData.IDToken,
		TokenType:     bundle.TokenData.TokenType,
		ExpiresIn:     bundle.TokenData.ExpiresIn,
		Expire:        bundle.TokenData.Expire,
		LastRefresh:   bundle.LastRefresh,
		Email:         strings.TrimSpace(bundle.TokenData.Email),
		Subject:       bundle.TokenData.Subject,
		BaseURL:       firstNonEmpty(bundle.BaseURL, DefaultAPIBaseURL),
		RedirectURI:   bundle.RedirectURI,
		TokenEndpoint: bundle.TokenEndpoint,
		AuthKind:      "oauth",
	}
}

func parseJWTIdentity(token string) (email string, subject string) {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return "", ""
	}
	payload := parts[1]
	payload += strings.Repeat("=", (4-len(payload)%4)%4)
	raw, err := base64.URLEncoding.DecodeString(payload)
	if err != nil {
		return "", ""
	}
	var claims map[string]any
	if err = json.Unmarshal(raw, &claims); err != nil {
		return "", ""
	}
	if v, ok := claims["email"].(string); ok {
		email = strings.TrimSpace(v)
	}
	if v, ok := claims["sub"].(string); ok {
		subject = strings.TrimSpace(v)
	}
	return email, subject
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// permanentXAIRefreshErrorReason classifies an xAI OAuth refresh error response
// as permanently unrecoverable when the token endpoint explicitly rejects the
// refresh token (e.g. invalid_grant / revoked). Transient 5xx, 429, or proxy
// 403 errors stay retryable.
func permanentXAIRefreshErrorReason(statusCode int, body string) (string, bool) {
	if statusCode != http.StatusBadRequest && statusCode != http.StatusUnauthorized {
		return "", false
	}
	lower := strings.ToLower(strings.TrimSpace(body))
	var parsed struct {
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
		Code             string `json:"code"`
	}
	_ = json.Unmarshal([]byte(body), &parsed)
	for _, candidate := range []string{parsed.Error, parsed.Code} {
		code := strings.ToLower(strings.TrimSpace(candidate))
		switch code {
		case "invalid_grant",
			"invalid_refresh_token",
			"refresh_token_reused",
			"refresh_token_expired",
			"refresh_token_invalidated",
			"token_revoked",
			"account_deactivated",
			"invalid_client",
			"unauthorized_client",
			"access_denied",
			"invalid_scope":
			return code, true
		}
	}
	for _, code := range []string{
		"invalid_grant",
		"invalid_refresh_token",
		"refresh_token_reused",
		"refresh_token_expired",
		"refresh_token_invalidated",
		"token_revoked",
		"account_deactivated",
		"invalid_client",
		"unauthorized_client",
	} {
		if strings.Contains(lower, code) {
			return code, true
		}
	}
	if statusCode == http.StatusUnauthorized {
		return "invalid_grant", true
	}
	return "", false
}
