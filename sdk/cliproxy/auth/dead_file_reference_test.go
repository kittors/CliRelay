package auth

import (
	"net/http"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/routetrace"
)

func TestIsDeadFileReferenceError(t *testing.T) {
	const (
		codexBody  = `{"error":{"message":"Failed to download file. File URL is invalid.","type":"invalid_request_error","param":"url","code":"invalid_value"}}`
		claudeBody = "{\"type\":\"error\",\"error\":{\"type\":\"not_found_error\",\"message\":\"File `file_011CNha8iCJcU1wXNR6q4V8w` not found.\"}}"
		geminiBody = `{"error":{"code":403,"message":"You do not have permission to access the File abc123 or it may not exist.","status":"PERMISSION_DENIED"}}`
	)
	tests := []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{name: "codex", status: http.StatusBadRequest, body: codexBody, want: true},
		{name: "openai", status: http.StatusNotFound, body: `{"error":{"message":"Files [file_abc123] were not found","type":"invalid_request_error"}}`, want: true},
		{name: "claude", status: http.StatusNotFound, body: claudeBody, want: true},
		{name: "claude naming an id of another shape", status: http.StatusNotFound, body: "File `shot-1` not found.", want: true},
		{name: "file not found with the id after it", status: http.StatusNotFound, body: "File not found: file_011CNha8iCJcU1wXNR6q4V8w", want: true},
		{name: "gemini", status: http.StatusForbidden, body: geminiBody, want: true},

		// Account failures that come with the same statuses.
		{name: "model the plan leaves out", status: http.StatusNotFound, body: `{"type":"error","error":{"type":"not_found_error","message":"model: claude-opus-5-6"}}`},
		{name: "wrong base URL", status: http.StatusNotFound, body: "File not found."},
		{name: "wrong base URL naming the path", status: http.StatusNotFound, body: "File not found: /v1/messages"},
		{name: "permission the account lacks", status: http.StatusForbidden, body: `{"error":{"code":403,"message":"The caller does not have permission","status":"PERMISSION_DENIED"}}`},
		{name: "scope the login lacks", status: http.StatusForbidden, body: "OAuth token does not meet scope requirement user:file_upload"},
		{name: "unexplained 400", status: http.StatusBadRequest, body: `{"error":{"type":"invalid_request_error","code":"account_trust_gate","message":"Unable to process request right now."}}`},
		{name: "same words from a failing server", status: http.StatusInternalServerError, body: claudeBody},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, err := range []error{
				refusalStatusErr{status: tt.status, body: tt.body},
				&Error{Message: tt.body, HTTPStatus: tt.status},
			} {
				if got := isDeadFileReferenceError(err); got != tt.want {
					t.Fatalf("isDeadFileReferenceError(%#v) = %v, want %v", err, got, tt.want)
				}
				if !tt.want {
					continue
				}
				if !IsRequestFault(err) || isSuspiciousAccount400Error(err) {
					t.Fatalf("%#v must count against the request, never against the account", err)
				}
				if cause := FailureCause(err); cause != routetrace.CauseRequestInvalid {
					t.Fatalf("FailureCause(%#v) = %q, want %q", err, cause, routetrace.CauseRequestInvalid)
				}
			}
		})
	}
	if isDeadFileReferenceError(nil) {
		t.Fatal("nil must not match")
	}
}
