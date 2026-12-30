package executor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identityfingerprint"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/tlsfingerprint"
	internalusage "github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// Repetition guard headers sent by xai-org/grok-build
// (crates/codegen/xai-grok-sampler/src/client.rs,
// xai-grok-sampling-types/src/doom_loop.rs) on streaming /responses requests
// to cli-chat-proxy.grok.com so upstream cuts doom loops early.
const (
	xaiDoomLoopCheckHeader         = "X-Grok-Doom-Loop-Check"
	xaiDoomLoopCheckDefault        = "1024"
	xaiExactRepetitionCheckHeader  = "X-Grok-Exact-Repetition-Check"
	xaiExactRepetitionCheckDefault = "64"
)

// xaiCLIHeaderOrder mirrors the header emission order of xai-org/grok-build
// (reqwest 0.12 + hyper/h2) on cli-chat-proxy.grok.com requests.
var xaiCLIHeaderOrder = []string{
	"content-type",
	"authorization",
	"accept",
	"x-xai-token-auth",
	"x-authenticateresponse",
	"x-grok-client-identifier",
	"x-grok-client-version",
	"x-grok-client-mode",
	"x-grok-conv-id",
	"x-grok-conv-group-id",
	"x-grok-req-id",
	"x-grok-model-override",
	"x-grok-session-id",
	"x-grok-agent-id",
	"x-grok-user-id",
	"x-grok-turn-idx",
	"x-grok-transient-retry",
	"x-grok-deployment-id",
	"x-grok-doom-loop-check",
	"x-grok-exact-repetition-check",
	"x-userid",
	"traceparent",
	"user-agent",
	"content-encoding",
	"content-length",
}

// xaiIdentityFingerprint resolves the Grok client identity the account's
// requests go out with, and the x-grok-client-mode learned with it ("" when
// its bundle had none).
func xaiIdentityFingerprint(cfg *config.Config, auth *cliproxyauth.Auth, ctx context.Context) (config.XAIIdentityFingerprintConfig, string, bool) {
	if cfg == nil || !cfg.IdentityFingerprint.XAI.Enabled {
		return config.XAIIdentityFingerprintConfig{}, "", false
	}
	learned := observeRuntimeIdentityFingerprint(identityfingerprint.ProviderXAI, auth, ctx)
	resolved, effective := identityfingerprint.ResolveXAI(cfg.IdentityFingerprint.XAI, learned)
	return resolved, identityfingerprint.XAIClientMode(effective), true
}

func applyXAIIdentityFingerprintHeaders(headers http.Header, fp config.XAIIdentityFingerprintConfig, clientMode string) {
	if headers == nil {
		return
	}
	if strings.TrimSpace(fp.UserAgent) != "" {
		headers.Set("User-Agent", fp.UserAgent)
	}
	if strings.TrimSpace(fp.ClientIdentifier) != "" {
		headers.Set("X-Grok-Client-Identifier", fp.ClientIdentifier)
	}
	if strings.TrimSpace(fp.ClientVersion) != "" {
		headers.Set("X-Grok-Client-Version", fp.ClientVersion)
	}
	mode := strings.TrimSpace(clientMode)
	if mode == "" {
		mode = internalusage.DefaultXAIClientMode(fp.ClientIdentifier)
	}
	if mode != "" {
		headers.Set("X-Grok-Client-Mode", mode)
	}
	if convID := strings.TrimSpace(fp.GrokConversationID); convID != "" && strings.TrimSpace(headers.Get("X-Grok-Conv-Id")) == "" {
		headers.Set("X-Grok-Conv-Id", convID)
	}
	for key, value := range fp.CustomHeaders {
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if key == "" || value == "" || isXAIFingerprintRuntimeBlockedHeader(key) {
			continue
		}
		headers.Set(key, value)
	}
}

// applyXAIPassthroughHeaders forwards what a Grok CLI caller says about its
// conversation. Who the account is stays the account's: the caller's agent,
// user and deployment ids belong to its own computer and login, and sent beside
// this account's token they would name somebody else.
func applyXAIPassthroughHeaders(headers, inbound http.Header) {
	if headers == nil || inbound == nil {
		return
	}
	for _, key := range []string{
		"X-Grok-Session-Id",
		"X-Grok-Req-Id",
		"X-Grok-Conv-Id",
		"X-Grok-Conv-Group-Id",
		"X-Grok-Model-Override",
		"X-Grok-Turn-Idx",
		"X-Grok-Transient-Retry",
		"Traceparent",
	} {
		if value := strings.TrimSpace(inbound.Get(key)); value != "" {
			headers.Set(key, value)
		}
	}
}

// applyXAICLIProtocolDefaults fills the standard xai-org/grok-build protocol
// headers for cli-chat-proxy.grok.com when the caller is not a native Grok CLI
// (e.g. an OpenAI/Anthropic SDK). Existing passthrough headers always win.
// conversationID is the request's prompt_cache_key, see withXAIConversationID.
func applyXAICLIProtocolDefaults(headers http.Header, auth *cliproxyauth.Auth, modelOverride, conversationID string) {
	if headers == nil {
		return
	}
	headers.Set("X-AuthenticateResponse", "authenticate-response")
	if strings.TrimSpace(headers.Get("X-Grok-Agent-Id")) == "" {
		headers.Set("X-Grok-Agent-Id", deriveXAIAgentID(auth))
	}
	if strings.TrimSpace(headers.Get("X-Grok-Req-Id")) == "" {
		headers.Set("X-Grok-Req-Id", uuid.NewString())
	}
	if strings.TrimSpace(headers.Get("X-Grok-User-Id")) == "" {
		if userID := xaiQuotaProbeUserID(auth); userID != "" {
			headers.Set("X-Grok-User-Id", userID)
		}
	}
	if strings.TrimSpace(headers.Get("X-Grok-Model-Override")) == "" && strings.TrimSpace(modelOverride) != "" {
		headers.Set("X-Grok-Model-Override", strings.TrimSpace(modelOverride))
	}

	sessionID := strings.TrimSpace(headers.Get("X-Grok-Session-Id"))
	convID := strings.TrimSpace(headers.Get(xaiConversationHeader))
	if convID == "" {
		switch conversationID = strings.TrimSpace(conversationID); {
		case conversationID != "":
			convID = conversationID
		case sessionID != "":
			convID = sessionID
		default:
			convID = uuid.NewString()
		}
		headers.Set(xaiConversationHeader, convID)
	}
	if sessionID == "" {
		sessionID = convID
		headers.Set("X-Grok-Session-Id", sessionID)
	}
	if strings.TrimSpace(headers.Get("X-Grok-Conv-Group-Id")) == "" {
		headers.Set("X-Grok-Conv-Group-Id", deriveXAIConvGroupID(sessionID))
	}
	if strings.TrimSpace(headers.Get("Traceparent")) == "" {
		headers.Set("Traceparent", newW3CTraceparent())
	}
}

func applyXAICLIRepetitionGuardHeaders(headers, inbound http.Header) {
	if headers == nil {
		return
	}
	setGuardHeader := func(key, defaultValue string) {
		if inbound != nil {
			if value := strings.TrimSpace(inbound.Get(key)); value != "" {
				headers.Set(key, value)
				return
			}
		}
		if strings.TrimSpace(headers.Get(key)) == "" {
			headers.Set(key, defaultValue)
		}
	}
	setGuardHeader(xaiDoomLoopCheckHeader, xaiDoomLoopCheckDefault)
	setGuardHeader(xaiExactRepetitionCheckHeader, xaiExactRepetitionCheckDefault)
}

// deriveXAIAgentID produces an account-stable machine/agent UUIDv5 so a single
// Grok Build account does not rotate agent IDs on every request while distinct
// accounts never share one.
func deriveXAIAgentID(auth *cliproxyauth.Auth) string {
	if accountKey := internalusage.ResolveAccountTransportIsolationKey(auth); accountKey != "" {
		return uuid.NewSHA1(uuid.NameSpaceOID, []byte("xai:grok-build:agent:"+accountKey)).String()
	}
	return uuid.NewString()
}

// deriveXAIConvGroupID matches official xai-org/grok-build's exact derivation:
// UUIDv5(NAMESPACE_OID, "xai:grok-build:conversation-group:" + rootSessionID).
func deriveXAIConvGroupID(rootSessionID string) string {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte("xai:grok-build:conversation-group:"+strings.TrimSpace(rootSessionID))).String()
}

func newW3CTraceparent() string {
	var buf [24]byte
	_, _ = rand.Read(buf[:])
	// W3C Trace Context forbids all-zero trace-id or parent-id.
	buf[0] |= 1
	buf[16] |= 1
	return "00-" + hex.EncodeToString(buf[:16]) + "-" + hex.EncodeToString(buf[16:]) + "-01"
}

func withXAIHeaderOrder(req *http.Request) *http.Request {
	if req == nil {
		return nil
	}
	return req.WithContext(tlsfingerprint.WithHeaderOrder(req.Context(), xaiCLIHeaderOrder))
}

func isXAIFingerprintRuntimeBlockedHeader(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "authorization", "content-type", "accept", "connection", "user-agent",
		"x-xai-token-auth", "x-authenticateresponse",
		"x-grok-client-identifier", "x-grok-client-version", "x-grok-client-mode", "x-grok-conv-id":
		return true
	default:
		return false
	}
}
