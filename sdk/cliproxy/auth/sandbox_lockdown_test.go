package auth

import (
	"context"
	"net/http"
	"testing"
	"time"
)

const testSandboxLockdownHTML = `<html><head><title>403 Forbidden</title></head><body><h1>ÜberProxy: Error 403</h1><p>You do not have access to the requested resource</p><p>Error Code 69:</p><p>Access to this sandbox service has been restricted to Google-internal users under Sandbox Service Lockdown.</p></body></html>`

func TestSandboxLockdownDoesNotCooldownDisableOrMarkQuota(t *testing.T) {
	now := time.Now()
	m := NewManager(nil, nil, nil)
	a := &Auth{
		ID:       "ag-sandbox-test",
		Provider: "antigravity",
		Status:   StatusActive,
	}
	if _, err := m.Register(context.Background(), a); err != nil {
		t.Fatalf("Register: %v", err)
	}

	sandboxErr := &Error{
		HTTPStatus: http.StatusForbidden,
		Message:    testSandboxLockdownHTML,
	}

	// Even repeated sandbox lockdown 403s must not mark quota exhausted, cool
	// down, disable the account, or trigger the safety freeze.
	for i := 0; i < 35; i++ {
		m.MarkResult(context.Background(), Result{
			AuthID:     a.ID,
			Provider:   a.Provider,
			Model:      "gemini-4-neon-medium",
			SessionKey: "sess-1",
			Error:      sandboxErr,
		})
	}

	got, ok := m.GetByID(a.ID)
	if !ok {
		t.Fatal("auth missing after MarkResult")
	}
	if got.Quota.Exceeded {
		t.Fatalf("Quota.Exceeded = true after sandbox lockdown 403")
	}
	if got.Unavailable {
		t.Fatalf("Unavailable = true after sandbox lockdown 403")
	}
	if got.Status != StatusActive {
		t.Fatalf("Status = %q, want %q", got.Status, StatusActive)
	}
	if !got.NextRetryAfter.IsZero() {
		t.Fatalf("NextRetryAfter = %v, want zero", got.NextRetryAfter)
	}
	if ms := got.ModelStates["gemini-4-neon-medium"]; ms != nil {
		if ms.Unavailable || ms.Quota.Exceeded || !ms.NextRetryAfter.IsZero() {
			t.Fatalf("model state poisoned by sandbox lockdown 403: %+v", ms)
		}
	}

	// Auth-level failure state helper must also leave the auth healthy.
	authLevel := &Auth{ID: "ag-auth-level", Provider: "antigravity", Status: StatusActive}
	applyAuthFailureState(authLevel, sandboxErr, nil, now)
	if authLevel.Unavailable || authLevel.Status != StatusActive || authLevel.Quota.Exceeded || !authLevel.NextRetryAfter.IsZero() {
		t.Fatalf("applyAuthFailureState poisoned auth on sandbox lockdown 403: %+v", authLevel)
	}

	// Real quota exhaustion (429 quota_exhausted) must still be marked exceeded.
	m.MarkResult(context.Background(), Result{
		AuthID:   a.ID,
		Provider: a.Provider,
		Model:    "gemini-4-neon-medium",
		Error: &Error{
			HTTPStatus: http.StatusTooManyRequests,
			Message:    `{"error":{"code":429,"message":"quota_exhausted","status":"RESOURCE_EXHAUSTED"}}`,
		},
	})
	afterQuota, _ := m.GetByID(a.ID)
	ms := afterQuota.ModelStates["gemini-4-neon-medium"]
	if ms == nil || !ms.Quota.Exceeded {
		t.Fatalf("real quota exhaustion was not marked Quota.Exceeded: %+v", ms)
	}

	// An ordinary non-lockdown 403 must keep its existing 30m payment_required cooldown.
	ordinary := &Auth{ID: "ag-ordinary-403", Provider: "antigravity", Status: StatusActive}
	if _, err := m.Register(context.Background(), ordinary); err != nil {
		t.Fatalf("Register ordinary: %v", err)
	}
	m.MarkResult(context.Background(), Result{
		AuthID:   ordinary.ID,
		Provider: ordinary.Provider,
		Model:    "gemini-4-neon-medium",
		Error: &Error{
			HTTPStatus: http.StatusForbidden,
			Message:    `{"error":{"code":403,"message":"The caller does not have permission","status":"PERMISSION_DENIED"}}`,
		},
	})
	afterOrdinary, _ := m.GetByID(ordinary.ID)
	oms := afterOrdinary.ModelStates["gemini-4-neon-medium"]
	if oms == nil || !oms.Unavailable || oms.NextRetryAfter.IsZero() {
		t.Fatalf("ordinary 403 did not keep cooldown behavior: %+v", oms)
	}
}
