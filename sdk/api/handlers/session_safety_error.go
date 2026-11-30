package handlers

import (
	"encoding/json"
	"errors"
	"net/http"

	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// sessionSafetyBlockedError is the client-facing HTTP 400 form of a request
// stopped locally because its session repeatedly triggered upstream safety
// blocks. Carrying a distinct code and clear guidance lets clients stop
// reconnect loops and instruct the user to start a new session.
type sessionSafetyBlockedError struct {
	body string
}

func (e *sessionSafetyBlockedError) Error() string   { return e.body }
func (e *sessionSafetyBlockedError) StatusCode() int { return http.StatusBadRequest }

func sessionSafetyBlockedMessage(err error) *StreamErrorMessage {
	var authErr *coreauth.Error
	if !errors.As(err, &authErr) || authErr == nil || authErr.Code != coreauth.SessionSafetyBlockedCode {
		return nil
	}
	body, errMarshal := json.Marshal(map[string]any{"error": map[string]any{
		"message": authErr.Message,
		"type":    "invalid_request_error",
		"code":    coreauth.SessionSafetyBlockedCode,
	}})
	if errMarshal != nil {
		body = []byte(`{"error":{"message":"This session repeatedly triggered upstream safety blocks. Please start a new session and try again.","type":"invalid_request_error","code":"` + coreauth.SessionSafetyBlockedCode + `"}}`)
	}
	return &StreamErrorMessage{
		StatusCode: http.StatusBadRequest,
		Error:      &sessionSafetyBlockedError{body: string(body)},
	}
}
