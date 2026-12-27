package auth

import (
	"context"
	"net/http"
	"testing"
)

type requestFaultStatusErr struct {
	status int
	msg    string
}

func (e requestFaultStatusErr) Error() string        { return e.msg }
func (e requestFaultStatusErr) StatusCode() int      { return e.status }
func (e requestFaultStatusErr) IsRequestFault() bool { return true }

func TestErrorFromExecutionPreservesNon400LocalRequestFaultNoCooldown(t *testing.T) {
	m := NewManager(nil, nil, nil)
	a := &Auth{
		ID:       "xai-local-fault-500",
		Provider: "xai",
		Status:   StatusActive,
	}
	if _, err := m.Register(context.Background(), a); err != nil {
		t.Fatal(err)
	}

	execErr := requestFaultStatusErr{
		status: http.StatusInternalServerError,
		msg:    `{"error":{"code":"server_error","message":"Internal error during token generation","type":"upstream_error"}}`,
	}
	rerr := errorFromExecution(execErr)
	if rerr.HTTPStatus != http.StatusInternalServerError {
		t.Fatalf("HTTPStatus = %d, want 500", rerr.HTTPStatus)
	}
	if !isRequestFault(rerr) {
		t.Fatalf("isRequestFault(rerr) = false, want true for localRequestFault with 500 status")
	}

	m.MarkResult(context.Background(), Result{
		AuthID:   a.ID,
		Provider: "xai",
		Model:    "grok-4",
		Success:  false,
		Error:    rerr,
	})

	stored, ok := m.GetByID(a.ID)
	if !ok {
		t.Fatal("missing auth after MarkResult")
	}
	if stored.Unavailable || !stored.NextRetryAfter.IsZero() {
		t.Fatalf("auth unexpectedly cooled down: unavailable=%v nextRetry=%v", stored.Unavailable, stored.NextRetryAfter)
	}
	if st := stored.ModelStates["grok-4"]; st != nil && (st.Unavailable || !st.NextRetryAfter.IsZero()) {
		t.Fatalf("model state unexpectedly cooled down: %+v", st)
	}
}
