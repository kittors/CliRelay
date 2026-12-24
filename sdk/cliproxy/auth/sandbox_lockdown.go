package auth

import (
	"net/http"
	"strings"
)

// IsSandboxLockdown reports whether an HTTP 403 response body is the
// ÜberProxy "Error Code 69 / Sandbox Service Lockdown" HTML rejection rather
// than a real account permission or quota failure.
func IsSandboxLockdown(status int, message string) bool {
	if status != http.StatusForbidden || message == "" {
		return false
	}
	lower := strings.ToLower(message)
	return strings.Contains(lower, "sandbox service lockdown") ||
		(strings.Contains(lower, "error code 69") && strings.Contains(lower, "sandbox"))
}

func isSandboxLockdownError(err *Error) bool {
	if err == nil {
		return false
	}
	return IsSandboxLockdown(statusCodeFromResult(err), err.Message)
}
