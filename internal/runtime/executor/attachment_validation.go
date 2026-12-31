package executor

import (
	"encoding/json"
	"net/http"

	translatorcommon "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/common"
)

// unsupportedContentCode is the error code of a request the gateway refused
// because its content cannot be carried to the model's upstream. The panel tells
// such a refusal from an upstream's by it (explainFailure.ts in codeProxy).
const unsupportedContentCode = "unsupported_content"

// requestValidationError reports a client request whose attachment parts cannot
// be faithfully represented in the target protocol. It implements StatusError
// (HTTP 400) and UnsupportedContentError, so the scheduler returns it directly
// without retrying on another account, cooling down, or marking the account
// unavailable, and records that the gateway, not an upstream, refused it.
type requestValidationError struct {
	msg string
}

// Error is the error body in the OpenAI shape, like the upstream errors other
// executors return: the handlers turn it into the client's own shape and keep
// the code.
func (e requestValidationError) Error() string {
	body, err := json.Marshal(map[string]any{"error": map[string]any{
		"message": e.msg,
		"type":    "invalid_request_error",
		"code":    unsupportedContentCode,
	}})
	if err != nil {
		return e.msg
	}
	return string(body)
}

func (e requestValidationError) StatusCode() int {
	return http.StatusBadRequest
}

func (e requestValidationError) IsRequestFault() bool {
	return true
}

func (e requestValidationError) IsUnsupportedContent() bool {
	return true
}

func validateRequestAttachments(from, to string, payload []byte) error {
	if err := translatorcommon.ValidateRequestAttachments(from, to, payload); err != nil {
		return requestValidationError{msg: err.Error()}
	}
	return nil
}
