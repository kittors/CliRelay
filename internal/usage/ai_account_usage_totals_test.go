package usage

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// seedUsageBucket writes one rollup row worth n requests, a tenth of them
// failed, at ten tokens and one cent each.
func seedUsageBucket(t *testing.T, kind, start, subject, model, endUser, key string, n int64) {
	t.Helper()
	execTestSQL(t, `
		INSERT INTO usage_rollup_buckets (
			tenant_id, bucket_kind, bucket_start, api_key_id, end_user_id, auth_subject_id,
			model, source, channel_name, request_count, success_count, failure_count, total_tokens, cost_total, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, 'codex', '', ?, ?, ?, ?, ?, ?)
	`, usageBoardTenant, kind, start, key, endUser, subject, model, n, n-n/10, n/10, n*10, float64(n)/100, time.Now().UTC().Format(time.RFC3339Nano))
}

// A span takes whole buckets inside it and the matching share of the two it
// cuts through, from hours where they are kept and from days before that.
func checkUsageInSpans(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 30, 0, 0, time.UTC)
	for hour := range 24 {
		seedUsageBucket(t, "hour", fmt.Sprintf("2026-12-18T%02d", hour), "authsub_a", "gpt-5", "", "", 100)
	}
	seedUsageBucket(t, "hour", "2026-12-18T10", "authsub_a", "gpt-image", "", "", 40)
	seedUsageBucket(t, "hour", "2026-12-20T12", "authsub_a", "gpt-5", "", "", 30) // half an hour old
	seedUsageBucket(t, "day", "2026-12-18", "authsub_a", "gpt-5", "", "", 2400)   // the same requests as the hours
	seedUsageBucket(t, "day", "2026-10-05", "authsub_a", "gpt-5", "", "", 240)
	seedUsageBucket(t, "hour", "2026-10-05T03", "authsub_a", "gpt-5", "", "", 7) // already pruned in production
	seedUsageBucket(t, "hour", "2026-12-18T10", "authsub_b", "gpt-5", "", "", 5)

	at := func(value string) time.Time {
		parsed, err := time.Parse("2006-01-02T15:04", value)
		if err != nil {
			t.Fatal(err)
		}
		return parsed
	}
	span := func(subject, from, to string) AIAccountUsageSpan {
		return AIAccountUsageSpan{SubjectID: subject, Start: at(from), End: at(to)}
	}
	textOnly := span("authsub_a", "2026-12-18T10:00", "2026-12-18T11:00")
	textOnly.Covers = func(model string) bool { return !strings.Contains(model, "image") }

	got, err := QueryAIAccountUsageInSpans([]AIAccountUsageSpan{
		span("authsub_a", "2026-12-18T09:30", "2026-12-18T11:15"), // 50 + 140 + 25
		textOnly,
		span("authsub_b", "2026-12-18T00:00", "2026-12-19T00:00"),
		span("authsub_a", "2026-10-05T06:00", "2026-10-05T18:00"), // half a day
		span("authsub_a", "2026-12-20T12:00", "2026-12-20T12:30"), // the hour still filling
		span("authsub_a", "2026-12-19T00:00", "2026-12-18T00:00"), // backwards
		span("", "2026-12-18T00:00", "2026-12-19T00:00"),
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	want := []UsageTotals{
		{Requests: 215, Failures: 22, Tokens: 2150, Cost: 2.15},
		{Requests: 100, Failures: 10, Tokens: 1000, Cost: 1},
		{Requests: 5, Failures: 0, Tokens: 50, Cost: 0.05},
		{Requests: 120, Failures: 12, Tokens: 1200, Cost: 1.2},
		{Requests: 30, Failures: 3, Tokens: 300, Cost: 0.3},
		{}, {},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("totals = %+v\nwant %+v", got, want)
	}
}

func checkDailyAndCycleTotals(t *testing.T) {
	reset := quotaDaysStart.Add(quotaDaysWeek)
	recordReading(t, quotaDaysSubject, "code_week", quotaDaysStart.Add(time.Hour), 90, &reset)
	for range 3 {
		projectSubjectRequest(t, quotaDaysSubject, quotaDaysStart.Add(2*time.Hour), 50)
	}
	projectSubjectRequest(t, quotaDaysSubject, quotaDaysStart.Add(oneDay), 50)

	daily, err := QueryAIAccountDailyTotals([]string{quotaDaysSubject, "authsub_none"}, "2026-12-08")
	if err != nil {
		t.Fatal(err)
	}
	if days := daily[quotaDaysSubject]; len(daily) != 1 || len(days) != 1 || days["2026-12-08"].Requests != 1 {
		t.Fatalf("daily = %+v, want one request on the 8th and nothing older", daily)
	}
	cycles, err := QueryAIAccountCycleTotals([]string{quotaDaysSubject}, quotaDaysStart.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got := cycles[quotaDaysSubject]; len(got) != 1 || !got[0].StartedAt.Equal(quotaDaysStart) || got[0].Requests != 4 || got[0].Tokens != 200 {
		t.Fatalf("cycles = %+v, want one of four requests from %v", got, quotaDaysStart)
	}
	if none, err := QueryAIAccountCycleTotals([]string{quotaDaysSubject}, quotaDaysStart.Add(time.Hour)); err != nil || len(none) != 0 {
		t.Fatalf("cycles that started later = %+v (%v), want none", none, err)
	}
}

// Requests were counted per period long before shares were kept, so the weeks
// from before the history show what they cost and no share.
func TestAttachCycleTotals(t *testing.T) {
	now := quotaDaysStart.Add(3 * oneDay)
	used := 40.0
	tracked := []AIAccountQuotaPeriod{{QuotaKey: "code_week", StartedAt: quotaDaysStart, DueAt: quotaDaysStart.Add(quotaDaysWeek), WindowSeconds: 604800, UsedPercent: &used}}
	cycle := func(start time.Duration, requests int64) AIAccountCycleTotals {
		return AIAccountCycleTotals{StartedAt: quotaDaysStart.Add(start), UsageTotals: UsageTotals{Requests: requests, Cost: float64(requests)}}
	}
	periods, totals := AttachCycleTotals("code_week", tracked, []AIAccountCycleTotals{
		cycle(-14*oneDay, 5), cycle(-5*oneDay, 7), cycle(0, 10), cycle(time.Second, 1),
	}, now)

	if len(periods) != 3 {
		t.Fatalf("periods = %+v, want three", periods)
	}
	for i, want := range []struct {
		start, ended time.Duration
		early        bool
		requests     int64
	}{
		{-14 * oneDay, -7 * oneDay, false, 5},
		{-5 * oneDay, 0, true, 7}, // cut short by the one that is tracked
		{0, -1, false, 11},        // counted under two starts a second apart
	} {
		got := periods[i]
		ended := quotaDaysStart.Add(want.ended)
		if want.ended == -1 {
			ended = time.Time{}
		}
		if !got.StartedAt.Equal(quotaDaysStart.Add(want.start)) || !got.EndedAt.Equal(ended) || got.Early() != want.early {
			t.Fatalf("period %d = %+v, want %+v", i, got, want)
		}
		if sum := totals[got.StartedAt.UnixNano()]; sum.Requests != want.requests || (got.UsedPercent != nil) != (i == 2) {
			t.Fatalf("period %d: totals %+v, share %v; want %+v", i, sum, got.UsedPercent, want)
		}
	}

	// Without any tracked period the counted ones stand alone, the last running.
	periods, _ = AttachCycleTotals("code_week", nil, []AIAccountCycleTotals{cycle(-7*oneDay, 5), cycle(0, 7)}, now)
	if len(periods) != 2 || !periods[1].EndedAt.IsZero() || !periods[0].EndedAt.Equal(quotaDaysStart) {
		t.Fatalf("periods = %+v, want a finished and a running one", periods)
	}
}

// One row per day, consumer and account: a portal user's keys add up under the
// user, and a call that names nobody is still counted.
func checkQueryConsumerDays(t *testing.T) {
	seedUsageBucket(t, "day", "2026-12-17", "authsub_a", "gpt-5", "u1", "k1", 90)
	seedUsageBucket(t, "day", "2026-12-18", "authsub_a", "gpt-5", "u1", "k1", 10)
	seedUsageBucket(t, "day", "2026-12-18", "authsub_a", "gpt-5-mini", "u1", "k2", 20)
	seedUsageBucket(t, "day", "2026-12-18", "authsub_b", "gpt-5", "u1", "k1", 30)
	seedUsageBucket(t, "day", "2026-12-18", "", "gpt-5", "", "k3", 40)
	seedUsageBucket(t, "day", "2026-12-18", "authsub_a", "gpt-5", "", "", 50)
	seedUsageBucket(t, "hour", "2026-12-18T10", "authsub_a", "gpt-5", "u1", "k1", 10)

	days, names, err := QueryConsumerDays(usageBoardTenant, "2026-12-18")
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(days))
	for _, day := range days {
		got = append(got, fmt.Sprintf("%s %q %q %d %v", day.Day, day.Consumer, day.Subject, day.Requests, day.Cost))
	}
	want := []string{
		`2026-12-18 "" "authsub_a" 50 0.5`,
		`2026-12-18 "key:k3" "" 40 0.4`,
		`2026-12-18 "eu:u1" "authsub_a" 30 0.3`,
		`2026-12-18 "eu:u1" "authsub_b" 30 0.3`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("days = %q\nwant %q", got, want)
	}
	if len(names) != 2 || names[0].Key != "key:k3" || names[0].Kind != "api_key" || names[1].Key != "eu:u1" || names[1].Kind != "end_user" {
		t.Fatalf("names = %+v, want the key and the user once each", names)
	}
	if other, _, err := QueryConsumerDays("bbbbbbbb-0000-0000-0000-000000000002", "2026-12-01"); err != nil || len(other) != 0 {
		t.Fatalf("another tenant sees %+v (%v)", other, err)
	}

	// One caller's own part: everything a user sent, or only what a key did, in
	// the amount they were billed. The console above keeps the real cost.
	execTestSQL(t, `UPDATE usage_rollup_buckets SET billed_delta = -0.05 WHERE bucket_kind = 'day' AND bucket_start = '2026-12-18' AND api_key_id = 'k1' AND auth_subject_id = 'authsub_a'`)
	for _, ask := range []struct {
		tenant, user, key string
		want              []string
	}{
		{usageBoardTenant, "u1", "", []string{"authsub_a 30 0.25", "authsub_b 30 0.3"}},
		{usageBoardTenant, "", "k1", []string{"authsub_a 10 0.05", "authsub_b 30 0.3"}},
		{usageBoardTenant, "", "k3", nil},
		{usageBoardTenant, "", "", nil},
		{"bbbbbbbb-0000-0000-0000-000000000002", "u1", "", nil},
	} {
		own, err := QuerySubjectDays(ask.tenant, ask.user, ask.key, "2026-12-18")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, day := range own {
			got = append(got, fmt.Sprintf("%s %d %v", day.Subject, day.Requests, day.Cost))
		}
		if !reflect.DeepEqual(got, ask.want) {
			t.Errorf("user %q key %q: %q, want %q", ask.user, ask.key, got, ask.want)
		}
	}
}
