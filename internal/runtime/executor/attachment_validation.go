package executor

import (
	"net/http"

	translatorcommon "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/common"
)

// requestValidationError reports a client request whose attachment parts cannot
// be faithfully represented in the target protocol. It implements StatusError
// (HTTP 400) and RequestFaultError so the scheduler returns it directly without
// retrying on another account, cooling down, or marking the account unavailable.
type requestValidationError struct {
	msg string
}

func (e requestValidationError) Error() string {
	return e.msg
}

func (e requestValidationError) StatusCode() int {
	return http.StatusBadRequest
}

func (e requestValidationError) IsRequestFault() bool {
	return true
}

func validateRequestAttachments(from, to string, payload []byte) error {
	if err := translatorcommon.ValidateRequestAttachments(from, to, payload); err != nil {
		return requestValidationError{msg: err.Error()}
	}
	return nil
}
