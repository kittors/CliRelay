package bodyutil

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/jsonstrict"
)

// checkedJSONBodyKey holds the checkedJSONBody CheckJSONRequestBody last passed.
const checkedJSONBodyKey = "cliproxy.request_body_json_checked"

// checkedJSONBody is a stored body that passed the check, and where its
// top-level members are.
type checkedJSONBody struct {
	storage BodyStorage
	outline *jsonstrict.Outline
}

func checkedBody(c *gin.Context, storage BodyStorage) (checkedJSONBody, bool) {
	value, _ := c.Get(checkedJSONBodyKey)
	checked, ok := value.(checkedJSONBody)
	return checked, ok && checked.storage == storage
}

// CheckJSONRequestBody reports whether the request body is one strict JSON
// text (see jsonstrict): a *jsonstrict.Error when it is not, or the error of
// reading it. An empty body passes, for the handler to answer as it always has.
//
// A model request is read by several parsers before it leaves: the request
// stages decode it with encoding/json, the handler, the request guard and the
// translators read it with gjson, and the executors send it on to an upstream
// that parses it its own way. They disagree on a repeated member name and on
// text that is not quite JSON, so such a body is refused before any of them
// reads it, and every reader sees the same request.
//
// The answer is kept with the stored body: a body checked once is not read
// again, and one a stage replaced with SetRequestBody is checked anew. A body
// spilled to disk is read from there in pieces, never whole.
func CheckJSONRequestBody(c *gin.Context, limit int64) error {
	storage, err := GetRequestBodyStorage(c, limit)
	if err != nil || storage == nil || storage.Size() == 0 {
		return err
	}
	if _, ok := checkedBody(c, storage); ok {
		return nil
	}
	var outline *jsonstrict.Outline
	if storage.IsDisk() {
		if _, err = storage.Seek(0, io.SeekStart); err != nil {
			return err
		}
		outline, err = jsonstrict.CheckReaderOutline(storage)
		if restoreErr := restoreRequestBody(c, storage); err == nil {
			err = restoreErr
		}
	} else {
		var data []byte
		if data, err = storage.Bytes(); err == nil {
			outline, err = jsonstrict.CheckOutline(data)
		}
	}
	if err != nil {
		return err
	}
	c.Set(checkedJSONBodyKey, checkedJSONBody{storage: storage, outline: outline})
	return nil
}

// DecodeJSONRequestMembers is DecodeJSONRequestBody for a v that takes only the
// top-level members named: "model" or "stream", out of a conversation that may
// be tens of megabytes. It reads those members and nothing else of the body,
// from where the check found them (see CheckJSONRequestBody), and decodes them
// with encoding/json as DecodeJSONRequestBody would: a member whose name
// differs only in case counts, and of several the last one wins.
//
// A body that is not one strict JSON object is decoded whole, so that what it
// decodes to, or fails with, is DecodeJSONRequestBody's own answer.
func DecodeJSONRequestMembers(c *gin.Context, limit int64, v any, names ...string) (err error) {
	storage, err := GetRequestBodyStorage(c, limit)
	if err != nil {
		return err
	}
	if storage == nil || CheckJSONRequestBody(c, limit) != nil {
		return DecodeJSONRequestBody(c, limit, v)
	}
	checked, ok := checkedBody(c, storage)
	if !ok || !checked.outline.Object || checked.outline.Truncated {
		return DecodeJSONRequestBody(c, limit, v)
	}
	defer func() {
		if restoreErr := restoreRequestBody(c, storage); err == nil {
			err = restoreErr
		}
	}()
	members := []byte{'{'}
	for _, member := range checked.outline.Members {
		if !slices.ContainsFunc(names, func(name string) bool { return strings.EqualFold(name, member.Name) }) {
			continue
		}
		if _, err = storage.Seek(member.Start, io.SeekStart); err != nil {
			return err
		}
		value := make([]byte, member.End-member.Start)
		if _, err = io.ReadFull(storage, value); err != nil {
			return err
		}
		name, err := json.Marshal(member.Name)
		if err != nil {
			return err
		}
		if len(members) > 1 {
			members = append(members, ',')
		}
		members = append(append(append(members, name...), ':'), value...)
	}
	return json.Unmarshal(append(members, '}'), v)
}

// RequestBodyProblem is how a model request is answered whose body could not
// be read or is not one strict JSON text: an HTTP status and the fields of the
// OpenAI-shaped error every model endpoint answers such a request with.
type RequestBodyProblem struct {
	Status  int
	Type    string
	Code    string
	Message string
}

// DescribeRequestBodyError says how to answer a model request whose body
// failed CheckJSONRequestBody or ReadRequestBody.
func DescribeRequestBodyError(err error) RequestBodyProblem {
	var invalid *jsonstrict.Error
	switch {
	case errors.As(err, &invalid) && invalid.Duplicate:
		// The name in the message is the client's own, cut short; nothing of a
		// string value is ever quoted (see jsonstrict.Error).
		return RequestBodyProblem{http.StatusBadRequest, "invalid_request_error", "duplicate_json_member", "Invalid request: " + invalid.Error()}
	case errors.As(err, &invalid):
		return RequestBodyProblem{http.StatusBadRequest, "invalid_request_error", "invalid_json", "Invalid request: the body is not valid JSON: " + invalid.Error()}
	case IsTooLarge(err):
		return RequestBodyProblem{http.StatusRequestEntityTooLarge, "invalid_request_error", "request_body_too_large", "Request body too large"}
	case IsStorageUnavailable(err):
		return RequestBodyProblem{http.StatusInsufficientStorage, "server_error", "request_body_storage_unavailable", "Request body temporary storage unavailable"}
	case IsTimeout(err):
		return RequestBodyProblem{http.StatusRequestTimeout, "request_timeout", "request_timeout", "Request timed out while reading the request body"}
	}
	return RequestBodyProblem{http.StatusBadRequest, "invalid_request_error", "", fmt.Sprintf("Invalid request: %v", err)}
}
