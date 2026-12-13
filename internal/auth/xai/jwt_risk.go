package xai

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// BotFlagStatus captures non-sensitive bot-risk markers embedded by xAI in a
// Grok Build OAuth access_token JWT (`bot_flag_source` or short alias `bfs`).
//
// Only JSON numbers 1 and 2 represent active xAI bot flags; strings, other
// numbers, opaque API keys, and malformed tokens stay unflagged.
type BotFlagStatus struct {
	Inspected bool
	Flagged   bool
	Source    int
}

// InspectBotFlag decodes the payload of an xAI JWT access token and extracts
// `bot_flag_source` (preferred) or `bfs` without verifying signatures or
// logging sensitive claims.
func InspectBotFlag(accessToken string) BotFlagStatus {
	claims := decodeJWTClaims(accessToken)
	if claims == nil {
		return BotFlagStatus{}
	}
	source := botFlagSourceFromClaims(claims)
	return BotFlagStatus{
		Inspected: true,
		Flagged:   source != 0,
		Source:    source,
	}
}

// InspectAuthBotFlag inspects the active access_token stored on auth.
func InspectAuthBotFlag(auth *cliproxyauth.Auth) BotFlagStatus {
	if auth == nil {
		return BotFlagStatus{}
	}
	var token string
	if auth.Metadata != nil {
		if raw, ok := auth.Metadata["access_token"].(string); ok {
			token = strings.TrimSpace(raw)
		}
	}
	if token == "" && auth.Attributes != nil {
		token = strings.TrimSpace(auth.Attributes["access_token"])
	}
	if token == "" {
		return BotFlagStatus{}
	}
	return InspectBotFlag(token)
}

func decodeJWTClaims(token string) map[string]any {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) < 2 || parts[1] == "" {
		return nil
	}
	payload := parts[1]
	if rem := len(payload) % 4; rem != 0 {
		payload += strings.Repeat("=", 4-rem)
	}
	raw, err := base64.URLEncoding.DecodeString(payload)
	if err != nil {
		return nil
	}
	var claims map[string]any
	if err = json.Unmarshal(raw, &claims); err != nil {
		return nil
	}
	return claims
}

func botFlagSourceFromClaims(claims map[string]any) int {
	if claims == nil {
		return 0
	}
	if source := botFlagSourceClaim(claims, "bot_flag_source"); source != 0 {
		return source
	}
	return botFlagSourceClaim(claims, "bfs")
}

func botFlagSourceClaim(claims map[string]any, key string) int {
	value, ok := claims[key].(float64)
	if !ok {
		return 0
	}
	switch value {
	case 1, 2:
		return int(value)
	default:
		return 0
	}
}
