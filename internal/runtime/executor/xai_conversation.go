package executor

import (
	"context"
	"strings"

	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const xaiConversationHeader = "X-Grok-Conv-Id"

// withXAIConversationID gives a conversation one id for all of its turns and
// sends it as prompt_cache_key. The request headers name the same id.
//
// The Grok CLI does exactly that: one conversation id per conversation, which is
// also the prompt cache key. Callers that are not the CLI name none, or a key of
// their own, and every turn used to leave as a new conversation with a random
// id. xAI routes a conversation to the server that holds its cache by this key,
// so turns kept landing on others: in the four days before 2026-12-30, 34% of
// the follow-up turns sent through Chat Completions missed a cache that existed.
//
// The id is derived the way codexChatPromptCacheKey derives Codex's, from the
// account, the tenant, the caller's API key and the conversation, so it needs no
// shared state and never links two callers or two accounts. The model is not
// part of it: switching models does not start a new conversation in the CLI.
//
// source is the request as the client sent it, body the one for xAI.
func withXAIConversationID(ctx context.Context, auth *cliproxyauth.Auth, opts cliproxyexecutor.Options, source, body []byte) []byte {
	own := strings.TrimSpace(gjson.GetBytes(body, "prompt_cache_key").String())
	conversation := strings.TrimSpace(identityFingerprintHeadersFromContext(ctx).Get(xaiConversationHeader))
	if conversation != "" {
		// A Grok CLI names its conversation itself.
		if own != "" {
			return body
		}
	} else if conversation = xaiConversationID(ctx, auth, opts, own, source); conversation == "" {
		return body
	}
	updated, err := sjson.SetBytes(body, "prompt_cache_key", conversation)
	if err != nil {
		return body
	}
	return updated
}

func xaiConversationID(ctx context.Context, auth *cliproxyauth.Auth, opts cliproxyexecutor.Options, own string, source []byte) string {
	account := sessionIsolationScope(auth)
	if account == "" {
		return ""
	}
	conversation := ""
	if own != "" {
		conversation = "prompt_cache_key:" + own
	} else if conversation = codexSessionPromptCacheSeed(opts, source); conversation == "" {
		return ""
	}
	tenant := cliproxyauth.NormalizedTenantID(metadataText(opts.Metadata, cliproxyexecutor.TenantMetadataKey))
	return deriveStableUUIDv4(strings.Join([]string{
		"clirelay:grok-conversation:v1",
		account,
		tenant,
		codexDownstreamKeyDigest(ctx),
		conversation,
	}, "\x00"))
}
