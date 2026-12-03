package apitools

import (
	"encoding/json"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/errclassify"
)

// APIErrorDetail is the structured error payload shared by management API tools
// and handlers. It matches the admin panel's extractApiErrorCode /
// extractApiErrorMessage / extractApiErrorDetails helpers.
type APIErrorDetail struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

// APIErrorPayload is the standard JSON error envelope:
// {"error": {"code": "...", "message": "...", "details": {...}}}.
type APIErrorPayload struct {
	Error APIErrorDetail `json:"error"`
}

// NewAPIError builds a structured error envelope with optional details.
func NewAPIError(code, message string, details ...map[string]any) APIErrorPayload {
	var merged map[string]any
	for _, item := range details {
		if len(item) == 0 {
			continue
		}
		if merged == nil {
			merged = make(map[string]any, len(item))
		}
		for k, v := range item {
			if v != nil {
				merged[k] = v
			}
		}
	}
	return APIErrorPayload{
		Error: APIErrorDetail{
			Code:    strings.TrimSpace(code),
			Message: strings.TrimSpace(message),
			Details: merged,
		},
	}
}

// SanitizeErrorText redacts embedded proxy credentials, bearer tokens, cookies,
// database passwords, and API keys from an error message, collapses whitespace,
// and caps its length so user-facing error details remain safe and readable.
func SanitizeErrorText(raw string) string {
	return errclassify.SanitizeText(raw)
}

// ClassifyUpstreamError classifies an outbound HTTP/proxy/network error with optional
// proxy/upstream context into a structured, sanitized result.
func ClassifyUpstreamError(err error, ctx errclassify.Context) errclassify.ClassifiedError {
	return errclassify.Classify(err, ctx)
}

// DescribeUpstreamNetworkError classifies an outbound HTTP/network error into
// a stable machine code and a clear, actionable Chinese explanation.
func DescribeUpstreamNetworkError(err error) (code string, message string) {
	classified := errclassify.Classify(err, errclassify.Context{})
	return classified.Code, classified.Summary
}

// ExtractUpstreamErrorSummary extracts a concise, user-readable error summary
// from an upstream HTTP response body (JSON or plain text), ignoring HTML pages.
func ExtractUpstreamErrorSummary(body []byte) string {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "<!doctype html") || strings.HasPrefix(lower, "<html") {
		return ""
	}

	var parsed map[string]any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil && parsed != nil {
		if msg := extractJSONErrorMessage(parsed); msg != "" {
			return SanitizeErrorText(msg)
		}
	}
	return SanitizeErrorText(trimmed)
}

func extractJSONErrorMessage(m map[string]any) string {
	if errField, ok := m["error"]; ok {
		switch typed := errField.(type) {
		case string:
			if msg := strings.TrimSpace(typed); msg != "" {
				if extra, ok := m["message"].(string); ok && strings.TrimSpace(extra) != "" && !strings.EqualFold(strings.TrimSpace(extra), msg) {
					return msg + ": " + strings.TrimSpace(extra)
				}
				return msg
			}
		case map[string]any:
			if nested := extractJSONErrorMessage(typed); nested != "" {
				return nested
			}
		}
	}
	for _, key := range []string{"detail", "message", "error_description", "reason", "title"} {
		switch typed := m[key].(type) {
		case string:
			if s := strings.TrimSpace(typed); s != "" {
				return s
			}
		case map[string]any:
			if nested := extractJSONErrorMessage(typed); nested != "" {
				return nested
			}
		}
	}
	return ""
}
