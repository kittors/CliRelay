package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"github.com/tidwall/gjson"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/jsonview"
)

const (
	sessionStickyTTL     = time.Hour
	sessionStickyMaxKeys = 4096
)

type sessionStickyBinding struct {
	authID    string
	expiresAt time.Time
	// requests counts how many times this binding has been honoured. It bounds
	// how long one conversation may pin a single upstream account.
	requests   int
	lastUsedAt time.Time
}

// SessionStickySelector keeps a client session on the same auth while that auth
// remains a sensible target.
//
// Stickiness is a constraint layered on top of a distribution mode, not a
// distribution mode of its own: it only pins conversations that are already
// running. Every new conversation, and every conversation whose binding was
// released, is placed by the group's configured distribution.
type SessionStickySelector struct {
	mu       sync.Mutex
	bindings map[string]*sessionStickyBinding
	// fallback is used when no distribution resolver is wired (SDK embedders
	// constructing this selector directly).
	fallback     Selector
	distribution func(name string) Selector
	deps         *schedulerDeps
	maxKeys      int
}

func NewSessionStickySelector(fallback Selector) *SessionStickySelector {
	if fallback == nil {
		fallback = &RoundRobinSelector{}
	}
	return &SessionStickySelector{fallback: fallback}
}

// Pick serves the request on its session's bound auth when that binding still
// stands, and binds a new pick otherwise. The manager's own selection calls
// pick with the saturated accounts kept apart (see
// selector_session_sticky_saturation.go); Pick hands the same list for both.
func (s *SessionStickySelector) Pick(ctx context.Context, provider, model string, opts cliproxyexecutor.Options, auths []*Auth) (*Auth, error) {
	return s.pick(ctx, provider, model, opts, auths, auths)
}

// honourBinding returns the bound auth when the binding is still valid, and
// releases it otherwise. Releasing here (rather than only when the account goes
// unavailable) is what stops a long session from burning one account until it
// hits a 429.
func (s *SessionStickySelector) honourBinding(key, model string, available []*Auth, limits stickyLimits, now time.Time) *Auth {
	if s == nil || key == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	binding, ok := s.bindings[key]
	if !ok || binding == nil {
		return nil
	}
	if !binding.expiresAt.IsZero() && now.After(binding.expiresAt) {
		delete(s.bindings, key)
		return nil
	}
	if limits.maxRequests > 0 && binding.requests >= limits.maxRequests {
		delete(s.bindings, key)
		return nil
	}

	var bound *Auth
	for _, auth := range available {
		if auth != nil && auth.ID == binding.authID {
			bound = auth
			break
		}
	}
	if bound == nil {
		delete(s.bindings, key)
		return nil
	}
	if limits.releaseAtLoad > 0 && s.deps.quotaLoadRatio(bound, model) >= limits.releaseAtLoad {
		delete(s.bindings, key)
		return nil
	}

	binding.requests++
	binding.lastUsedAt = now
	binding.expiresAt = now.Add(sessionStickyTTL)
	s.deps.observeSelection(bound, now)
	return bound
}

func (s *SessionStickySelector) pickFallback(ctx context.Context, provider, model string, opts cliproxyexecutor.Options, auths []*Auth) (*Auth, error) {
	if s == nil {
		return (&RoundRobinSelector{}).Pick(ctx, provider, model, opts, auths)
	}
	if s.distribution != nil {
		if selector := s.distribution(distributionFromMetadata(opts.Metadata)); selector != nil {
			return selector.Pick(ctx, provider, model, opts, auths)
		}
	}
	if s.fallback != nil {
		return s.fallback.Pick(ctx, provider, model, opts, auths)
	}
	return (&RoundRobinSelector{}).Pick(ctx, provider, model, opts, auths)
}

func (s *SessionStickySelector) bind(key, authID string, now time.Time) {
	if s == nil || key == "" || authID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bindings == nil {
		s.bindings = make(map[string]*sessionStickyBinding)
	}
	s.evictIfNeededLocked(key, now)
	s.bindings[key] = &sessionStickyBinding{
		authID:     authID,
		expiresAt:  now.Add(sessionStickyTTL),
		requests:   1,
		lastUsedAt: now,
	}
}

// evictIfNeededLocked makes room for a new binding by dropping expired entries
// first and then the least recently used one. The previous implementation reset
// the whole map on overflow, which re-shuffled every live conversation onto a
// different account at once. Must be called with s.mu held.
func (s *SessionStickySelector) evictIfNeededLocked(incoming string, now time.Time) {
	limit := s.maxKeys
	if limit <= 0 {
		limit = sessionStickyMaxKeys
	}
	if _, exists := s.bindings[incoming]; exists || len(s.bindings) < limit {
		return
	}
	oldestKey := ""
	oldestAt := time.Time{}
	for key, binding := range s.bindings {
		if binding == nil || (!binding.expiresAt.IsZero() && now.After(binding.expiresAt)) {
			delete(s.bindings, key)
			continue
		}
		if oldestKey == "" || binding.lastUsedAt.Before(oldestAt) {
			oldestKey = key
			oldestAt = binding.lastUsedAt
		}
	}
	if len(s.bindings) >= limit && oldestKey != "" {
		delete(s.bindings, oldestKey)
	}
}

func (s *SessionStickySelector) deleteBinding(key string) {
	if s == nil || key == "" {
		return
	}
	s.mu.Lock()
	delete(s.bindings, key)
	s.mu.Unlock()
}

func sessionStickySelectionKey(provider string, opts cliproxyexecutor.Options, sessionKey string) string {
	sessionKey = strings.TrimSpace(sessionKey)
	if sessionKey == "" {
		return ""
	}
	scope := strings.TrimSpace(metadataStringValue(opts.Metadata, cliproxyexecutor.RouteGroupMetadataKey))
	if scope == "" {
		scope = strings.TrimSpace(metadataStringValue(opts.Metadata, "allowed-channel-groups"))
	}
	if scope == "" {
		scope = "default"
	}
	return tenantIDFromMetadata(opts.Metadata) + "|" + strings.ToLower(strings.TrimSpace(provider)) + "|" + strings.TrimSpace(opts.SourceFormat.String()) + "|" + scope + "|" + sessionKey
}

func sessionStickyKey(opts cliproxyexecutor.Options) string {
	if key := metadataStringValue(opts.Metadata, cliproxyexecutor.SessionStickyMetadataKey); key != "" {
		return key
	}
	if key := metadataStringValue(opts.Metadata, cliproxyexecutor.ExecutionSessionMetadataKey); key != "" {
		return "execution:" + key
	}
	if note, ok := opts.Metadata[bodySessionKeyMetadataKey].(*bodySessionKeyNote); ok && sameBytes(note.body, opts.OriginalRequest) {
		return note.key
	}
	return bodySessionStickyKey(opts.OriginalRequest)
}

// bodySessionKeyMetadataKey remembers, in the metadata of an execution, the
// session key read out of its body: every account picked for the request, and
// every look for a free slot while it waits for one, asks for it again, and
// reading it walks the whole conversation.
const bodySessionKeyMetadataKey = "body_session_sticky_key"

type bodySessionKeyNote struct {
	// body is the OriginalRequest the key was read from.
	body []byte
	key  string
}

// rememberBodySessionKey notes the session key of a request that names its
// session nowhere but in its body.
func rememberBodySessionKey(opts cliproxyexecutor.Options) {
	if opts.Metadata == nil || len(opts.OriginalRequest) == 0 ||
		metadataStringValue(opts.Metadata, cliproxyexecutor.SessionStickyMetadataKey) != "" ||
		metadataStringValue(opts.Metadata, cliproxyexecutor.ExecutionSessionMetadataKey) != "" {
		return
	}
	opts.Metadata[bodySessionKeyMetadataKey] = &bodySessionKeyNote{body: opts.OriginalRequest, key: sessionStickyKey(opts)}
}

// SessionKeyFromRequestBody derives a stable session identity from an inbound
// request body for clients that send no session header at all.
//
// Selection already falls back to this when the header is missing, which is why
// such a client still keeps one conversation pinned to one auth. Executors need
// the same value to build an upstream prompt cache key, and they must derive it
// from this function rather than reimplementing the fallback: the two would
// drift, and a cache key that disagrees with the sticky binding names a session
// the selected account never saw.
func SessionKeyFromRequestBody(body []byte) string {
	return bodySessionStickyKey(body)
}

func bodySessionStickyKey(body []byte) string {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return ""
	}
	return SessionKeyFromParsedBody(jsonview.ParseObject(body))
}

// SessionKeyFromParsedBody is SessionKeyFromRequestBody for a caller that has
// checked the body and read its top level already. Both walk the whole
// conversation.
func SessionKeyFromParsedBody(body jsonview.Object) string {
	paths := []string{
		"session_id",
		"sessionId",
		"conversation_id",
		"conversationId",
		"prompt_cache_key",
		"promptCacheKey",
		"metadata.session_id",
		"metadata.conversation_id",
		"metadata.user_id.session_id",
		"metadata.user_id",
	}
	for _, path := range paths {
		if key := strings.TrimSpace(body.View(path).String()); key != "" {
			return path + ":" + key
		}
	}
	if text := cacheControlStickyText(body); text != "" {
		return "cache_control:" + shortStableHash(text)
	}
	if text := firstUserStickyText(body); text != "" {
		return "first_user:" + shortStableHash(text)
	}
	return ""
}

func cacheControlStickyText(body jsonview.Object) string {
	var builder strings.Builder
	appendCacheControlText(&builder, body.View("system"))
	messages := body.View("messages")
	if messages.IsArray() {
		messages.ForEach(func(_, msg gjson.Result) bool {
			appendCacheControlText(&builder, msg.Get("content"))
			return true
		})
	}
	return builder.String()
}

func appendCacheControlText(builder *strings.Builder, value gjson.Result) {
	if builder == nil || !value.Exists() {
		return
	}
	if value.IsArray() {
		value.ForEach(func(_, item gjson.Result) bool {
			if item.Get("cache_control.type").String() == "ephemeral" {
				appendContentText(builder, item)
			}
			return true
		})
		return
	}
	if value.Get("cache_control.type").String() == "ephemeral" {
		appendContentText(builder, value)
	}
}

func firstUserStickyText(body jsonview.Object) string {
	if input := body.View("input"); input.Exists() {
		if input.Type == gjson.String {
			return strings.TrimSpace(input.String())
		}
		if input.IsArray() {
			if text := firstInputText(input); text != "" {
				return text
			}
		}
	}
	messages := body.View("messages")
	if !messages.IsArray() {
		return ""
	}
	var text string
	messages.ForEach(func(_, msg gjson.Result) bool {
		if msg.Get("role").String() != "user" {
			return true
		}
		var builder strings.Builder
		appendContentText(&builder, msg.Get("content"))
		text = strings.TrimSpace(builder.String())
		return false
	})
	return text
}

func firstInputText(input gjson.Result) string {
	var text string
	input.ForEach(func(_, item gjson.Result) bool {
		if item.Type == gjson.String {
			text = strings.TrimSpace(item.String())
			return false
		}
		switch item.Get("role").String() {
		case "user", "system", "developer":
			var builder strings.Builder
			appendContentText(&builder, item.Get("content"))
			text = strings.TrimSpace(builder.String())
			return text == ""
		default:
			if item.Get("type").String() == "input_text" {
				text = strings.TrimSpace(item.Get("text").String())
				return text == ""
			}
		}
		return true
	})
	return text
}

func appendContentText(builder *strings.Builder, value gjson.Result) {
	if builder == nil || !value.Exists() {
		return
	}
	if value.Type == gjson.String {
		_, _ = builder.WriteString(value.String())
		return
	}
	if text := strings.TrimSpace(value.Get("text").String()); text != "" {
		_, _ = builder.WriteString(text)
		return
	}
	if !value.IsArray() {
		return
	}
	value.ForEach(func(_, item gjson.Result) bool {
		if item.Type == gjson.String {
			_, _ = builder.WriteString(item.String())
			return true
		}
		switch item.Get("type").String() {
		case "text", "input_text":
			if text := item.Get("text").String(); text != "" {
				_, _ = builder.WriteString(text)
			}
		}
		return true
	})
}

func shortStableHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:16])
}
