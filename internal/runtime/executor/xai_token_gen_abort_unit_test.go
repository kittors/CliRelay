package executor

import "testing"

func TestXAIResponsesFailedStatusErrMarksOnlyTokenGenerationAbortAsRequestFault(t *testing.T) {
	abortPayload := []byte(`{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"Internal Error During Token Generation"}}}`)
	if err := xaiResponsesFailedStatusErr(abortPayload); !err.IsRequestFault() {
		t.Fatalf("xaiResponsesFailedStatusErr(%s).IsRequestFault() = false, want true", abortPayload)
	}
	if err := codexResponsesFailedStatusErr(abortPayload); err.IsRequestFault() {
		t.Fatalf("codexResponsesFailedStatusErr(%s).IsRequestFault() = true, want false (xAI only)", abortPayload)
	}

	for _, payload := range [][]byte{
		[]byte(`{"type":"error","error":{"type":"service_unavailable_error","code":"server_is_overloaded","message":"Grok overloaded."}}`),
		[]byte(`{"type":"response.failed","response":{"error":{"code":"rate_limit_exceeded","message":"Rate limit reached"}}}`),
		[]byte(`{"type":"response.failed","response":{"error":{"code":"server_error","message":"upstream internal error"}}}`),
		[]byte(`{"type":"response.failed","response":{"error":{"code":"unauthorized","message":"invalid token"}}}`),
	} {
		if err := xaiResponsesFailedStatusErr(payload); err.IsRequestFault() {
			t.Fatalf("xaiResponsesFailedStatusErr(%s).IsRequestFault() = true, want false", payload)
		}
	}
}
