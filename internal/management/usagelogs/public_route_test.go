package usagelogs

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/routetrace"
)

func TestNormalizePublicLogContentPartValue(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "both"},
		{"route", "route"},
		{" ROUTE ", "route"},
		{"input", "input"},
		{"output", "output"},
		{"details", "details"},
		{"unknown", "both"},
	}
	for _, tc := range cases {
		if got := NormalizePublicLogContentPartValue(tc.in); got != tc.want {
			t.Fatalf("NormalizePublicLogContentPartValue(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := NormalizeLogContentPartValue("route"); got != "both" {
		t.Fatalf("management NormalizeLogContentPartValue(route) = %q, want both", got)
	}
}

func TestBuildPublicRouteSummary_RedactsAndTracksSequences(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 12, 0, 0, 123000000, time.UTC)
	trace := routetrace.Trace{
		Omitted:      2,
		OmittedAfter: 3,
		Steps: []routetrace.Step{
			{
				Kind:         routetrace.KindMember,
				VirtualModel: "secret-virtual-model",
				Group:        "vip-secret-group",
				Model:        "gpt-internal-alias",
				Reason:       routetrace.MemberFirst,
				At:           t0,
			},
			{
				Kind:       routetrace.KindAttempt,
				Attempt:    1,
				At:         t0,
				DurationMs: 120,
				Group:      "vip-secret-group",
				AuthID:     "auth-secret-1",
				AuthLabel:  "alice-prod@example.com",
				Provider:   "codex",
				Model:      "gpt-internal-alias",
				Outcome:    routetrace.OutcomeFailed,
				Status:     429,
				Cause:      "rate_limited",
				Error:      "UPSTREAM_RAW_ERR_1 Bearer sk-upstream-secret",
			},
			{
				Kind:       routetrace.KindAttempt,
				Attempt:    2,
				At:         t0.Add(200 * time.Millisecond),
				DurationMs: 90,
				Group:      "vip-secret-group",
				AuthID:     "auth-secret-1",
				AuthLabel:  "alice-prod@example.com",
				Provider:   "codex",
				Model:      "gpt-internal-alias",
				Outcome:    routetrace.OutcomeFailed,
				Status:     500,
				Cause:      "upstream_error",
				Error:      "UPSTREAM_RAW_ERR_2 internal stack",
			},
			{
				Kind:       routetrace.KindAttempt,
				Attempt:    3,
				At:         t0.Add(350 * time.Millisecond),
				DurationMs: 210,
				Group:      "vip-secret-group",
				AuthID:     "auth-secret-2",
				AuthLabel:  "bob-backup@example.com",
				Provider:   "codex",
				Model:      "gpt-internal-alias",
				Outcome:    routetrace.OutcomeFailed,
				Status:     503,
				Cause:      "upstream_error",
				Error:      "UPSTREAM_RAW_ERR_3 server overloaded right now",
			},
			{
				Kind:       routetrace.KindAttempt,
				Attempt:    4,
				At:         t0.Add(600 * time.Millisecond),
				DurationMs: 80,
				Group:      "secret-custom-group",
				AuthID:     "auth-secret-3",
				AuthLabel:  "private-relay-node",
				Provider:   "my-internal-relay",
				Model:      "custom-internal-model",
				Outcome:    routetrace.OutcomeFailed,
				Status:     504,
				Cause:      "upstream_error",
				Error:      "UPSTREAM_RAW_ERR_4 gateway timeout",
			},
			{
				Kind:       routetrace.KindAttempt,
				Attempt:    5,
				At:         t0.Add(750 * time.Millisecond),
				DurationMs: 50,
				Group:      "vip-secret-group",
				AuthID:     "auth-secret-1",
				AuthLabel:  "alice-prod@example.com",
				Provider:   "codex",
				Model:      "gpt-internal-alias",
				Outcome:    routetrace.OutcomeSuccess,
				Status:     200,
			},
			{
				Kind:      routetrace.KindSkip,
				AuthID:    "auth-secret-skip",
				AuthLabel: "skip@example.com",
				Reason:    routetrace.SkipSaturated,
			},
		},
	}
	rawBytes, err := json.Marshal(map[string]any{
		"diagnostic": map[string]any{
			"route_trace": trace,
		},
	})
	if err != nil {
		t.Fatalf("marshal detail: %v", err)
	}

	got := BuildPublicRouteSummary(42, string(rawBytes))
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal summary: %v", err)
	}
	text := string(encoded)

	for _, secret := range []string{
		"auth-secret-1", "auth-secret-2", "auth-secret-3", "auth-secret-skip",
		"alice-prod@example.com", "bob-backup@example.com", "private-relay-node", "skip@example.com",
		"vip-secret-group", "secret-custom-group", "secret-virtual-model",
		"gpt-internal-alias", "custom-internal-model", "my-internal-relay",
		"UPSTREAM_RAW_ERR_1", "UPSTREAM_RAW_ERR_2", "UPSTREAM_RAW_ERR_3", "UPSTREAM_RAW_ERR_4",
		"sk-upstream-secret",
	} {
		if strings.Contains(text, secret) {
			t.Fatalf("public route summary leaked %q: %s", secret, text)
		}
	}

	if got.ID != 42 || got.Stopped != "succeeded" || got.Omitted != 2 {
		t.Fatalf("summary header = {id:%d stopped:%q omitted:%d}, want {42 succeeded 2}", got.ID, got.Stopped, got.Omitted)
	}
	if len(got.Attempts) != 5 {
		t.Fatalf("len(attempts) = %d, want 5 (%+v)", len(got.Attempts), got.Attempts)
	}
	want := []PublicRouteAttempt{
		{N: 1, Provider: "Codex", Account: 1, Change: "first", At: "2026-12-24T12:00:00.123Z", DurationMs: 120, Outcome: "failed", Status: 429, Reason: "rate_limited"},
		{N: 2, Provider: "Codex", Account: 1, Change: "same_account", At: "2026-12-24T12:00:00.323Z", DurationMs: 90, Outcome: "failed", Status: 500, Reason: "upstream_error"},
		{N: 3, Provider: "Codex", Account: 2, Change: "switched_account", At: "2026-12-24T12:00:00.473Z", DurationMs: 210, Outcome: "failed", Status: 503, Reason: "overloaded"},
		{N: 4, Provider: "", Account: 3, Change: "switched_provider", At: "2026-12-24T12:00:00.723Z", DurationMs: 80, Outcome: "failed", Status: 504, Reason: "timeout"},
		{N: 5, Provider: "Codex", Account: 1, Change: "switched_provider", At: "2026-12-24T12:00:00.873Z", DurationMs: 50, Outcome: "success", Status: 200, Reason: ""},
	}
	for i := range want {
		if got.Attempts[i] != want[i] {
			t.Fatalf("attempt[%d] = %+v, want %+v", i, got.Attempts[i], want[i])
		}
	}
}

func TestBuildPublicRouteSummary_ExhaustedAndLegacy(t *testing.T) {
	rawExhausted, err := json.Marshal(map[string]any{
		"diagnostic": map[string]any{
			"route_trace": routetrace.Trace{
				Steps: []routetrace.Step{
					{
						Kind:      routetrace.KindAttempt,
						Attempt:   1,
						Provider:  "claude",
						AuthID:    "c-1",
						AuthLabel: "claude-main@example.com",
						Outcome:   routetrace.OutcomeFailed,
						Status:    401,
						Cause:     "unauthorized",
						Error:     "RAW_AUTH_ERROR",
					},
					{
						Kind:      routetrace.KindExhausted,
						Status:    503,
						ErrorCode: "no_available_account",
						Error:     "RAW_EXHAUSTED_ERROR",
						Candidates: []routetrace.Candidate{
							{AuthID: "cand-secret-id", Label: "cand@example.com", Provider: "claude", State: "cooldown"},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal exhausted detail: %v", err)
	}

	got := BuildPublicRouteSummary(7, string(rawExhausted))
	encoded, _ := json.Marshal(got)
	for _, secret := range []string{"c-1", "claude-main@example.com", "RAW_AUTH_ERROR", "RAW_EXHAUSTED_ERROR", "cand-secret-id", "cand@example.com"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("exhausted summary leaked %q: %s", secret, string(encoded))
		}
	}
	if got.Stopped != "exhausted" || len(got.Attempts) != 1 || got.Attempts[0].Reason != "auth" {
		t.Fatalf("exhausted summary = %+v", got)
	}

	for name, content := range map[string]string{
		"empty":        "",
		"corrupt json": "{not-json",
		"no diag":      `{"client":{"ip":"127.0.0.1"}}`,
		"no trace":     `{"diagnostic":{"request_id":"r1"}}`,
		"empty steps":  `{"diagnostic":{"route_trace":{"steps":[]}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			legacy := BuildPublicRouteSummary(9, content)
			if legacy.ID != 9 || legacy.Attempts == nil || len(legacy.Attempts) != 0 || legacy.Stopped != "unknown" || legacy.Omitted != 0 {
				t.Fatalf("legacy(%s) = %#v, want empty non-nil attempts", name, legacy)
			}
			b, err := json.Marshal(legacy)
			if err != nil {
				t.Fatalf("marshal legacy: %v", err)
			}
			if !strings.Contains(string(b), `"attempts":[]`) {
				t.Fatalf("legacy(%s) JSON = %s, want attempts:[]", name, string(b))
			}
		})
	}
}

func TestBuildPublicRouteSummary_ReasonsStoppedAndOpenTail(t *testing.T) {
	reasonCases := []struct {
		name string
		step routetrace.Step
		want string
	}{
		{"rate_limited", routetrace.Step{Kind: routetrace.KindAttempt, Outcome: routetrace.OutcomeFailed, Status: 429, Cause: "rate_limited"}, "rate_limited"},
		{"overloaded_529", routetrace.Step{Kind: routetrace.KindAttempt, Outcome: routetrace.OutcomeFailed, Status: 529, Cause: "upstream_error"}, "overloaded"},
		{"overloaded_msg", routetrace.Step{Kind: routetrace.KindAttempt, Outcome: routetrace.OutcomeFailed, Status: 503, Error: "server at capacity"}, "overloaded"},
		{"timeout_cause", routetrace.Step{Kind: routetrace.KindAttempt, Outcome: routetrace.OutcomeFailed, Cause: routetrace.CauseFirstTokenTimeout}, "timeout"},
		{"timeout_status", routetrace.Step{Kind: routetrace.KindAttempt, Outcome: routetrace.OutcomeFailed, Status: 408}, "timeout"},
		{"network_cause", routetrace.Step{Kind: routetrace.KindAttempt, Outcome: routetrace.OutcomeFailed, Cause: routetrace.CauseNetwork}, "network"},
		{"network_stream", routetrace.Step{Kind: routetrace.KindAttempt, Outcome: routetrace.OutcomeFailed, Cause: routetrace.CauseStreamIncomplete}, "network"},
		{"auth_reauth", routetrace.Step{Kind: routetrace.KindAttempt, Outcome: routetrace.OutcomeFailed, Status: 401, Cause: "reauth_required"}, "auth"},
		{"auth_refresh", routetrace.Step{Kind: routetrace.KindAttempt, Outcome: routetrace.OutcomeFailed, Status: 401, Cause: "token_refreshing"}, "auth"},
		{"quota_exhausted", routetrace.Step{Kind: routetrace.KindAttempt, Outcome: routetrace.OutcomeFailed, Status: 429, Cause: "quota_exhausted"}, "quota"},
		{"quota_payment", routetrace.Step{Kind: routetrace.KindAttempt, Outcome: routetrace.OutcomeFailed, Status: 402, Cause: "payment_required"}, "quota"},
		{"invalid_request", routetrace.Step{Kind: routetrace.KindAttempt, Outcome: routetrace.OutcomeFailed, Status: 400, Cause: routetrace.CauseRequestInvalid}, "invalid_request"},
		{"invalid_model", routetrace.Step{Kind: routetrace.KindAttempt, Outcome: routetrace.OutcomeFailed, Status: 404, Cause: "model_unavailable"}, "invalid_request"},
		{"content_policy", routetrace.Step{Kind: routetrace.KindAttempt, Outcome: routetrace.OutcomeFailed, Status: 400, Cause: routetrace.CauseContentPolicy}, "content_policy"},
		{"content_refusal", routetrace.Step{Kind: routetrace.KindAttempt, Outcome: routetrace.OutcomeFailed, Status: 400, Cause: routetrace.CauseUpstreamContentRefusal}, "content_policy"},
		{"safety_block", routetrace.Step{Kind: routetrace.KindAttempt, Outcome: routetrace.OutcomeFailed, Status: 400, Cause: "safety_block"}, "content_policy"},
		{"upstream_error", routetrace.Step{Kind: routetrace.KindAttempt, Outcome: routetrace.OutcomeFailed, Status: 502, Cause: "upstream_error"}, "upstream_error"},
		{"unknown", routetrace.Step{Kind: routetrace.KindAttempt, Outcome: routetrace.OutcomeFailed, Error: "mystery glitch"}, "unknown"},
	}
	for _, tc := range reasonCases {
		t.Run("reason/"+tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(map[string]any{"diagnostic": map[string]any{"route_trace": routetrace.Trace{Steps: []routetrace.Step{tc.step}}}})
			got := BuildPublicRouteSummary(1, string(raw))
			if len(got.Attempts) != 1 || got.Attempts[0].Reason != tc.want {
				t.Fatalf("reason = %+v, want %q", got.Attempts, tc.want)
			}
		})
	}

	stoppedCases := []struct {
		name  string
		trace routetrace.Trace
		want  string
		count int
	}{
		{
			name:  "not_retryable_request",
			trace: routetrace.Trace{Steps: []routetrace.Step{{Kind: routetrace.KindAttempt, Attempt: 1, Outcome: routetrace.OutcomeFailed, Status: 400, Cause: routetrace.CauseRequestInvalid}}},
			want:  "not_retryable",
			count: 1,
		},
		{
			name:  "not_retryable_content",
			trace: routetrace.Trace{Steps: []routetrace.Step{{Kind: routetrace.KindAttempt, Attempt: 1, Outcome: routetrace.OutcomeFailed, Status: 400, Cause: routetrace.CauseUpstreamContentRefusal}}},
			want:  "not_retryable",
			count: 1,
		},
		{
			name:  "not_retryable_pinned",
			trace: routetrace.Trace{Pinned: true, Steps: []routetrace.Step{{Kind: routetrace.KindAttempt, Attempt: 1, Outcome: routetrace.OutcomeFailed, Status: 429, Cause: "rate_limited"}}},
			want:  "not_retryable",
			count: 1,
		},
		{
			name:  "client_closed_attempt",
			trace: routetrace.Trace{Steps: []routetrace.Step{{Kind: routetrace.KindAttempt, Attempt: 1, Outcome: routetrace.OutcomeCanceled, Error: "context canceled"}}},
			want:  "client_closed",
			count: 1,
		},
		{
			name: "client_closed_wait",
			trace: routetrace.Trace{Steps: []routetrace.Step{
				{Kind: routetrace.KindAttempt, Attempt: 1, Outcome: routetrace.OutcomeFailed, Status: 429, Cause: "rate_limited"},
				{Kind: routetrace.KindWait, Outcome: routetrace.OutcomeCanceled},
			}},
			want:  "client_closed",
			count: 1,
		},
		{
			name: "open_tail_attempt_omitted",
			trace: routetrace.Trace{Steps: []routetrace.Step{
				{Kind: routetrace.KindAttempt, Attempt: 1, Outcome: routetrace.OutcomeFailed, Status: 429, Cause: "rate_limited"},
				{Kind: routetrace.KindAttempt, Attempt: 2},
			}},
			want:  "unknown",
			count: 1,
		},
		{
			name: "unknown_provider_switch",
			trace: routetrace.Trace{Steps: []routetrace.Step{
				{Kind: routetrace.KindAttempt, Attempt: 1, Provider: "relay-a", AuthID: "a1", Outcome: routetrace.OutcomeFailed, Status: 500},
				{Kind: routetrace.KindAttempt, Attempt: 2, Provider: "relay-b", AuthID: "b1", Outcome: routetrace.OutcomeSuccess, Status: 200},
			}},
			want:  "succeeded",
			count: 2,
		},
	}
	for _, tc := range stoppedCases {
		t.Run("stopped/"+tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(map[string]any{"diagnostic": map[string]any{"route_trace": tc.trace}})
			got := BuildPublicRouteSummary(1, string(raw))
			if got.Stopped != tc.want || len(got.Attempts) != tc.count {
				t.Fatalf("stopped=%q len=%d, want stopped=%q len=%d (%+v)", got.Stopped, len(got.Attempts), tc.want, tc.count, got.Attempts)
			}
			if tc.name == "client_closed_attempt" && got.Attempts[0].Outcome != "cancelled" {
				t.Fatalf("outcome = %q, want cancelled", got.Attempts[0].Outcome)
			}
			if tc.name == "unknown_provider_switch" && got.Attempts[1].Change != "switched_provider" {
				t.Fatalf("change = %q, want switched_provider", got.Attempts[1].Change)
			}
		})
	}
}
