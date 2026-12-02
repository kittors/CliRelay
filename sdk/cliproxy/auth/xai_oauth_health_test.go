package auth

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/routetrace"
)

func xaiOAuthAccount(id, accessToken, refreshToken string) *Auth {
	meta := map[string]any{
		"type":         "xai",
		"auth_kind":    "oauth",
		"email":        "grok@example.com",
		"access_token": accessToken,
		"expired":      time.Now().Add(6 * time.Hour).UTC().Format(time.RFC3339),
	}
	if refreshToken != "" {
		meta["refresh_token"] = refreshToken
	}
	return &Auth{
		ID:       id,
		Provider: "xai",
		Status:   StatusActive,
		Metadata: meta,
	}
}

func xai401(m *Manager, id, model, body string) {
	m.MarkResult(context.Background(), Result{
		AuthID:   id,
		Provider: "xai",
		Model:    model,
		Success:  false,
		Error:    &Error{HTTPStatus: http.StatusUnauthorized, Message: body},
	})
}

func TestXAIOAuth401WithRefreshTokenSchedulesImmediateRefreshAndShortCooldown(t *testing.T) {
	m := NewManager(nil, nil, nil)
	account := xaiOAuthAccount("xai-oauth-1", "expired-access", "valid-refresh")
	account.ModelStates = map[string]*ModelState{
		"grok-4.7":            {Status: StatusActive},
		"grok-4.7-build-fast": {Status: StatusActive},
	}
	registerAuth(t, m, account)

	before := time.Now()
	xai401(m, account.ID, "grok-4.7", `{"error":"Invalid or expired credentials (auth_kind=bearer, x_xai_token_auth=xai-grok-cli, upstream=PermissionDenied, reason=no auth context)"}`)

	got, ok := m.GetByID(account.ID)
	if !ok || got == nil {
		t.Fatalf("auth %s missing", account.ID)
	}
	if !m.shouldRefresh(got, time.Now()) {
		t.Fatal("shouldRefresh = false, want true so the refresh loop immediately renews the expired xAI token")
	}
	state := got.ModelStates["grok-4.7"]
	if state == nil || !state.Unavailable {
		t.Fatalf("grok-4.7 state = %+v, want short unavailable cooldown", state)
	}
	if wait := state.NextRetryAfter.Sub(before); wait < xaiOAuthRefreshCooldown-2*time.Second || wait > xaiOAuthRefreshCooldown+5*time.Second {
		t.Fatalf("grok-4.7 cooldown = %v, want about %v (not 30m)", wait, xaiOAuthRefreshCooldown)
	}
	if reason := CooldownReasonOf(state.LastError, state.Quota); reason != CooldownReasonTokenRefreshing {
		t.Fatalf("CooldownReasonOf = %q, want %q", reason, CooldownReasonTokenRefreshing)
	}
	sibling := got.ModelStates["grok-4.7-build-fast"]
	if sibling == nil || !sibling.Unavailable || sibling.NextRetryAfter.Sub(before) > xaiOAuthRefreshCooldown+5*time.Second {
		t.Fatalf("sibling state = %+v, want short cooldown aligned with primary model", sibling)
	}
	health, ok := got.Metadata[XAIOAuthHealthMetadataKey].(map[string]any)
	if !ok || health["status"] != xaiOAuthHealthStatusRefreshPending {
		t.Fatalf("xai_oauth_health = %#v, want status=%q", got.Metadata[XAIOAuthHealthMetadataKey], xaiOAuthHealthStatusRefreshPending)
	}
}

func TestXAIOAuth401WithoutRefreshTokenMarksReauthRequired(t *testing.T) {
	m := NewManager(nil, nil, nil)
	account := xaiOAuthAccount("xai-oauth-no-rt", "expired-access", "")
	registerAuth(t, m, account)

	xai401(m, account.ID, "grok-4.7", `{"error":"Invalid or expired credentials"}`)

	got, _ := m.GetByID(account.ID)
	if m.shouldRefresh(got, time.Now()) {
		t.Fatal("shouldRefresh = true with no refresh_token")
	}
	if !xaiOAuthReauthRequired(got) {
		t.Fatalf("expected xaiOAuthReauthRequired, got health=%#v", got.Metadata[XAIOAuthHealthMetadataKey])
	}
	if block := authBlockForModel(got, "grok-4.7-build-fast", time.Now().Add(time.Hour)); !block.blocked || CooldownReasonOf(block.lastErr, QuotaState{}) != CooldownReasonReauthRequired {
		t.Fatalf("block = %+v, want reauth_required block across models", block)
	}
}

func TestXAIApiKey401FallsBackToGenericUnauthorized(t *testing.T) {
	m := NewManager(nil, nil, nil)
	apiKeyAuth := &Auth{
		ID:         "xai-api-key-1",
		Provider:   "xai",
		Status:     StatusActive,
		Attributes: map[string]string{"api_key": "xai-static-key"},
		Metadata:   map[string]any{"type": "xai", "auth_kind": "api_key"},
	}
	registerAuth(t, m, apiKeyAuth)

	before := time.Now()
	xai401(m, apiKeyAuth.ID, "grok-4.7", `{"error":"Incorrect API key provided"}`)

	got, _ := m.GetByID(apiKeyAuth.ID)
	if _, hasHealth := got.Metadata[XAIOAuthHealthMetadataKey]; hasHealth {
		t.Fatalf("API key auth unexpectedly wrote xai_oauth_health: %#v", got.Metadata[XAIOAuthHealthMetadataKey])
	}
	state := got.ModelStates["grok-4.7"]
	if state == nil || state.NextRetryAfter.Sub(before) < 29*time.Minute {
		t.Fatalf("API key 401 state = %+v, want generic 30m unauthorized cooldown", state)
	}
}

func TestClonedAuthTokenRefreshClears401CooldownButPreserves429Quota(t *testing.T) {
	ctx := context.Background()
	reg := &resumeRecordingRegistry{}
	m := NewManager(nil, nil, nil)
	m.SetModelRegistry(reg)

	// Use a generic 401 provider AND an xAI OAuth account to verify both
	// cloned-in-place refreshes (like management status-refresh and background
	// refreshAuth) and peer credential adoption clear 401 cooldowns cleanly.
	account := xaiOAuthAccount("xai-cloned-refresh", "old-access-token", "old-refresh-token")
	registerAuth(t, m, account)

	// Force a 30-minute unauthorized cooldown (simulating an expired token 401)
	// alongside a genuine 429 quota cooldown on another model.
	m.MarkResult(ctx, Result{
		AuthID:   account.ID,
		Provider: "xai",
		Model:    "grok-4.7",
		Success:  false,
		Error:    &Error{HTTPStatus: http.StatusUnauthorized, Message: "Invalid or expired credentials"},
	})
	retryAfter := 2 * time.Hour
	m.MarkResult(ctx, Result{
		AuthID:     account.ID,
		Provider:   "xai",
		Model:      "grok-quota",
		Success:    false,
		RetryAfter: &retryAfter,
		Error:      &Error{Code: "usage_limit_reached", Message: "weekly quota exhausted", HTTPStatus: http.StatusTooManyRequests},
	})

	// 1. Plain config edit on a cloned Auth with unchanged tokens must KEEP the 401 cooldown.
	sameTokenClone, _ := m.GetByID(account.ID)
	sameTokenClone.ProxyID = "sg-proxy-1"
	edited, err := m.Update(ctx, sameTokenClone)
	if err != nil {
		t.Fatalf("plain cloned Update: %v", err)
	}
	if edited.ModelStates["grok-4.7"] == nil || !edited.ModelStates["grok-4.7"].Unavailable {
		t.Fatalf("plain cloned Update unexpectedly cleared 401 state: %+v", edited.ModelStates["grok-4.7"])
	}

	// 2. Refresh mutating a cloned Auth (exact path used by management
	// status-refresh and background refreshAuth) must clear the 401 cooldown on
	// grok-4.7, resume the model in the registry, reset xai_oauth_health to
	// active, and preserve the 429 quota cooldown on grok-quota.
	refreshedClone, _ := m.GetByID(account.ID)
	refreshedClone.Metadata["access_token"] = "fresh-access-token"
	refreshedClone.Metadata["refresh_token"] = "fresh-refresh-token"
	refreshedClone.Metadata["expired"] = time.Now().Add(6 * time.Hour).UTC().Format(time.RFC3339)

	updated, err := m.UpdateRefreshed(WithCredentialRefresh(ctx), refreshedClone, SnapshotMetadata(edited.Metadata))
	if err != nil {
		t.Fatalf("UpdateRefreshed: %v", err)
	}
	if updated.ModelStates["grok-4.7"] != nil {
		t.Fatalf("401 cooldown survived cloned token refresh: %+v", updated.ModelStates["grok-4.7"])
	}
	if !slices.Contains(reg.resumed, account.ID+"/grok-4.7") {
		t.Fatalf("registry ResumeClientModel not called for grok-4.7, got %v", reg.resumed)
	}
	if quotaState := updated.ModelStates["grok-quota"]; quotaState == nil || !quotaState.Quota.Exceeded || !quotaState.Unavailable {
		t.Fatalf("429 quota cooldown was not preserved: %+v", quotaState)
	}
	if !updated.Quota.Exceeded {
		t.Fatalf("auth-level 429 quota cooldown should remain active: %+v", updated.Quota)
	}
	health, _ := updated.Metadata[XAIOAuthHealthMetadataKey].(map[string]any)
	if health["status"] != xaiOAuthHealthStatusActive {
		t.Fatalf("xai_oauth_health = %#v, want status=active", health)
	}

	// 2b. A cloned-in-place refresh on an account that only had a 401 cooldown
	// (the exact management status-refresh path) returns straight to schedulable.
	only401 := xaiOAuthAccount("xai-401-only", "old-access-token", "old-refresh-token")
	registerAuth(t, m, only401)
	xai401(m, only401.ID, "grok-4.7", `{"error":"Invalid or expired credentials"}`)
	only401Clone, _ := m.GetByID(only401.ID)
	only401Clone.Metadata["access_token"] = "fresh-access-token"
	only401Clone.Metadata["refresh_token"] = "fresh-refresh-token"
	only401Updated, err := m.UpdateRefreshed(WithCredentialRefresh(ctx), only401Clone, SnapshotMetadata(only401.Metadata))
	if err != nil {
		t.Fatalf("UpdateRefreshed(401-only): %v", err)
	}
	if block := authBlockForModel(only401Updated, "grok-4.7", time.Now()); block.blocked {
		t.Fatalf("401-only account remained blocked after cloned token refresh: %+v", block)
	}
	if only401Updated.Status != StatusActive || only401Updated.Unavailable {
		t.Fatalf("401-only account status=%q unavailable=%v, want active/false", only401Updated.Status, only401Updated.Unavailable)
	}

	// 3. Peer node adopting a newly rotated token via AdoptPersistedCredential
	// must also lift its local 401 cooldown immediately.
	peerReg := &resumeRecordingRegistry{}
	peer := NewManager(nil, nil, nil)
	peer.SetModelRegistry(peerReg)
	peerAccount := xaiOAuthAccount("xai-peer", "old-access-token", "old-refresh-token")
	registerAuth(t, peer, peerAccount)
	xai401(peer, peerAccount.ID, "grok-4.7", `{"error":"Invalid or expired credentials"}`)

	persistedLatest := xaiOAuthAccount("xai-peer", "peer-rotated-access", "peer-rotated-refresh")
	adopted := peer.AdoptPersistedCredential(ctx, persistedLatest)
	if adopted.ModelStates["grok-4.7"] != nil {
		t.Fatalf("peer 401 cooldown survived AdoptPersistedCredential: %+v", adopted.ModelStates["grok-4.7"])
	}
	if block := authBlockForModel(adopted, "grok-4.7", time.Now()); block.blocked {
		t.Fatalf("peer account remained blocked after adopting rotated token: %+v", block)
	}
	if !slices.Contains(peerReg.resumed, peerAccount.ID+"/grok-4.7") {
		t.Fatalf("peer registry ResumeClientModel not called, got %v", peerReg.resumed)
	}
}

type xaiRefreshStubExecutor struct {
	provider   string
	refreshErr error
	onRefresh  func(*Auth) (*Auth, error)
}

func (e *xaiRefreshStubExecutor) Identifier() string { return e.provider }
func (e *xaiRefreshStubExecutor) Execute(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, nil
}
func (e *xaiRefreshStubExecutor) ExecuteStream(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	return nil, nil
}
func (e *xaiRefreshStubExecutor) Refresh(_ context.Context, a *Auth) (*Auth, error) {
	if e.onRefresh != nil {
		return e.onRefresh(a)
	}
	if e.refreshErr != nil {
		return nil, e.refreshErr
	}
	return a, nil
}
func (e *xaiRefreshStubExecutor) CountTokens(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, nil
}
func (e *xaiRefreshStubExecutor) HttpRequest(context.Context, *Auth, *http.Request) (*http.Response, error) {
	return nil, nil
}

func TestXAIOAuth401AutoRefreshRecoversEndToEnd(t *testing.T) {
	reg := &resumeRecordingRegistry{}
	m := NewManager(nil, nil, nil)
	m.SetModelRegistry(reg)
	m.RegisterExecutor(&xaiRefreshStubExecutor{
		provider: "xai",
		onRefresh: func(a *Auth) (*Auth, error) {
			a.Metadata["access_token"] = "renewed-access-token"
			a.Metadata["refresh_token"] = "renewed-refresh-token"
			a.Metadata["expired"] = time.Now().Add(6 * time.Hour).UTC().Format(time.RFC3339)
			return a, nil
		},
	})

	account := xaiOAuthAccount("xai-e2e-recover", "expired-access-token", "valid-refresh-token")
	registerAuth(t, m, account)

	xai401(m, account.ID, "grok-4.7", `{"error":"Invalid or expired credentials"}`)

	m.checkRefreshes(context.Background())
	if err := m.WaitForRefreshes(context.Background()); err != nil {
		t.Fatalf("WaitForRefreshes: %v", err)
	}

	got, _ := m.GetByID(account.ID)
	if got.Metadata["access_token"] != "renewed-access-token" {
		t.Fatalf("access_token = %v, want renewed-access-token", got.Metadata["access_token"])
	}
	if block := authBlockForModel(got, "grok-4.7", time.Now()); block.blocked {
		t.Fatalf("account remained blocked after background auto-refresh: %+v", block)
	}
	if !slices.Contains(reg.resumed, account.ID+"/grok-4.7") {
		t.Fatalf("registry ResumeClientModel not called after auto-refresh: %v", reg.resumed)
	}
	health, _ := got.Metadata[XAIOAuthHealthMetadataKey].(map[string]any)
	if health["status"] != xaiOAuthHealthStatusActive {
		t.Fatalf("xai_oauth_health = %#v, want status=active", health)
	}
}

func TestXAIOAuthPermanentRefreshFailureStopsLoopAndBlocksSelection(t *testing.T) {
	m := NewManager(nil, nil, nil)
	exec := &xaiRefreshStubExecutor{
		provider: "xai",
		refreshErr: &PermanentAuthError{
			Reason: "invalid_grant",
			Cause:  errors.New("xai token request failed with status 400: {\"error\":\"invalid_grant\"}"),
		},
	}
	m.RegisterExecutor(exec)

	account := xaiOAuthAccount("xai-perm-fail", "expired-access", "dead-refresh")
	account.Metadata["expired"] = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	registerAuth(t, m, account)

	m.refreshAuth(context.Background(), account.ID)

	got, _ := m.GetByID(account.ID)
	if !xaiOAuthReauthRequired(got) {
		t.Fatalf("expected xaiOAuthReauthRequired after permanent refresh failure, got health=%#v", got.Metadata[XAIOAuthHealthMetadataKey])
	}
	if m.shouldRefresh(got, time.Now().Add(time.Hour)) {
		t.Fatal("shouldRefresh = true after permanent refresh failure; dead refresh token would loop forever")
	}
	if block := authBlockForModel(got, "grok-4.7", time.Now().Add(time.Hour)); !block.blocked || CooldownReasonOf(block.lastErr, QuotaState{}) != CooldownReasonReauthRequired {
		t.Fatalf("block = %+v, want reauth_required block", block)
	}

	// Operator ClearQuotaStatus lifts the block cleanly.
	if changed, err := m.ClearQuotaStatus(context.Background(), account.ID); err != nil || !changed {
		t.Fatalf("ClearQuotaStatus = (%v, %v), want (true, nil)", changed, err)
	}
	cleared, _ := m.GetByID(account.ID)
	if block := authBlockForModel(cleared, "grok-4.7", time.Now()); block.blocked {
		t.Fatalf("cleared xAI account remained blocked: %+v", block)
	}
}

type cancelableStreamExecutor struct {
	provider        string
	emitCancelError bool
	started         chan struct{}
}

func (e *cancelableStreamExecutor) Identifier() string { return e.provider }
func (e *cancelableStreamExecutor) Execute(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, nil
}
func (e *cancelableStreamExecutor) ExecuteStream(ctx context.Context, _ *Auth, _ cliproxyexecutor.Request, _ cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	ch := make(chan cliproxyexecutor.StreamChunk, 2)
	go func() {
		defer close(ch)
		ch <- cliproxyexecutor.StreamChunk{Payload: []byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n")}
		close(e.started)
		<-ctx.Done()
		if e.emitCancelError {
			ch <- cliproxyexecutor.StreamChunk{Err: ctx.Err()}
		}
	}()
	return &cliproxyexecutor.StreamResult{Chunks: ch}, nil
}
func (e *cancelableStreamExecutor) Refresh(_ context.Context, a *Auth) (*Auth, error) { return a, nil }
func (e *cancelableStreamExecutor) CountTokens(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, nil
}
func (e *cancelableStreamExecutor) HttpRequest(context.Context, *Auth, *http.Request) (*http.Response, error) {
	return nil, nil
}

func TestStreamClientCancelDoesNotClearExisting401Cooldown(t *testing.T) {
	for _, emitErr := range []bool{true, false} {
		name := "silent_close"
		if emitErr {
			name = "emit_context_canceled"
		}
		t.Run(name, func(t *testing.T) {
			m := NewManager(nil, nil, nil)
			exec := &cancelableStreamExecutor{
				provider:        "openai-compatibility",
				emitCancelError: emitErr,
				started:         make(chan struct{}),
			}
			m.RegisterExecutor(exec)
			registerAuth(t, m, &Auth{ID: "acct-stream-cancel", Provider: "openai-compatibility", Status: StatusActive})

			traceCtx, rec := tracedContext()
			streamCtx, cancel := context.WithCancel(traceCtx)
			streamRes, err := m.ExecuteStream(streamCtx, []string{"openai-compatibility"}, cliproxyexecutor.Request{Model: "grok-4.7"}, cliproxyexecutor.Options{Stream: true})
			if err != nil {
				t.Fatalf("ExecuteStream: %v", err)
			}

			// Consume first chunk so the stream is active, then record a 30m 401
			// cooldown from a concurrent request on the same model.
			<-exec.started
			<-streamRes.Chunks
			m.MarkResult(context.Background(), Result{
				AuthID:   "acct-stream-cancel",
				Provider: "openai-compatibility",
				Model:    "grok-4.7",
				Success:  false,
				Error:    &Error{HTTPStatus: http.StatusUnauthorized, Message: "expired"},
			})
			beforeCancel, _ := m.GetByID("acct-stream-cancel")
			wantUntil := beforeCancel.ModelStates["grok-4.7"].NextRetryAfter
			if wantUntil.IsZero() {
				t.Fatal("expected active 401 cooldown before stream cancel")
			}

			// Client disconnects the long-lived stream; drain remaining chunks.
			cancel()
			for range streamRes.Chunks {
			}

			afterCancel, _ := m.GetByID("acct-stream-cancel")
			state := afterCancel.ModelStates["grok-4.7"]
			if state == nil || !state.Unavailable || !state.NextRetryAfter.Equal(wantUntil) {
				t.Fatalf("client cancel altered existing 401 cooldown: got %+v, want unavailable until %v", state, wantUntil)
			}
			if state.LastError == nil || state.LastError.HTTPStatus != http.StatusUnauthorized {
				t.Fatalf("client cancel overwrote 401 LastError: %+v", state.LastError)
			}
			steps := rec.Snapshot().Steps
			if len(steps) != 1 || steps[0].Outcome != routetrace.OutcomeCanceled {
				t.Fatalf("route trace = %+v, want one canceled outcome", steps)
			}
		})
	}
}

func TestXAIOAuthHealthKeyIsRuntimeMetadata(t *testing.T) {
	if !IsRuntimeMetadataKey(XAIOAuthHealthMetadataKey) {
		t.Fatalf("%s must be in runtimeMetadataKeys so reloads and versioned stores preserve it", XAIOAuthHealthMetadataKey)
	}
}
