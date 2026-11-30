package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

func TestSessionSafetyBlockedMessageFormatsOpenAI400(t *testing.T) {
	err := &coreauth.Error{
		Code:       coreauth.SessionSafetyBlockedCode,
		Message:    "当前会话已连续触发上游安全拦截，请新建会话后重试。",
		HTTPStatus: http.StatusBadRequest,
	}

	for name, msg := range map[string]*StreamErrorMessage{
		"execution": executionError(err),
		"stream":    streamErrorMessageFromErr(err),
	} {
		if msg == nil {
			t.Fatalf("%s: expected non-nil StreamErrorMessage", name)
		}
		if msg.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want %d", name, msg.StatusCode, http.StatusBadRequest)
		}
		var payload struct {
			Error struct {
				Message string `json:"message"`
				Type    string `json:"type"`
				Code    string `json:"code"`
			} `json:"error"`
		}
		if errJSON := json.Unmarshal([]byte(msg.Error.Error()), &payload); errJSON != nil {
			t.Fatalf("%s: body is not valid JSON: %v (%q)", name, errJSON, msg.Error.Error())
		}
		if payload.Error.Code != coreauth.SessionSafetyBlockedCode {
			t.Fatalf("%s: error.code = %q, want %q", name, payload.Error.Code, coreauth.SessionSafetyBlockedCode)
		}
		if payload.Error.Type != "invalid_request_error" {
			t.Fatalf("%s: error.type = %q, want invalid_request_error", name, payload.Error.Type)
		}
		if !strings.Contains(payload.Error.Message, "新建会话") {
			t.Fatalf("%s: error.message = %q, want new-session guidance", name, payload.Error.Message)
		}
	}

	if sessionSafetyBlockedMessage(errors.New("other")) != nil {
		t.Fatal("non-session-safety error must return nil")
	}
	if sessionSafetyBlockedMessage(&coreauth.Error{Code: "auth_not_found", Message: "no auth"}) != nil {
		t.Fatal("unrelated auth.Error must return nil")
	}
}
