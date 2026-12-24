package executor

import (
	"bytes"
	"context"
	"net/http"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func (e *CodexExecutor) cacheHelper(ctx context.Context, auth *cliproxyauth.Auth, from sdktranslator.Format, url string, req cliproxyexecutor.Request, rawJSON []byte, opts cliproxyexecutor.Options) (*http.Request, error) {
	httpReq, _, err := e.cacheRequest(ctx, auth, from, url, req, rawJSON, opts)
	return httpReq, err
}

// cacheRequest is cacheHelper also returning the body as sent, prompt_cache_key
// included, for callers that read it again (codex_incremental.go).
func (e *CodexExecutor) cacheRequest(ctx context.Context, auth *cliproxyauth.Auth, from sdktranslator.Format, url string, req cliproxyexecutor.Request, rawJSON []byte, opts cliproxyexecutor.Options) (*http.Request, []byte, error) {
	var cache codexCache
	if from == "claude" {
		userIDResult := gjson.GetBytes(req.Payload, "metadata.user_id")
		if userIDResult.Exists() {
			key := codexPromptCacheMapKey(auth, req.Model, userIDResult.String())
			cache.ID = getOrCreateCodexCacheID(key, codexClaudePromptCacheTTL, uuid.NewString)
		}
	} else if from == "openai-response" {
		promptCacheKey := gjson.GetBytes(req.Payload, "prompt_cache_key")
		if promptCacheKey.Exists() {
			cache.ID = codexAccountScopedExplicitSessionID(auth, promptCacheKey.String())
		} else {
			// Third-party Responses clients often send no session identifier at
			// all. Leaving the key off costs them most of the prefix cache, so
			// derive one the same way selection derives the sticky binding.
			cache.ID = codexSyntheticSessionID(auth, req.Model, codexSessionPromptCacheSeed(opts, req.Payload))
		}
	} else if from == "openai" {
		// Chat Completions carries no Codex session identity of its own; see
		// codex_chat_cache_key.go for how one is derived and why only part of the
		// usual header set goes with it.
		cache.ID = codexChatPromptCacheKey(ctx, auth, req.Model, opts, req.Payload)
	}

	if cache.ID != "" {
		rawJSON, _ = sjson.SetBytes(rawJSON, "prompt_cache_key", cache.ID)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(rawJSON))
	if err != nil {
		return nil, nil, err
	}
	for key, values := range codexPromptCacheSessionHeaders(e.cfg, from, cache.ID) {
		httpReq.Header[key] = values
	}
	return httpReq, rawJSON, nil
}

// codexPromptCacheSessionHeaders are the session headers that go with a prompt
// cache key. The incremental websocket handshake sends the same ones, so a turn
// moved onto the socket keeps the cache routing it had over HTTP.
func codexPromptCacheSessionHeaders(cfg *config.Config, from sdktranslator.Format, cacheID string) http.Header {
	headers := http.Header{}
	if cacheID == "" {
		return headers
	}
	if from == "openai" {
		if codexChatSessionHeaderApplies(cfg) {
			headers.Set("Session_id", cacheID)
		}
		return headers
	}
	headers.Set("Conversation_id", cacheID)
	headers.Set("Session_id", cacheID)
	return headers
}
