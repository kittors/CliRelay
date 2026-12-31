package usagelogs

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/accessfreeze"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/routetrace"
)

// PublicRouteSummary is the redacted retry and failover summary exposed to
// portal users and API key lookup callers.
type PublicRouteSummary struct {
	ID       int64                `json:"id"`
	Attempts []PublicRouteAttempt `json:"attempts"`
	Stopped  string               `json:"stopped"`
	Omitted  int                  `json:"omitted"`
}

// PublicRouteAttempt describes one finished upstream attempt without exposing
// internal account IDs, labels, channel names, groups, or raw upstream errors.
type PublicRouteAttempt struct {
	N          int    `json:"n"`
	Provider   string `json:"provider"`
	Account    int    `json:"account"`
	Change     string `json:"change"`
	At         string `json:"at"`
	DurationMs int64  `json:"duration_ms"`
	Outcome    string `json:"outcome"`
	Status     int    `json:"status"`
	Reason     string `json:"reason"`
}

type storedRouteTraceEnvelope struct {
	Diagnostic struct {
		RouteTrace *routetrace.Trace `json:"route_trace"`
	} `json:"diagnostic"`
}

func emptyPublicRouteSummary(id int64) PublicRouteSummary {
	return PublicRouteSummary{
		ID:       id,
		Attempts: []PublicRouteAttempt{},
		Stopped:  "unknown",
		Omitted:  0,
	}
}

func buildPublicRouteContentResponse(
	id int64,
	format string,
	query func() (usage.LogContentPartResult, error),
	notFoundMessage string,
	action string,
) LogContentResponse {
	if format == "text" {
		return LogContentResponse{
			Status:  http.StatusBadRequest,
			Payload: errorPayload("invalid_log_content_format", "路由过程摘要（part=route）仅支持 JSON 格式（format=json）"),
		}
	}
	result, err := query()
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			return LogContentResponse{Status: http.StatusNotFound, Payload: errorPayload("log_entry_not_found", notFoundMessage)}
		}
		return LogContentResponse{Status: http.StatusInternalServerError, Payload: internalErrorPayload(action, err)}
	}
	return LogContentResponse{Status: http.StatusOK, Payload: BuildPublicRouteSummary(id, result.Content)}
}

// BuildPublicRouteSummary extracts diagnostic.route_trace from detail_content
// and maps it to a fixed, redacted portal payload. Logs without a stored trace
// return an empty non-nil attempts slice with stopped="unknown".
func BuildPublicRouteSummary(id int64, detailContent string) PublicRouteSummary {
	summary := emptyPublicRouteSummary(id)
	raw := strings.TrimSpace(detailContent)
	if raw == "" {
		return summary
	}
	var env storedRouteTraceEnvelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil || env.Diagnostic.RouteTrace == nil {
		return summary
	}
	trace := env.Diagnostic.RouteTrace
	if trace.Omitted > 0 {
		summary.Omitted = trace.Omitted
	}
	if len(trace.Steps) == 0 {
		return summary
	}

	accountNums := make(map[string]int)
	nextAccount := 1
	var (
		hasPrev      bool
		prevProvider string
		prevAccount  int
	)
	for _, step := range trace.Steps {
		if step.Kind != routetrace.KindAttempt {
			continue
		}
		outcome, ok := normalizePublicRouteOutcome(step)
		if !ok {
			continue
		}
		normProvider := strings.ToLower(strings.TrimSpace(step.Provider))
		accountKey := routeAccountIdentity(normProvider, step)
		accountNum, exists := accountNums[accountKey]
		if !exists {
			accountNum = nextAccount
			accountNums[accountKey] = accountNum
			nextAccount++
		}
		change := "first"
		if hasPrev {
			switch {
			case normProvider != prevProvider:
				change = "switched_provider"
			case accountNum != prevAccount:
				change = "switched_account"
			default:
				change = "same_account"
			}
		}
		hasPrev = true
		prevProvider = normProvider
		prevAccount = accountNum

		providerDisplay, known := accessfreeze.ProviderDisplayName(step.Provider)
		if !known {
			providerDisplay = ""
		}
		n := step.Attempt
		if n <= 0 {
			n = len(summary.Attempts) + 1
		}
		at := ""
		if !step.At.IsZero() {
			at = step.At.UTC().Format(time.RFC3339Nano)
		}
		durationMs := step.DurationMs
		if durationMs < 0 {
			durationMs = 0
		}
		status := step.Status
		if status < 0 {
			status = 0
		}
		reason := ""
		if outcome != "success" {
			reason = classifyPublicRouteReason(step)
		}
		summary.Attempts = append(summary.Attempts, PublicRouteAttempt{
			N:          n,
			Provider:   providerDisplay,
			Account:    accountNum,
			Change:     change,
			At:         at,
			DurationMs: durationMs,
			Outcome:    outcome,
			Status:     status,
			Reason:     reason,
		})
	}
	summary.Stopped = classifyPublicRouteStopped(trace)
	return summary
}

func routeAccountIdentity(normProvider string, step routetrace.Step) string {
	if id := strings.TrimSpace(step.AuthID); id != "" {
		return normProvider + "\x00id\x00" + id
	}
	if label := strings.TrimSpace(step.AuthLabel); label != "" {
		return normProvider + "\x00label\x00" + label
	}
	if group := strings.TrimSpace(step.Group); group != "" {
		return normProvider + "\x00group\x00" + group
	}
	return normProvider + "\x00unknown"
}

func normalizePublicRouteOutcome(step routetrace.Step) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(step.Outcome)) {
	case routetrace.OutcomeSuccess:
		return "success", true
	case routetrace.OutcomeFailed:
		return "failed", true
	case routetrace.OutcomeCanceled, "cancelled":
		return "cancelled", true
	case "":
		if step.Status == 0 && strings.TrimSpace(step.Cause) == "" && strings.TrimSpace(step.Error) == "" {
			return "", false
		}
		return "failed", true
	default:
		return "failed", true
	}
}

func classifyPublicRouteReason(step routetrace.Step) string {
	cause := strings.ToLower(strings.TrimSpace(step.Cause))
	status := step.Status
	msg := strings.ToLower(step.Error)

	switch cause {
	case "rate_limited":
		return "rate_limited"
	case "overloaded":
		return "overloaded"
	case "quota_exhausted", "payment_required":
		return "quota"
	case "unauthorized", "token_refreshing", "reauth_required":
		return "auth"
	case routetrace.CauseRequestInvalid, routetrace.CauseContentUnsupported, "model_unavailable", "not_found":
		return "invalid_request"
	case routetrace.CauseContentPolicy, routetrace.CauseUpstreamContentRefusal, "safety_block":
		return "content_policy"
	case routetrace.CauseFirstTokenTimeout:
		return "timeout"
	case routetrace.CauseNetwork, routetrace.CauseStreamIncomplete:
		return "network"
	case "upstream_error":
		return refineUpstreamErrorReason(status, msg)
	}

	switch {
	case status == http.StatusTooManyRequests:
		return "rate_limited"
	case status == 529:
		return "overloaded"
	case status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout || status == 524:
		return "timeout"
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return "auth"
	case status == http.StatusPaymentRequired:
		return "quota"
	case status == http.StatusBadRequest || status == http.StatusNotFound ||
		status == http.StatusMethodNotAllowed || status == http.StatusRequestEntityTooLarge ||
		status == http.StatusUnsupportedMediaType || status == http.StatusUnprocessableEntity:
		return "invalid_request"
	case status >= 500 && status <= 599:
		return refineUpstreamErrorReason(status, msg)
	}

	switch {
	case containsAnySubstring(msg, "overload", "at capacity"):
		return "overloaded"
	case containsAnySubstring(msg, "timeout", "timed out", "deadline exceeded"):
		return "timeout"
	case containsAnySubstring(msg, "rate limit", "too many requests"):
		return "rate_limited"
	case containsAnySubstring(msg, "quota", "insufficient", "billing", "credit"):
		return "quota"
	case containsAnySubstring(msg, "content_policy", "content policy", "safety", "moderation"):
		return "content_policy"
	case containsAnySubstring(msg, "connection", "network", "eof", "broken pipe", "reset by peer", "dns", "tls"):
		return "network"
	default:
		return "unknown"
	}
}

func refineUpstreamErrorReason(status int, lowerMsg string) string {
	if status == 529 || containsAnySubstring(lowerMsg, "overload", "at capacity", "too many concurrent") {
		return "overloaded"
	}
	if status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout || status == 524 ||
		containsAnySubstring(lowerMsg, "timeout", "timed out", "deadline exceeded") {
		return "timeout"
	}
	return "upstream_error"
}

func containsAnySubstring(haystack string, needles ...string) bool {
	if haystack == "" {
		return false
	}
	for _, needle := range needles {
		if strings.Contains(haystack, needle) {
			return true
		}
	}
	return false
}

func isNotRetryableRouteCause(cause string) bool {
	switch strings.ToLower(strings.TrimSpace(cause)) {
	case routetrace.CauseRequestInvalid, routetrace.CauseContentPolicy, routetrace.CauseUpstreamContentRefusal, "safety_block":
		return true
	default:
		return false
	}
}

func classifyPublicRouteStopped(trace *routetrace.Trace) string {
	sawExhausted := false
	for _, step := range trace.Steps {
		if step.Kind == routetrace.KindExhausted {
			sawExhausted = true
		}
	}
	for i := len(trace.Steps) - 1; i >= 0; i-- {
		step := trace.Steps[i]
		switch step.Kind {
		case routetrace.KindAttempt:
			outcome, ok := normalizePublicRouteOutcome(step)
			if !ok {
				continue
			}
			switch outcome {
			case "success":
				return "succeeded"
			case "cancelled":
				return "client_closed"
			default:
				if trace.Pinned || isNotRetryableRouteCause(step.Cause) {
					return "not_retryable"
				}
				if sawExhausted {
					return "exhausted"
				}
				return "unknown"
			}
		case routetrace.KindExhausted:
			return "exhausted"
		case routetrace.KindQueue, routetrace.KindWait:
			switch strings.ToLower(strings.TrimSpace(step.Outcome)) {
			case routetrace.OutcomeCanceled, "cancelled":
				return "client_closed"
			}
		}
	}
	return "unknown"
}
