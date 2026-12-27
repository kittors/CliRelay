package usage

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
)

const (
	quotaDaysSubject       = "authsub_days"
	quotaDaysLegacySubject = "authsub_days_legacy"
)

// quotaDaysStart is a Monday morning; a weekly period begins then.
var quotaDaysStart = time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)

const quotaDaysWeek = 7 * oneDay

type quotaReading struct {
	after time.Duration // since quotaDaysStart
	left  float64
	start time.Duration // of the period the upstream reports, since quotaDaysStart
}

func recordQuotaReadings(t *testing.T, readings ...quotaReading) {
	t.Helper()
	for _, reading := range readings {
		reset := quotaDaysStart.Add(reading.start + quotaDaysWeek)
		recordReading(t, quotaDaysSubject, "code_week", quotaDaysStart.Add(reading.after), reading.left, &reset)
	}
}

func quotaPeriodsAt(t *testing.T, now time.Duration) []AIAccountQuotaPeriod {
	t.Helper()
	at := quotaDaysStart.Add(now)
	periods, err := QueryAIAccountQuotaPeriods([]string{quotaDaysSubject, quotaDaysSubject, " "}, at.AddDate(0, 0, -90), at)
	if err != nil {
		t.Fatal(err)
	}
	return periods[quotaDaysSubject]
}

func wantPeriod(t *testing.T, got AIAccountQuotaPeriod, start time.Duration, ended time.Time, early bool, used float64, days map[string]float64) {
	t.Helper()
	if !got.StartedAt.Equal(quotaDaysStart.Add(start)) || !got.EndedAt.Equal(ended) || got.Early() != early {
		t.Fatalf("period runs %v to %v (early %v), want %v to %v (early %v)", got.StartedAt, got.EndedAt, got.Early(), quotaDaysStart.Add(start), ended, early)
	}
	if got.UsedPercent == nil || *got.UsedPercent != used {
		t.Fatalf("period used %v, want %v", got.UsedPercent, used)
	}
	if !maps.Equal(got.UsedByDay, days) {
		t.Fatalf("days = %v, want %v", got.UsedByDay, days)
	}
}

const oneDay = 24 * time.Hour

// Days are split by the lowest reading, so a percentage that wobbles up a point
// and a reading that arrives twice (two nodes, a replay) count once.
func checkQuotaPeriodSplitsIntoDays(t *testing.T) {
	readings := []quotaReading{
		{after: 5 * time.Minute, left: 95},
		{after: 12 * time.Hour, left: 80},
		{after: 13 * time.Hour, left: 81},
		{after: 14 * time.Hour, left: 80},
		{after: oneDay + 2*time.Hour, left: 60},
		{after: 3*oneDay + 2*time.Hour, left: 60},
	}
	recordQuotaReadings(t, readings...)
	recordQuotaReadings(t, readings[1], readings[4])

	periods := quotaPeriodsAt(t, 4*oneDay)
	if len(periods) != 1 {
		t.Fatalf("periods = %+v, want one", periods)
	}
	wantPeriod(t, periods[0], 0, time.Time{}, false, 40, map[string]float64{"2026-12-07": 20, "2026-12-08": 20, "2026-12-10": 0})

	// Once it is due it has ended, on time.
	wantPeriod(t, quotaPeriodsAt(t, 8*oneDay)[0], 0, quotaDaysStart.Add(quotaDaysWeek), false, 40, periods[0].UsedByDay)
}

// The upstream refilled the account four days in: two periods, and the day it
// happened on drew on both.
func checkQuotaPeriodEndedEarly(t *testing.T) {
	refill := 4*oneDay + 4*time.Hour
	recordQuotaReadings(t,
		quotaReading{after: time.Hour, left: 90},
		quotaReading{after: 3 * oneDay, left: 60},
		quotaReading{after: 4*oneDay + time.Hour, left: 50},
		quotaReading{after: refill + time.Minute, left: 100, start: refill},
		quotaReading{after: refill + 6*time.Hour, left: 97, start: refill},
	)
	periods := quotaPeriodsAt(t, 5*oneDay)
	if len(periods) != 2 {
		t.Fatalf("periods = %+v, want two", periods)
	}
	wantPeriod(t, periods[0], 0, quotaDaysStart.Add(refill), true, 50, map[string]float64{"2026-12-07": 10, "2026-12-10": 30, "2026-12-11": 10})
	wantPeriod(t, periods[1], refill, time.Time{}, false, 3, map[string]float64{"2026-12-11": 3})
}

// An account first seen in the middle of its week: the week's share is known,
// how it was spread over the days before is not.
func TestQuotaPeriodFirstSeenPartWay(t *testing.T) {
	initSharedSubjectTestDB(t)
	recordQuotaReadings(t, quotaReading{after: 2 * oneDay, left: 70}, quotaReading{after: 3 * oneDay, left: 65})
	wantPeriod(t, quotaPeriodsAt(t, 4*oneDay)[0], 0, time.Time{}, false, 35, map[string]float64{"2026-12-10": 5})
}

// An untouched window answers every probe with "a whole week from now". Those
// are not periods, but the days did use nothing.
func checkQuotaPeriodAfterIdleDays(t *testing.T) {
	for after := time.Duration(0); after < 2*oneDay; after += 6 * time.Hour {
		recordQuotaReadings(t, quotaReading{after: after, left: 100, start: after})
	}
	begun := 2*oneDay + time.Hour
	recordQuotaReadings(t, quotaReading{after: begun + 2*time.Hour, left: 98, start: begun})
	periods := quotaPeriodsAt(t, 3*oneDay)
	if len(periods) != 1 {
		t.Fatalf("periods = %+v, want only the one that began", periods)
	}
	wantPeriod(t, periods[0], begun, time.Time{}, false, 2, map[string]float64{"2026-12-07": 0, "2026-12-08": 0, "2026-12-09": 2})
}

// Days are the usage time zone's: half past midnight in Shanghai is still the
// day before in UTC.
func TestQuotaDaysAreLocalDays(t *testing.T) {
	CloseDB()
	if err := InitDB(filepath.Join(t.TempDir(), "usage.db"), config.RequestLogStorageConfig{}, time.FixedZone("CST", 8*3600)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(CloseDB)
	recordQuotaReadings(t, quotaReading{after: time.Hour, left: 90}, quotaReading{after: 8*time.Hour + 30*time.Minute, left: 85})
	wantPeriod(t, quotaPeriodsAt(t, oneDay)[0], 0, time.Time{}, false, 15, map[string]float64{"2026-12-07": 10, "2026-12-08": 5})
}

// What has no periods, or only repeats another window, leaves no history.
func TestQuotaDaysSkipWindowsWithoutHistory(t *testing.T) {
	initSharedSubjectTestDB(t)
	reset, left := quotaDaysStart.Add(quotaDaysWeek), 40.0
	if err := RecordAIAccountSubjectQuotaPoints(quotaDaysSubject, "antigravity", []QuotaSnapshotPoint{
		{RecordedAt: quotaDaysStart, QuotaKey: "antigravity:model_gemini-3-pro", Percent: &left, ResetAt: &reset, WindowSeconds: 604800},
		{RecordedAt: quotaDaysStart, QuotaKey: "balance", Percent: &left, ResetAt: &reset},
		{RecordedAt: quotaDaysStart, QuotaKey: "no_percent", ResetAt: &reset, WindowSeconds: 604800},
	}); err != nil {
		t.Fatal(err)
	}
	if rows := quotaDayRows(t); len(rows) != 0 {
		t.Fatalf("rows = %v, want none", rows)
	}
	if since, err := QuotaHistorySince(); err != nil || since != "" {
		t.Fatalf("history since %q (%v), want empty", since, err)
	}
}

func quotaDayRows(t *testing.T) []string {
	t.Helper()
	rows, err := getDB().Query(`SELECT auth_subject_id, quota_key, cycle_start_at, day, low_percent FROM ai_account_subject_quota_days WHERE auth_subject_id IN (?, ?)`, quotaDaysSubject, quotaDaysLegacySubject)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var subject, key, day string
		var start storedTime
		var low float64
		if err := rows.Scan(&subject, &key, &start, &day, &low); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprint(subject, " ", key, " ", start.Time.UTC().Format(time.RFC3339), " ", day, " ", low))
	}
	slices.Sort(out)
	return out
}

func execTestSQL(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := getDB().Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

// Replaying the kept readings gives the rows the live path wrote, and happens once.
func checkQuotaDaysBackfillMatchesLiveRecording(t *testing.T) {
	recordQuotaReadings(t,
		quotaReading{after: time.Hour, left: 100, start: time.Hour},
		quotaReading{after: 32 * time.Hour, left: 96, start: 30 * time.Hour},
		quotaReading{after: 2 * oneDay, left: 61, start: 30*time.Hour + 3*time.Second},
		quotaReading{after: 2*oneDay + time.Hour, left: 100, start: 2*oneDay + time.Hour},
		quotaReading{after: 3 * oneDay, left: 88, start: 2*oneDay + time.Hour},
	)
	live := quotaDayRows(t)
	if len(live) != 5 {
		t.Fatalf("live rows = %v, want five", live)
	}
	execTestSQL(t, `DELETE FROM ai_account_subject_quota_days`)
	execTestSQL(t, `DELETE FROM usage_projection_markers WHERE marker_key = ?`, aiAccountQuotaDaysMarker)
	if err := RunAIAccountQuotaDaysBackfillAtInit(); err != nil {
		t.Fatal(err)
	}
	if replayed := quotaDayRows(t); !slices.Equal(replayed, live) {
		t.Fatalf("replayed %v, want %v", replayed, live)
	}
	execTestSQL(t, `DELETE FROM ai_account_subject_quota_days WHERE auth_subject_id IN (?, ?)`, quotaDaysSubject, quotaDaysLegacySubject)
	if err := RunAIAccountQuotaDaysBackfillAtInit(); err != nil {
		t.Fatal(err)
	}
	if rows := quotaDayRows(t); len(rows) != 0 {
		t.Fatalf("a second start replayed the readings again: %v", rows)
	}
}

// Both halves of a split account watched the same week.
func checkMergeLegacySubjectMovesQuotaDays(t *testing.T) {
	reset := quotaDaysStart.Add(quotaDaysWeek)
	recordReading(t, quotaDaysLegacySubject, "code_week", quotaDaysStart.Add(time.Hour), 90, &reset)
	recordReading(t, quotaDaysLegacySubject, "code_week", quotaDaysStart.Add(oneDay), 70, &reset)
	recordReading(t, quotaDaysSubject, "code_week", quotaDaysStart.Add(oneDay+time.Hour), 75, &reset)
	recordReading(t, quotaDaysSubject, "code_week", quotaDaysStart.Add(2*oneDay), 60, &reset)
	tx, err := getDB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := mergeLegacySubjectQuotaDaysTx(tx, quotaDaysLegacySubject, quotaDaysSubject); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	start := quotaDaysStart.Format(time.RFC3339)
	want := []string{
		quotaDaysSubject + " code_week " + start + " 2026-12-07 90",
		quotaDaysSubject + " code_week " + start + " 2026-12-08 70",
		quotaDaysSubject + " code_week " + start + " 2026-12-09 60",
	}
	if rows := quotaDayRows(t); !slices.Equal(rows, want) {
		t.Fatalf("rows = %v, want %v", rows, want)
	}
}

func TestCleanupExpiredQuotaDays(t *testing.T) {
	initSharedSubjectTestDB(t)
	now := time.Now().UTC().Truncate(time.Second)
	for _, age := range []int{aiAccountQuotaDaysRetention + 2, 10} {
		at := now.AddDate(0, 0, -age)
		reset := at.Add(3 * oneDay)
		recordReading(t, fmt.Sprint("authsub_", age), "code_week", at, 50, &reset)
	}
	if err := cleanupExpiredAIAccountQuotaDays(getDB()); err != nil {
		t.Fatal(err)
	}
	since, err := QuotaHistorySince()
	if want := now.AddDate(0, 0, -10).Format(quotaDayLayout); err != nil || since != want {
		t.Fatalf("history since %q (%v), want %q", since, err, want)
	}
}
