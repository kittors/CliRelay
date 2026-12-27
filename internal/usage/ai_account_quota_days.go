package usage

import (
	"database/sql"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// How much of its quota an account used, per reset period and per day.
//
// The upstream only ever says what is left right now. The readings of that are
// kept for eight days and the cycle row only knows the running period, so
// neither can say what last month's weeks came to. ai_account_subject_quota_days
// keeps the one number that can: the lowest share left that was seen on a day,
// for each period of each window.
//
// Everything else is read off those lows. A period used 100 minus its last low;
// a day used the low of the day before minus its own. Storing lows instead of
// amounts is what makes the table safe to write from anywhere: two nodes that
// see the same reading, a replay of old readings, or a percentage that wobbles
// up a point and back all leave the same row behind, where a running sum would
// count them twice.

const (
	aiAccountQuotaDaysMarker    = "ai_account_quota_days_v1"
	aiAccountQuotaDaysRetention = 400
	quotaDayLayout              = "2006-01-02"
)

const aiAccountQuotaDaysSQLiteDDL = `
CREATE TABLE IF NOT EXISTS ai_account_subject_quota_days (
  auth_subject_id TEXT NOT NULL,
  quota_key TEXT NOT NULL,
  cycle_start_at DATETIME NOT NULL,
  day TEXT NOT NULL,
  reset_at DATETIME NOT NULL,
  window_seconds INTEGER NOT NULL,
  low_percent REAL NOT NULL,
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (auth_subject_id, quota_key, cycle_start_at, day)
)`

// tracksQuotaHistory leaves out what has no periods (a balance, a top-up) and
// Antigravity's per-model rows: two dozen of them repeat the family's window.
func tracksQuotaHistory(quotaKey string, windowSeconds int64) bool {
	return windowSeconds > 0 && !strings.HasPrefix(quotaKey, "antigravity:model_")
}

// recordAIAccountQuotaDayTx notes what one reading says about the day it was
// taken. The cycle must be the anchored one: its start names the period.
func recordAIAccountQuotaDayTx(tx *sql.Tx, cycle AIAccountSubjectQuotaCycle, percent *float64, recordedAt time.Time, loc *time.Location) error {
	if percent == nil || !tracksQuotaHistory(cycle.QuotaKey, cycle.WindowSeconds) {
		return nil
	}
	if loc == nil {
		loc = time.Local
	}
	// The WHERE keeps an unchanged row untouched, which is what most readings
	// find: they arrive every few minutes and the percentage moves in steps.
	_, err := tx.Exec(`
		INSERT INTO ai_account_subject_quota_days
			(auth_subject_id, quota_key, cycle_start_at, day, reset_at, window_seconds, low_percent, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(auth_subject_id, quota_key, cycle_start_at, day) DO UPDATE SET
			low_percent = excluded.low_percent,
			reset_at = excluded.reset_at,
			updated_at = excluded.updated_at
		WHERE excluded.low_percent < ai_account_subject_quota_days.low_percent
	`, cycle.AuthSubjectID, cycle.QuotaKey, cycle.CycleStartAt.UTC().Format(time.RFC3339Nano),
		recordedAt.In(loc).Format(quotaDayLayout), cycle.ResetAt.UTC().Format(time.RFC3339Nano),
		cycle.WindowSeconds, *percent, recordedAt.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("usage: record quota day: %w", err)
	}
	return nil
}

// mergeLegacySubjectQuotaDaysTx moves the history of an account's older subject
// id over. Both halves watched the same upstream window, so where they hold the
// same day the lower reading is the later one.
func mergeLegacySubjectQuotaDaysTx(tx *sql.Tx, legacyID, subjectID string) error {
	if _, err := tx.Exec(`
		INSERT INTO ai_account_subject_quota_days
			(auth_subject_id, quota_key, cycle_start_at, day, reset_at, window_seconds, low_percent, updated_at)
		SELECT ?, quota_key, cycle_start_at, day, reset_at, window_seconds, low_percent, updated_at
		FROM ai_account_subject_quota_days WHERE auth_subject_id = ?
		ON CONFLICT(auth_subject_id, quota_key, cycle_start_at, day) DO UPDATE SET
			low_percent = excluded.low_percent, updated_at = excluded.updated_at
		WHERE excluded.low_percent < ai_account_subject_quota_days.low_percent
	`, subjectID, legacyID); err != nil {
		return fmt.Errorf("usage: move quota days: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM ai_account_subject_quota_days WHERE auth_subject_id = ?`, legacyID); err != nil {
		return fmt.Errorf("usage: drop legacy quota days: %w", err)
	}
	return nil
}

func cleanupExpiredAIAccountQuotaDays(db *sql.DB) error {
	if db == nil {
		return nil
	}
	cutoff := time.Now().In(getUsageLocation()).AddDate(0, 0, -aiAccountQuotaDaysRetention).Format(quotaDayLayout)
	_, err := db.Exec(`DELETE FROM ai_account_subject_quota_days WHERE day < ?`, cutoff)
	return err
}

// RunAIAccountQuotaDaysBackfillAtInit replays the readings that are still there
// so the history starts eight days back instead of empty. It runs once; live
// readings arriving meanwhile write the same rows.
func RunAIAccountQuotaDaysBackfillAtInit() error {
	usageWriteLease.RLock()
	defer usageWriteLease.RUnlock()
	return backfillAIAccountQuotaDays(getDB(), getUsageLocation())
}

func backfillAIAccountQuotaDays(db *sql.DB, loc *time.Location) error {
	if db == nil {
		return nil
	}
	ensureUsageProjectionMarkerTable(db)
	if projectionMarkerValue(db, aiAccountQuotaDaysMarker) == rollupMarkerDone {
		return nil
	}
	readings, err := loadAllQuotaReadings(db)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("usage: begin quota days backfill: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, low := range lowestReadingPerDay(readings, loc) {
		if err := recordAIAccountQuotaDayTx(tx, low.cycle, &low.percent, low.cycle.LastVerifiedAt, loc); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("usage: commit quota days backfill: %w", err)
	}
	return setProjectionMarker(db, aiAccountQuotaDaysMarker, rollupMarkerDone)
}

// lowestReadingPerDay anchors the readings the way recording them did and keeps
// one per row to write: thousands of readings are a hundred days, and this runs
// while the service starts.
func lowestReadingPerDay(readings []storedQuotaReading, loc *time.Location) []storedQuotaReading {
	type rowKey struct {
		subject, quota, day string
		start               int64
	}
	var out []storedQuotaReading
	at := make(map[rowKey]int)
	var anchor AIAccountSubjectQuotaCycle
	var previous *float64
	for _, reading := range readings {
		if reading.cycle.AuthSubjectID != anchor.AuthSubjectID || reading.cycle.QuotaKey != anchor.QuotaKey {
			anchor, previous = AIAccountSubjectQuotaCycle{}, nil
		}
		percent := reading.percent
		anchor = followAIAccountSubjectQuotaAnchor(reading.cycle, anchor, newAIAccountSubjectQuotaObservation(previous, &percent))
		previous = &percent
		reading.cycle = anchor
		key := rowKey{anchor.AuthSubjectID, anchor.QuotaKey, anchor.LastVerifiedAt.In(loc).Format(quotaDayLayout), anchor.CycleStartAt.UnixNano()}
		if i, seen := at[key]; !seen {
			at[key] = len(out)
			out = append(out, reading)
		} else if percent < out[i].percent {
			out[i] = reading
		}
	}
	return out
}

type storedQuotaReading struct {
	cycle   AIAccountSubjectQuotaCycle
	percent float64
}

func loadAllQuotaReadings(db *sql.DB) ([]storedQuotaReading, error) {
	rows, err := db.Query(`
		SELECT auth_subject_id, quota_key, percent, reset_at, window_seconds, recorded_at
		FROM ai_account_subject_quota_points
		WHERE percent IS NOT NULL AND reset_at IS NOT NULL AND window_seconds > 0
		ORDER BY auth_subject_id, quota_key, recorded_at
	`)
	if err != nil {
		return nil, fmt.Errorf("usage: load quota readings: %w", err)
	}
	defer rows.Close()
	var out []storedQuotaReading
	for rows.Next() {
		var reading storedQuotaReading
		var reset, recorded storedTime
		cycle := &reading.cycle
		if err := rows.Scan(&cycle.AuthSubjectID, &cycle.QuotaKey, &reading.percent, &reset, &cycle.WindowSeconds, &recorded); err != nil {
			return nil, err
		}
		if !reset.Valid || !recorded.Valid || !tracksQuotaHistory(cycle.QuotaKey, cycle.WindowSeconds) {
			continue
		}
		cycle.ResetAt, cycle.LastVerifiedAt = reset.Time, recorded.Time
		cycle.CycleStartAt = reset.Time.Add(-time.Duration(cycle.WindowSeconds) * time.Second)
		out = append(out, reading)
	}
	return out, rows.Err()
}

// AIAccountQuotaPeriod is one reset period of one window of an account.
type AIAccountQuotaPeriod struct {
	QuotaKey      string
	StartedAt     time.Time
	WindowSeconds int64
	// DueAt is when the period was going to renew. EndedAt is when it did, and
	// is zero while the period runs; earlier than DueAt means the upstream
	// refilled the account ahead of schedule.
	DueAt   time.Time
	EndedAt time.Time
	// UsedPercent is the share of the allowance the period had used when it was
	// last seen. Nil for periods older than the history.
	UsedPercent *float64
	// UsedByDay splits that by local day, with the idle days that led up to the
	// period at zero. A day the account was already part-way
	// through its period when it was first seen has no entry: how much of it
	// belongs to the days before is not known.
	UsedByDay map[string]float64
}

// Early reports whether the period ended before it was due.
func (p AIAccountQuotaPeriod) Early() bool {
	return !p.EndedAt.IsZero() && p.DueAt.Sub(p.EndedAt) >= refillMinShift
}

// TracksQuotaHistory reports whether periods are kept for a window.
func TracksQuotaHistory(window QuotaWindowDTO) bool {
	return tracksQuotaHistory(window.QuotaKey, window.WindowSeconds)
}

// QuotaHistorySince is the first day the quota history has, "" while it is empty.
func QuotaHistorySince() (string, error) {
	db := getReadDB()
	if db == nil {
		return "", nil
	}
	var day sql.NullString
	if err := db.QueryRow(`SELECT MIN(day) FROM ai_account_subject_quota_days`).Scan(&day); err != nil {
		return "", fmt.Errorf("usage: quota history start: %w", err)
	}
	return day.String, nil
}

type quotaDayRow struct {
	start, reset time.Time
	window       int64
	day          string
	low          float64
}

// QueryAIAccountQuotaPeriods returns the periods of the named accounts that ran
// at any time since the given moment, per account, oldest first.
func QueryAIAccountQuotaPeriods(subjectIDs []string, since, now time.Time) (map[string][]AIAccountQuotaPeriod, error) {
	db := getReadDB()
	ids := dedupeExactStrings(subjectIDs)
	out := make(map[string][]AIAccountQuotaPeriod, len(ids))
	if db == nil || len(ids) == 0 {
		return out, nil
	}
	loc := getUsageLocation()
	for start := 0; start < len(ids); start += quotaReadingsChunk {
		chunk := ids[start:min(start+quotaReadingsChunk, len(ids))]
		args := make([]any, 0, len(chunk)+1)
		for _, id := range chunk {
			args = append(args, id)
		}
		args = append(args, since.UTC().Format(time.RFC3339Nano))
		rows, err := db.Query(`
			SELECT auth_subject_id, quota_key, cycle_start_at, reset_at, window_seconds, day, low_percent
			FROM ai_account_subject_quota_days
			WHERE auth_subject_id IN (`+placeholders(len(chunk))+`) AND reset_at >= ?
			ORDER BY auth_subject_id, quota_key, cycle_start_at, day
		`, args...)
		if err != nil {
			return nil, fmt.Errorf("usage: quota periods: %w", err)
		}
		var subject, key string
		var group []quotaDayRow
		flush := func() {
			out[subject] = append(out[subject], foldQuotaDays(key, group, now, loc)...)
			group = nil
		}
		for rows.Next() {
			var nextSubject, nextKey string
			var row quotaDayRow
			var cycleStart, reset storedTime
			if err := rows.Scan(&nextSubject, &nextKey, &cycleStart, &reset, &row.window, &row.day, &row.low); err != nil {
				rows.Close()
				return nil, err
			}
			if len(group) > 0 && (nextSubject != subject || nextKey != key) {
				flush()
			}
			subject, key = nextSubject, nextKey
			row.start, row.reset = cycleStart.Time, reset.Time
			group = append(group, row)
		}
		if len(group) > 0 {
			flush()
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// foldQuotaDays turns one window's rows, ordered by period and day, into periods.
//
// Rows whose starts lie within the drift tolerance describe one period: the
// replayed readings and the live ones may have anchored it a few seconds apart.
func foldQuotaDays(quotaKey string, rows []quotaDayRow, now time.Time, loc *time.Location) []AIAccountQuotaPeriod {
	var out []AIAccountQuotaPeriod
	for i := 0; i < len(rows); {
		first := rows[i]
		lows := make(map[string]float64)
		for ; i < len(rows) && sameAIAccountSubjectCycle(first.start, rows[i].start, first.window); i++ {
			if low, seen := lows[rows[i].day]; !seen || rows[i].low < low {
				lows[rows[i].day] = rows[i].low
			}
		}
		period := AIAccountQuotaPeriod{
			QuotaKey: quotaKey, StartedAt: first.start, DueAt: first.reset, WindowSeconds: first.window,
			UsedByDay: make(map[string]float64, len(lows)),
		}
		days := make([]string, 0, len(lows))
		for day := range lows {
			days = append(days, day)
		}
		slices.Sort(days)
		left := 100.0
		for n, day := range days {
			if n > 0 || day <= first.start.In(loc).Format(quotaDayLayout) {
				period.UsedByDay[day] = roundQuotaShare(max(0, left-lows[day]))
			}
			left = min(left, lows[day])
		}
		used := roundQuotaShare(100 - left)
		period.UsedPercent = &used
		out = append(out, period)
	}
	closeQuotaPeriods(out, now)
	return dropIdlePlaceholders(out)
}

// dropIdlePlaceholders removes the periods that never began. A window nobody has
// touched is answered as "full, renewing one window from now", and its period
// starts for real with the first request; what was noted before that is not a
// period that ended early. The days it was noted on are known to have used
// nothing, so the period that follows keeps them.
func dropIdlePlaceholders(periods []AIAccountQuotaPeriod) []AIAccountQuotaPeriod {
	out := periods[:0]
	var idle []string
	for _, period := range periods {
		if *period.UsedPercent == 0 && period.Early() {
			for day := range period.UsedByDay {
				idle = append(idle, day)
			}
			continue
		}
		for _, day := range idle {
			if _, known := period.UsedByDay[day]; !known {
				period.UsedByDay[day] = 0
			}
		}
		idle = nil
		out = append(out, period)
	}
	return out
}

// closeQuotaPeriods sets when each period, oldest first, ended: with the start
// of the next one, or when it was due.
func closeQuotaPeriods(periods []AIAccountQuotaPeriod, now time.Time) {
	for i := range periods {
		period := &periods[i]
		switch {
		case i+1 < len(periods) && periods[i+1].StartedAt.Before(period.DueAt):
			period.EndedAt = periods[i+1].StartedAt
		case i+1 < len(periods) || !period.DueAt.After(now):
			period.EndedAt = period.DueAt
		}
	}
}

func roundQuotaShare(value float64) float64 { return math.Round(value*100) / 100 }
