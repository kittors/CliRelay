package aiaccountstatus

import (
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

func recordShare(t *testing.T, subject, provider, key string, windowSeconds int64, reset, at time.Time, left float64) {
	t.Helper()
	if err := usage.RecordAIAccountSubjectQuotaPoints(subject, provider, []usage.QuotaSnapshotPoint{{
		RecordedAt: at, Provider: provider, QuotaKey: key, QuotaLabel: key, Percent: &left, ResetAt: &reset, WindowSeconds: windowSeconds,
	}}); err != nil {
		t.Fatal(err)
	}
}

func boardWindow(t *testing.T, account UsageBoardAccountView, key string) UsageBoardWindow {
	t.Helper()
	for _, window := range account.Windows {
		if window.Key == key {
			return window
		}
	}
	t.Fatalf("account %s has no window %s: %+v", account.Name, key, account.Windows)
	return UsageBoardWindow{}
}

func TestBuildUsageBoard(t *testing.T) {
	admin := initWindowSpendServiceDB(t)
	now := time.Now().UTC().Truncate(time.Second)
	const week, fiveHours = int64(604800), int64(18000)
	left := func(v float64) *float64 { return &v }

	// A Claude account three days into its week, with a five-hour window and one
	// only Opus draws on; and a balance, which has no periods.
	weekReset := now.Add(4 * 24 * time.Hour)
	weekStart := weekReset.Add(-7 * 24 * time.Hour)
	upsertWindows(t, "authsub_claude", "claude",
		usage.QuotaWindowDTO{QuotaKey: "extra_usage", QuotaLabel: "Extra", Percent: left(80)},
		usage.QuotaWindowDTO{QuotaKey: "five_hour", QuotaLabel: "5h", Percent: left(90), ResetAt: &weekReset, WindowSeconds: fiveHours},
		usage.QuotaWindowDTO{QuotaKey: "seven_day_opus", QuotaLabel: "Opus", Percent: left(70), ResetAt: &weekReset, WindowSeconds: week},
		usage.QuotaWindowDTO{QuotaKey: "seven_day", QuotaLabel: "Weekly", Percent: left(65), ResetAt: &weekReset, WindowSeconds: week},
	)
	for _, key := range []string{"seven_day", "seven_day_opus"} {
		recordShare(t, "authsub_claude", "claude", key, week, weekReset, weekStart.Add(time.Second), 90)
		recordShare(t, "authsub_claude", "claude", key, week, weekReset, now.Add(-time.Minute), 65)
	}
	recordSpend(t, admin, "tenant-a", "authsub_claude", "claude-opus-5-6", now.Add(-26*time.Hour), 3)
	recordSpend(t, admin, "tenant-b", "authsub_claude", "claude-sonnet-5-6", now.Add(-26*time.Hour), 2)
	if _, err := admin.Exec(`
		INSERT INTO ai_account_subject_usage_buckets (auth_subject_id, bucket_kind, bucket_start, request_count, success_count, failure_count, total_tokens, cost_total, first_event_at, updated_at)
		VALUES ('authsub_claude', 'day', ?, 2, 1, 1, 700, 5, ?, ?)`,
		now.Add(-26*time.Hour).Format("2006-01-02"), now, now); err != nil {
		t.Fatal(err)
	}

	board, err := BuildUsageBoard([]UsageBoardAccount{
		{Subject: "authsub_claude", Name: "main", Provider: "claude"},
		{Subject: "authsub_off", Name: "off", Provider: "codex", Disabled: true},
		{Subject: "authsub_new", Name: "new", Provider: "codex"},
	}, 7, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(board.Days) != 7 || board.Days[6] != now.Format("2006-01-02") || board.TrackedSince != weekStart.Format("2006-01-02") {
		t.Fatalf("days = %v, tracked since %q", board.Days, board.TrackedSince)
	}
	// The switched-off account used nothing, so it is left out; the new one is
	// there and simply has nothing to show yet.
	if len(board.Accounts) != 2 || board.Accounts[1].Name != "new" || len(board.Accounts[1].Windows) != 0 || len(board.Accounts[1].Daily.Cost) != 7 {
		t.Fatalf("accounts = %+v", board.Accounts)
	}
	account := board.Accounts[0]
	usedOn := -1
	for i, day := range board.Days {
		if day == now.Add(-26*time.Hour).Format("2006-01-02") {
			usedOn = i
		}
	}
	if d := account.Daily; d.Requests[usedOn] != 2 || d.Failures[usedOn] != 1 || d.Tokens[usedOn] != 700 || d.Cost[usedOn] != 5 {
		t.Fatalf("daily = %+v, want both requests on %s", d, board.Days[usedOn])
	}

	if len(account.Windows) != 3 || account.Windows[0].Key != "seven_day" || account.Windows[2].Key != "five_hour" {
		t.Fatalf("windows = %+v, want the week first, the five hours last and no balance", account.Windows)
	}
	weekly := boardWindow(t, account, "seven_day")
	if len(weekly.Periods) != 1 {
		t.Fatalf("periods = %+v, want the running one", weekly.Periods)
	}
	running := weekly.Periods[0]
	if !running.StartedAt.Equal(weekStart) || running.EndedAt != nil || running.Early || running.UsedPercent == nil || *running.UsedPercent != 35 {
		t.Fatalf("running period = %+v, want 35%% used since %v", running, weekStart)
	}
	if first := weekStart.Format("2006-01-02"); running.UsedByDay[first] != 10 || running.UsedByDay[now.Add(-time.Minute).Format("2006-01-02")] != 25 {
		t.Fatalf("running period by day = %v, want 10 on the first and 25 today", running.UsedByDay)
	}
	// Nothing was counted under the period itself, so its cost comes from the hours.
	if running.Usage == nil || running.Usage.Requests != 2 || running.Usage.Cost != 5 {
		t.Fatalf("running period usage = %+v, want both tenants' requests", running.Usage)
	}
	opus := boardWindow(t, account, "seven_day_opus").Periods[0]
	if opus.Usage == nil || opus.Usage.Requests != 1 || opus.Usage.Cost != 3 {
		t.Fatalf("Opus period usage = %+v, want the Opus request alone", opus.Usage)
	}
	var sum float64
	for _, share := range weekly.Used {
		if share != nil {
			sum += *share
		}
	}
	if len(weekly.Used) != 7 || sum != 35 {
		t.Fatalf("daily shares = %v, want them to add up to the period's 35", weekly.Used)
	}
	if five := boardWindow(t, account, "five_hour"); len(five.Periods) != 0 || five.Periods == nil {
		t.Fatalf("five hours = %+v, want an empty list: nothing was recorded", five)
	}
}

func TestBuildUsageBoardWithoutAccounts(t *testing.T) {
	board, err := BuildUsageBoard(nil, 14, time.Now())
	if err != nil || len(board.Days) != 14 || board.Accounts == nil || len(board.Accounts) != 0 {
		t.Fatalf("board = %+v (%v), want fourteen days and no accounts", board, err)
	}
}
