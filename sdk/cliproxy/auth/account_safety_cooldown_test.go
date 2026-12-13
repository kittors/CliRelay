package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/routetrace"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
)

func misalignmentSafetyErr() *Error {
	return &Error{
		Code:       "misalignment_policy_violation",
		Message:    `{"type":"error","error":{"type":"invalid_request_error","code":"misalignment_policy_violation","message":"This request was blocked by our safety systems. Reason: Potentially unintended activity."}}`,
		HTTPStatus: http.StatusBadRequest,
	}
}

type scriptedSafetyExecutor struct {
	mu      sync.Mutex
	calls   map[string]int
	handler func(authID string, callNum int, req cliproxyexecutor.Request) (cliproxyexecutor.Response, error)
}

func (e *scriptedSafetyExecutor) Identifier() string { return "codex" }

func (e *scriptedSafetyExecutor) Execute(_ context.Context, a *Auth, req cliproxyexecutor.Request, _ cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	e.mu.Lock()
	if e.calls == nil {
		e.calls = make(map[string]int)
	}
	e.calls[a.ID]++
	n := e.calls[a.ID]
	e.mu.Unlock()
	return e.handler(a.ID, n, req)
}

func (e *scriptedSafetyExecutor) ExecuteStream(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	return nil, errors.New("not implemented")
}

func (e *scriptedSafetyExecutor) Refresh(_ context.Context, a *Auth) (*Auth, error) {
	return a, nil
}

func (e *scriptedSafetyExecutor) CountTokens(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, errors.New("not implemented")
}

func (e *scriptedSafetyExecutor) HttpRequest(context.Context, *Auth, *http.Request) (*http.Response, error) {
	return nil, errors.New("not implemented")
}

func (e *scriptedSafetyExecutor) callCount(authID string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.calls[authID]
}

type recordingAffinityStore struct {
	mu       sync.Mutex
	bindings map[string]SessionAffinityBinding
	released []string
}

func (s *recordingAffinityStore) Lookup(_ context.Context, key string, _ time.Duration) (SessionAffinityBinding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.bindings[key]
	if !ok {
		return SessionAffinityBinding{}, nil
	}
	b.Served++
	s.bindings[key] = b
	b.Found = true
	return b, nil
}

func (s *recordingAffinityStore) Bind(_ context.Context, key, accountRef string, _ time.Duration) (SessionAffinityBinding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bindings == nil {
		s.bindings = make(map[string]SessionAffinityBinding)
	}
	if existing, ok := s.bindings[key]; ok {
		existing.Served++
		s.bindings[key] = existing
		existing.Found = true
		return existing, nil
	}
	b := SessionAffinityBinding{AccountRef: accountRef, Served: 1, Found: true}
	s.bindings[key] = b
	return b, nil
}

func (s *recordingAffinityStore) Release(_ context.Context, key, accountRef string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.bindings[key]; ok && existing.AccountRef == accountRef {
		delete(s.bindings, key)
		s.released = append(s.released, key+"|"+accountRef)
	}
	return nil
}

func TestRepeatedSafetyBlocksEnterProtectiveAccountCooldown(t *testing.T) {
	mgr := NewManager(nil, nil, nil)
	a := &Auth{ID: "codex-a", Provider: "codex", Status: StatusActive}
	if _, err := mgr.Register(context.Background(), a); err != nil {
		t.Fatalf("Register: %v", err)
	}

	for i := 0; i < 3; i++ {
		mgr.MarkResult(context.Background(), Result{
			AuthID:   a.ID,
			Provider: "codex",
			Model:    "gpt-6.1-sol",
			Success:  false,
			Error:    misalignmentSafetyErr(),
		})
	}

	got, ok := mgr.GetByID(a.ID)
	if !ok || got == nil {
		t.Fatal("account not found")
	}
	now := time.Now()
	if !got.Unavailable || !got.NextRetryAfter.After(now) {
		t.Fatalf("expected account to enter protective cooldown after repeated safety blocks, got unavailable=%v nextRetryAfter=%v", got.Unavailable, got.NextRetryAfter)
	}
	if reason := CooldownReasonOf(got.LastError, got.Quota); reason != CooldownReasonSafetyBlock {
		t.Fatalf("CooldownReasonOf = %q, want %q", reason, CooldownReasonSafetyBlock)
	}
	if blocked, _, _ := isAuthBlockedForModel(got, "gpt-6.2-sol", now); !blocked {
		t.Fatalf("expected protective cooldown to block other models on the same account too")
	}
}

func TestDistinctSessionsSafetyBlocksPauseAccountWithEscalatingBackoff(t *testing.T) {
	mgr := NewManager(nil, nil, nil)
	a := &Auth{
		ID:       "codex-cascade",
		Provider: "codex",
		Status:   StatusActive,
		ModelStates: map[string]*ModelState{
			"gpt-6.2-sol": {Status: StatusActive},
		},
	}
	if _, err := mgr.Register(context.Background(), a); err != nil {
		t.Fatalf("Register: %v", err)
	}

	// First session hits safety block: not frozen yet.
	mgr.MarkResult(context.Background(), Result{
		AuthID:     a.ID,
		Provider:   "codex",
		Model:      "gpt-6.1-sol",
		Success:    false,
		SessionKey: "tenant-1|session-user-1",
		Error:      misalignmentSafetyErr(),
	})
	got, _ := mgr.GetByID(a.ID)
	if got.Unavailable {
		t.Fatal("single safety block from one session should not immediately freeze the account")
	}

	// Second distinct session hits safety block on the same account: immediate 5m freeze.
	beforeSecond := time.Now()
	mgr.MarkResult(context.Background(), Result{
		AuthID:     a.ID,
		Provider:   "codex",
		Model:      "gpt-6.1-sol",
		Success:    false,
		SessionKey: "tenant-1|session-user-2",
		Error:      misalignmentSafetyErr(),
	})
	got, _ = mgr.GetByID(a.ID)
	if !got.Unavailable {
		t.Fatal("expected account to freeze after 2 distinct sessions hit safety blocks")
	}
	firstDur := got.NextRetryAfter.Sub(beforeSecond)
	if firstDur < 4*time.Minute+30*time.Second || firstDur > 5*time.Minute+30*time.Second {
		t.Fatalf("first protective backoff = %v, want ~5m", firstDur)
	}
	if sib := got.ModelStates["gpt-6.2-sol"]; sib == nil || !sib.Unavailable || CooldownReasonOf(sib.LastError, sib.Quota) != CooldownReasonSafetyBlock {
		t.Fatalf("expected sibling model state to also be paused with safety_block, got %+v", sib)
	}

	// Second round without an intervening success escalates to 15m, then 30m.
	beforeEsc1 := time.Now()
	mgr.MarkResult(context.Background(), Result{AuthID: a.ID, Provider: "codex", Model: "gpt-6.1-sol", SessionKey: "tenant-1|session-user-3", Error: misalignmentSafetyErr()})
	mgr.MarkResult(context.Background(), Result{AuthID: a.ID, Provider: "codex", Model: "gpt-6.1-sol", SessionKey: "tenant-1|session-user-4", Error: misalignmentSafetyErr()})
	got, _ = mgr.GetByID(a.ID)
	secondDur := got.NextRetryAfter.Sub(beforeEsc1)
	if secondDur < 14*time.Minute || secondDur > 16*time.Minute {
		t.Fatalf("second protective backoff = %v, want ~15m", secondDur)
	}

	beforeEsc2 := time.Now()
	mgr.MarkResult(context.Background(), Result{AuthID: a.ID, Provider: "codex", Model: "gpt-6.1-sol", SessionKey: "tenant-1|session-user-5", Error: misalignmentSafetyErr()})
	mgr.MarkResult(context.Background(), Result{AuthID: a.ID, Provider: "codex", Model: "gpt-6.1-sol", SessionKey: "tenant-1|session-user-6", Error: misalignmentSafetyErr()})
	got, _ = mgr.GetByID(a.ID)
	thirdDur := got.NextRetryAfter.Sub(beforeEsc2)
	if thirdDur < 29*time.Minute || thirdDur > 31*time.Minute {
		t.Fatalf("third protective backoff = %v, want ~30m", thirdDur)
	}

	// A real success clears both the protective hold (including sibling models) and backoff tier.
	mgr.MarkResult(context.Background(), Result{AuthID: a.ID, Provider: "codex", Model: "gpt-6.1-sol", SessionKey: "tenant-1|session-ok", Success: true})
	got, _ = mgr.GetByID(a.ID)
	if got.Unavailable || got.Status != StatusActive {
		t.Fatalf("expected account active after success, got unavailable=%v status=%s", got.Unavailable, got.Status)
	}
	if sib := got.ModelStates["gpt-6.2-sol"]; sib != nil && sib.Unavailable {
		t.Fatalf("expected sibling safety hold to clear after success, got %+v", sib)
	}
}

func TestSessionSafetyBreakerReleasesStickyAvoidsFailedAccountAndPromptsNewSession(t *testing.T) {
	sticky := NewSessionStickySelector(&RoundRobinSelector{})
	mgr := NewManager(nil, sticky, nil)
	mgr.SetConfigForTenant("tenant-1", &sdkconfig.Config{
		Routing: sdkconfig.RoutingConfig{Strategy: "session-sticky"},
	})
	store := &recordingAffinityStore{}
	mgr.SetSessionAffinityStore(store)

	exec := &scriptedSafetyExecutor{
		handler: func(authID string, _ int, req cliproxyexecutor.Request) (cliproxyexecutor.Response, error) {
			if strings.Contains(string(req.Payload), "bad-session") {
				return cliproxyexecutor.Response{}, misalignmentSafetyErr()
			}
			return cliproxyexecutor.Response{Payload: []byte(`{"ok":true}`)}, nil
		},
	}
	mgr.RegisterExecutorForTenant("tenant-1", exec)

	for _, id := range []string{"codex-a", "codex-b", "codex-c"} {
		if _, err := mgr.Register(context.Background(), &Auth{ID: id, TenantID: "tenant-1", Provider: "codex", Status: StatusActive}); err != nil {
			t.Fatalf("Register %s: %v", id, err)
		}
	}

	badOpts := cliproxyexecutor.Options{
		Metadata: map[string]any{
			cliproxyexecutor.TenantMetadataKey:        "tenant-1",
			cliproxyexecutor.SessionStickyMetadataKey: "sess-bad",
			"routing-strategy":                        "session-sticky",
		},
	}
	badReq := cliproxyexecutor.Request{Model: "gpt-6.1-sol", Payload: []byte(`{"input":"bad-session"}`)}

	// Turn 1: hits first account (codex-a), fails with safety block, releases sticky binding.
	if _, err := mgr.Execute(context.Background(), []string{"codex"}, badReq, badOpts); err == nil {
		t.Fatal("expected safety error on first attempt")
	}
	if exec.callCount("codex-a") != 1 || exec.callCount("codex-b") != 0 || exec.callCount("codex-c") != 0 {
		t.Fatalf("unexpected call distribution after turn 1: a=%d b=%d c=%d", exec.callCount("codex-a"), exec.callCount("codex-b"), exec.callCount("codex-c"))
	}
	store.mu.Lock()
	releasedCount := len(store.released)
	store.mu.Unlock()
	if releasedCount != 1 {
		t.Fatalf("expected shared sticky binding to be released after safety block, released=%d", releasedCount)
	}

	// Turn 2 (client retry): avoids codex-a and tries one alternate healthy account, which also returns safety block -> session circuit opens.
	if _, err := mgr.Execute(context.Background(), []string{"codex"}, badReq, badOpts); err == nil {
		t.Fatal("expected safety error on second attempt")
	}
	bCalls, cCalls := exec.callCount("codex-b"), exec.callCount("codex-c")
	if exec.callCount("codex-a") != 1 || bCalls+cCalls != 1 || (bCalls != 0 && cCalls != 0) {
		t.Fatalf("expected turn 2 to avoid codex-a and hit exactly one alternate account: a=%d b=%d c=%d", exec.callCount("codex-a"), bCalls, cCalls)
	}

	// Turn 3..5 (further client retries): stopped locally with HTTP 400 session_safety_blocked and new-session guidance.
	// The untouched healthy account is never hit and total upstream calls stay frozen at 2.
	for i := 0; i < 3; i++ {
		_, err := mgr.Execute(context.Background(), []string{"codex"}, badReq, badOpts)
		if err == nil {
			t.Fatalf("retry %d: expected local session safety block", i)
		}
		var authErr *Error
		if !errors.As(err, &authErr) || authErr.Code != SessionSafetyBlockedCode || authErr.HTTPStatus != http.StatusBadRequest {
			t.Fatalf("retry %d: got err=%v, want HTTP 400 %s", i, err, SessionSafetyBlockedCode)
		}
		if !strings.Contains(authErr.Message, "新建会话") || !strings.Contains(authErr.Message, "start a new session") {
			t.Fatalf("retry %d: expected bilingual new-session guidance, got %q", i, authErr.Message)
		}
	}
	if exec.callCount("codex-a") != 1 || exec.callCount("codex-b") != bCalls || exec.callCount("codex-c") != cCalls {
		t.Fatalf("session circuit breaker leaked upstream calls: a=%d b=%d c=%d (want a=1 b=%d c=%d)", exec.callCount("codex-a"), exec.callCount("codex-b"), exec.callCount("codex-c"), bCalls, cCalls)
	}

	// A brand new session from the user succeeds immediately on a healthy account.
	freshOpts := cliproxyexecutor.Options{
		Metadata: map[string]any{
			cliproxyexecutor.TenantMetadataKey:        "tenant-1",
			cliproxyexecutor.SessionStickyMetadataKey: "sess-fresh",
			"routing-strategy":                        "session-sticky",
		},
	}
	freshReq := cliproxyexecutor.Request{Model: "gpt-6.1-sol", Payload: []byte(`{"input":"hello"}`)}
	if _, err := mgr.Execute(context.Background(), []string{"codex"}, freshReq, freshOpts); err != nil {
		t.Fatalf("expected fresh session to succeed, got %v", err)
	}
}

func TestSessionSafetyRecoveryClearsStateWhenAlternateAccountSucceeds(t *testing.T) {
	mgr := NewManager(nil, NewSessionStickySelector(&RoundRobinSelector{}), nil)
	exec := &scriptedSafetyExecutor{
		handler: func(authID string, _ int, _ cliproxyexecutor.Request) (cliproxyexecutor.Response, error) {
			if authID == "codex-a" {
				return cliproxyexecutor.Response{}, misalignmentSafetyErr()
			}
			return cliproxyexecutor.Response{Payload: []byte(`{"ok":true}`)}, nil
		},
	}
	mgr.RegisterExecutorForTenant("tenant-1", exec)
	for _, id := range []string{"codex-a", "codex-b"} {
		if _, err := mgr.Register(context.Background(), &Auth{ID: id, TenantID: "tenant-1", Provider: "codex", Status: StatusActive}); err != nil {
			t.Fatalf("Register %s: %v", id, err)
		}
	}

	opts := cliproxyexecutor.Options{
		Metadata: map[string]any{
			cliproxyexecutor.TenantMetadataKey:        "tenant-1",
			cliproxyexecutor.SessionStickyMetadataKey: "sess-recover",
		},
	}
	req := cliproxyexecutor.Request{Model: "gpt-6.1-sol", Payload: []byte(`{"input":"normal"}`)}

	// First turn lands on codex-a and fails.
	if _, err := mgr.Execute(context.Background(), []string{"codex"}, req, opts); err == nil {
		t.Fatal("expected initial failure on codex-a")
	}
	// Retry avoids codex-a, succeeds on codex-b, and resets session failure count.
	if _, err := mgr.Execute(context.Background(), []string{"codex"}, req, opts); err != nil {
		t.Fatalf("expected retry on codex-b to succeed, got %v", err)
	}
	avoid, blockErr := mgr.checkSessionSafety("tenant-1|sess-recover", time.Now())
	if blockErr != nil || len(avoid) != 0 {
		t.Fatalf("expected session safety state cleared after success, avoid=%v blockErr=%v", avoid, blockErr)
	}
}

func TestSessionSafetyBreakerWorksInSingleAccountPool(t *testing.T) {
	mgr := NewManager(nil, NewSessionStickySelector(&RoundRobinSelector{}), nil)
	exec := &scriptedSafetyExecutor{
		handler: func(_ string, _ int, _ cliproxyexecutor.Request) (cliproxyexecutor.Response, error) {
			return cliproxyexecutor.Response{}, misalignmentSafetyErr()
		},
	}
	mgr.RegisterExecutorForTenant("tenant-1", exec)
	if _, err := mgr.Register(context.Background(), &Auth{ID: "codex-only", TenantID: "tenant-1", Provider: "codex", Status: StatusActive}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	opts := cliproxyexecutor.Options{
		Metadata: map[string]any{
			cliproxyexecutor.TenantMetadataKey:        "tenant-1",
			cliproxyexecutor.SessionStickyMetadataKey: "sess-single",
		},
	}
	req := cliproxyexecutor.Request{Model: "gpt-6.1-sol", Payload: []byte(`{"input":"x"}`)}

	// 1st attempt hits upstream; 2nd attempt falls back once and trips circuit breaker; 3rd..6th blocked locally.
	for i := 0; i < 6; i++ {
		_, err := mgr.Execute(context.Background(), []string{"codex"}, req, opts)
		if err == nil {
			t.Fatalf("attempt %d: expected error", i)
		}
		if i >= 2 {
			var authErr *Error
			if !errors.As(err, &authErr) || authErr.Code != SessionSafetyBlockedCode {
				t.Fatalf("attempt %d: got %v, want %s", i, err, SessionSafetyBlockedCode)
			}
		}
	}
	if got := exec.callCount("codex-only"); got != 2 {
		t.Fatalf("upstream calls = %d, want exactly 2 before local session circuit breaker stops retries", got)
	}
}

func TestSuspiciousRepeated400PausesAccountWhileBenign400NeverDoes(t *testing.T) {
	mgr := NewManager(nil, nil, nil)
	benignAuth := &Auth{ID: "codex-benign", Provider: "codex", Status: StatusActive}
	suspiciousAuth := &Auth{ID: "codex-suspicious", Provider: "codex", Status: StatusActive}
	for _, a := range []*Auth{benignAuth, suspiciousAuth} {
		if _, err := mgr.Register(context.Background(), a); err != nil {
			t.Fatalf("Register %s: %v", a.ID, err)
		}
	}

	benignErrors := []*Error{
		{Code: "context_length_exceeded", Message: "Your input exceeds the context window of this model.", HTTPStatus: http.StatusBadRequest},
		{Code: "invalid_request_error", Message: "Image height is below the minimum of 28 pixels.", HTTPStatus: http.StatusBadRequest},
		{Code: "invalid_request_error", Message: "The 'foo' model is not supported when using Codex with a ChatGPT account.", HTTPStatus: http.StatusBadRequest},
		{Code: "invalid_request_error", Message: "Could not parse the JSON body of your request.", HTTPStatus: http.StatusBadRequest},
		{Code: "invalid_request_error", Message: "Invalid reasoning effort. Valid levels: low, medium, high.", HTTPStatus: http.StatusBadRequest},
	}
	for i := 0; i < 10; i++ {
		mgr.MarkResult(context.Background(), Result{
			AuthID:     benignAuth.ID,
			Provider:   "codex",
			Model:      "gpt-6.1-sol",
			SessionKey: "tenant-1|sess-" + string(rune('a'+i)),
			Error:      cloneError(benignErrors[i%len(benignErrors)]),
		})
	}
	gotBenign, _ := mgr.GetByID(benignAuth.ID)
	if gotBenign.Unavailable {
		t.Fatalf("benign client input 400s must never pause an account, got %+v", gotBenign.LastError)
	}

	// Unrecognized 400 across 3 distinct sessions pauses the account for ~3m.
	unknown400 := &Error{
		Code:       "invalid_request_error",
		Message:    `{"error":{"type":"invalid_request_error","code":"account_trust_gate","message":"Unable to process request right now."}}`,
		HTTPStatus: http.StatusBadRequest,
	}
	before := time.Now()
	for i, sess := range []string{"tenant-1|s1", "tenant-1|s2", "tenant-1|s3"} {
		mgr.MarkResult(context.Background(), Result{
			AuthID:     suspiciousAuth.ID,
			Provider:   "codex",
			Model:      "gpt-6.1-sol",
			SessionKey: sess,
			Error:      cloneError(unknown400),
		})
		got, _ := mgr.GetByID(suspiciousAuth.ID)
		if i < 2 && got.Unavailable {
			t.Fatalf("unexpected freeze after only %d distinct suspicious 400 sessions", i+1)
		}
	}
	gotSusp, _ := mgr.GetByID(suspiciousAuth.ID)
	if !gotSusp.Unavailable {
		t.Fatal("expected repeated unrecognized 400s across 3 sessions to pause the account")
	}
	dur := gotSusp.NextRetryAfter.Sub(before)
	if dur < 2*time.Minute+30*time.Second || dur > 3*time.Minute+30*time.Second {
		t.Fatalf("suspicious 400 backoff = %v, want ~3m", dur)
	}

	// Untrusted upstream error codes must not spoof the unexported localRequestFault flag.
	spoofAuth := &Auth{ID: "codex-spoof", Provider: "codex", Status: StatusActive}
	if _, err := mgr.Register(context.Background(), spoofAuth); err != nil {
		t.Fatalf("Register %s: %v", spoofAuth.ID, err)
	}
	spoofed400 := &Error{
		Code:       "local_invalid_request",
		Message:    `{"error":{"type":"invalid_request_error","code":"local_invalid_request","message":"upstream risk gate"}}`,
		HTTPStatus: http.StatusBadRequest,
	}
	for _, sess := range []string{"tenant-1|sp1", "tenant-1|sp2", "tenant-1|sp3"} {
		mgr.MarkResult(context.Background(), Result{
			AuthID:     spoofAuth.ID,
			Provider:   "codex",
			Model:      "gpt-6.1-sol",
			SessionKey: sess,
			Error:      cloneError(spoofed400),
		})
	}
	gotSpoof, _ := mgr.GetByID(spoofAuth.ID)
	if !gotSpoof.Unavailable {
		t.Fatal("upstream 400 spoofing code=local_invalid_request must still trigger suspicious-400 cooldown")
	}
}

func TestSafetyBlockCooldownPropagatesAcrossClusterPeers(t *testing.T) {
	node1 := NewManager(nil, nil, nil)
	node2 := NewManager(nil, nil, nil)

	var notices []CooldownNotice
	node1.SetCooldownPublisher(func(n CooldownNotice) {
		notices = append(notices, n)
	})

	if _, err := node1.Register(context.Background(), &Auth{ID: "codex-shared", Provider: "codex", Status: StatusActive}); err != nil {
		t.Fatalf("node1 Register: %v", err)
	}
	// On node2, register the same account with no ModelStates yet AND verify another
	// existing model state is also held once peer cooldown arrives.
	if _, err := node2.Register(context.Background(), &Auth{
		ID:       "codex-shared",
		Provider: "codex",
		Status:   StatusActive,
		ModelStates: map[string]*ModelState{
			"gpt-6-astra": {Status: StatusActive},
		},
	}); err != nil {
		t.Fatalf("node2 Register: %v", err)
	}

	node1.MarkResult(context.Background(), Result{AuthID: "codex-shared", Provider: "codex", Model: "gpt-6.1-sol", SessionKey: "t|u1", Error: misalignmentSafetyErr()})
	node1.MarkResult(context.Background(), Result{AuthID: "codex-shared", Provider: "codex", Model: "gpt-6.1-sol", SessionKey: "t|u2", Error: misalignmentSafetyErr()})

	if len(notices) != 1 {
		t.Fatalf("expected 1 account-wide cooldown notice, got %d (%+v)", len(notices), notices)
	}
	n := notices[0]
	if n.Model != "" || n.Reason != CooldownReasonSafetyBlock {
		t.Fatalf("notice = %+v, want account-wide Model=\"\" Reason=%q", n, CooldownReasonSafetyBlock)
	}
	if !node2.ApplyPeerCooldown(n) {
		t.Fatal("node2.ApplyPeerCooldown returned false")
	}

	got2, _ := node2.GetByID("codex-shared")
	now := time.Now()
	if reason := CooldownReasonOf(got2.LastError, got2.Quota); reason != CooldownReasonSafetyBlock {
		t.Fatalf("node2 CooldownReasonOf = %q, want %q", reason, CooldownReasonSafetyBlock)
	}
	for _, model := range []string{"gpt-6.1-sol", "gpt-6-astra", "unseen-model"} {
		if blocked, _, _ := isAuthBlockedForModel(got2, model, now); !blocked {
			t.Fatalf("node2 expected model %q to be blocked after peer safety cooldown", model)
		}
	}
}

func TestSafetyCooldownReleasesWebsocketPinAndHonorsManualClear(t *testing.T) {
	mgr := NewManager(nil, nil, nil)
	a := &Auth{ID: "codex-pin", Provider: "codex", Status: StatusActive}
	if _, err := mgr.Register(context.Background(), a); err != nil {
		t.Fatalf("Register: %v", err)
	}

	mgr.MarkResult(context.Background(), Result{AuthID: a.ID, Provider: "codex", Model: "gpt-6.1-sol", SessionKey: "t|1", Error: misalignmentSafetyErr()})
	mgr.MarkResult(context.Background(), Result{AuthID: a.ID, Provider: "codex", Model: "gpt-6.1-sol", SessionKey: "t|2", Error: misalignmentSafetyErr()})

	held, reason := mgr.PinnedAuthHeldBack(a.ID, "gpt-6.1-sol")
	if !held || !strings.Contains(reason, CooldownReasonSafetyBlock) {
		t.Fatalf("PinnedAuthHeldBack = (%v, %q), want (true, containing %q)", held, reason, CooldownReasonSafetyBlock)
	}

	// Even within the final 10s optimisticRetryWindow, safety cooldown is not bypassed.
	mgr.mu.Lock()
	mgr.auths[a.ID].NextRetryAfter = time.Now().Add(5 * time.Second)
	mgr.auths[a.ID].ModelStates["gpt-6.1-sol"].NextRetryAfter = mgr.auths[a.ID].NextRetryAfter
	mgr.mu.Unlock()
	if heldShort, _ := mgr.PinnedAuthHeldBack(a.ID, "gpt-6.1-sol"); !heldShort {
		t.Fatal("expected safety cooldown to hold even inside optimisticRetryWindow")
	}

	// Operator manual clear releases the hold and resets the escalation tier.
	cleared, err := mgr.ClearQuotaStatus(context.Background(), a.ID)
	if err != nil || !cleared {
		t.Fatalf("ClearQuotaStatus = (%v, %v), want (true, nil)", cleared, err)
	}
	if heldAfter, _ := mgr.PinnedAuthHeldBack(a.ID, "gpt-6.1-sol"); heldAfter {
		t.Fatal("expected account to be usable after ClearQuotaStatus")
	}

	// Verify backoff reset back to ~5m instead of escalating to 15m.
	before := time.Now()
	mgr.MarkResult(context.Background(), Result{AuthID: a.ID, Provider: "codex", Model: "gpt-6.1-sol", SessionKey: "t|3", Error: misalignmentSafetyErr()})
	mgr.MarkResult(context.Background(), Result{AuthID: a.ID, Provider: "codex", Model: "gpt-6.1-sol", SessionKey: "t|4", Error: misalignmentSafetyErr()})
	got, _ := mgr.GetByID(a.ID)
	dur := got.NextRetryAfter.Sub(before)
	if dur < 4*time.Minute+30*time.Second || dur > 5*time.Minute+30*time.Second {
		t.Fatalf("backoff after manual clear = %v, want reset ~5m", dur)
	}
}

func TestSafetyBlockRouteTraceRecordsCauseAndBlock(t *testing.T) {
	mgr := NewManager(nil, nil, nil)
	exec := &scriptedSafetyExecutor{
		handler: func(_ string, _ int, _ cliproxyexecutor.Request) (cliproxyexecutor.Response, error) {
			return cliproxyexecutor.Response{}, misalignmentSafetyErr()
		},
	}
	mgr.RegisterExecutor(exec)
	if _, err := mgr.Register(context.Background(), &Auth{ID: "codex-trace", Provider: "codex", Status: StatusActive}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	// First session triggers cause=safety_block (no account freeze yet).
	rec1 := routetrace.New()
	ctx1 := routetrace.WithRecorder(context.Background(), rec1)
	_, _ = mgr.Execute(ctx1, []string{"codex"}, cliproxyexecutor.Request{Model: "gpt-6.1-sol"}, cliproxyexecutor.Options{
		Metadata: map[string]any{cliproxyexecutor.SessionStickyMetadataKey: "trace-s1"},
	})
	trace1 := rec1.Snapshot()
	if len(trace1.Steps) == 0 || trace1.Steps[0].Cause != CooldownReasonSafetyBlock {
		t.Fatalf("trace1 = %+v, want cause=%q", trace1.Steps, CooldownReasonSafetyBlock)
	}
	if trace1.Steps[0].Blocked != "" {
		t.Fatalf("trace1 should not mark account blocked on single hit, got %q", trace1.Steps[0].Blocked)
	}

	// Second distinct session triggers protective freeze: trace shows cause=safety_block + blocked=unavailable + blocked_until.
	rec2 := routetrace.New()
	ctx2 := routetrace.WithRecorder(context.Background(), rec2)
	_, _ = mgr.Execute(ctx2, []string{"codex"}, cliproxyexecutor.Request{Model: "gpt-6.1-sol"}, cliproxyexecutor.Options{
		Metadata: map[string]any{cliproxyexecutor.SessionStickyMetadataKey: "trace-s2"},
	})
	trace2 := rec2.Snapshot()
	if len(trace2.Steps) == 0 || trace2.Steps[0].Cause != CooldownReasonSafetyBlock || trace2.Steps[0].Blocked != SimulatedBlockUnavailable || trace2.Steps[0].BlockedUntil == nil {
		t.Fatalf("trace2 = %+v, want cause=%q blocked=%q with blocked_until", trace2.Steps, CooldownReasonSafetyBlock, SimulatedBlockUnavailable)
	}
}
