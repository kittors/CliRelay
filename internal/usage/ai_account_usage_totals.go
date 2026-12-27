package usage

import (
	"database/sql"
	"fmt"
	"math"
	"time"
)

// UsageTotals is what a set of requests came to.
type UsageTotals struct {
	Requests int64
	Failures int64
	Tokens   int64
	Cost     float64
}

// AIAccountUsageSpan asks what one account used between two moments.
type AIAccountUsageSpan struct {
	SubjectID  string
	Start, End time.Time
	// Covers limits the answer to the models it accepts; nil takes every request.
	Covers func(model string) bool
}

type usageSpanBucket struct {
	model      string
	start, end time.Time
	requests   float64
	failures   float64
	tokens     float64
	cost       float64
}

// QueryAIAccountUsageInSpans answers each span from the rollup buckets, in the
// order asked. Hour buckets go back a month and day buckets a year; the bucket
// a span starts or ends inside counts for the share of it that lies within, so
// a figure is exact to the hour for the last month and to the day before that.
func QueryAIAccountUsageInSpans(spans []AIAccountUsageSpan, now time.Time) ([]UsageTotals, error) {
	return queryAIAccountUsageInSpans(getReadDB(), spans, now, getUsageLocation())
}

func queryAIAccountUsageInSpans(db *sql.DB, spans []AIAccountUsageSpan, now time.Time, loc *time.Location) ([]UsageTotals, error) {
	out := make([]UsageTotals, len(spans))
	if db == nil || len(spans) == 0 {
		return out, nil
	}
	bySubject := make(map[string][]int)
	for i, span := range spans {
		if span.SubjectID != "" && span.Start.Before(span.End) {
			bySubject[span.SubjectID] = append(bySubject[span.SubjectID], i)
		}
	}
	for subject, asked := range bySubject {
		earliest := now
		for _, i := range asked {
			if spans[i].Start.Before(earliest) {
				earliest = spans[i].Start
			}
		}
		buckets, err := loadUsageSpanBuckets(db, subject, earliest, now, loc)
		if err != nil {
			return nil, err
		}
		for _, i := range asked {
			out[i] = sumUsageSpan(spans[i], buckets)
		}
	}
	return out, nil
}

func sumUsageSpan(span AIAccountUsageSpan, buckets []usageSpanBucket) UsageTotals {
	var requests, failures, tokens, cost float64
	for _, bucket := range buckets {
		start, end := bucket.start, bucket.end
		if start.Before(span.Start) {
			start = span.Start
		}
		if end.After(span.End) {
			end = span.End
		}
		if !start.Before(end) || (span.Covers != nil && !span.Covers(bucket.model)) {
			continue
		}
		share := float64(end.Sub(start)) / float64(bucket.end.Sub(bucket.start))
		requests += bucket.requests * share
		failures += bucket.failures * share
		tokens += bucket.tokens * share
		cost += bucket.cost * share
	}
	return UsageTotals{
		Requests: int64(math.Round(requests)), Failures: int64(math.Round(failures)),
		Tokens: int64(math.Round(tokens)), Cost: roundCost(cost),
	}
}

// loadUsageSpanBuckets reads day buckets up to the first full local day the hour
// buckets still cover, and hour buckets from there on.
func loadUsageSpanBuckets(db *sql.DB, subject string, from, now time.Time, loc *time.Location) ([]usageSpanBucket, error) {
	_, hoursFrom := localDayBucketRange(now.Add(-windowSpendHourHorizon), loc)
	firstHourDay := hoursFrom.In(loc).Format(windowSpendDayLayout)
	rows, err := db.Query(`
		SELECT bucket_kind, bucket_start, model, SUM(request_count), SUM(failure_count), SUM(total_tokens), COALESCE(SUM(cost_total), 0)
		FROM usage_rollup_buckets
		WHERE auth_subject_id = ? AND (
			(bucket_kind = ? AND bucket_start >= ? AND bucket_start < ?) OR
			(bucket_kind = ? AND bucket_start >= ?))
		GROUP BY bucket_kind, bucket_start, model
	`, subject,
		rollupBucketDay, from.In(loc).Format(windowSpendDayLayout), firstHourDay,
		rollupBucketHour, max(firstHourDay+"T00", from.In(loc).Format(windowSpendHourLayout)))
	if err != nil {
		return nil, fmt.Errorf("usage: account usage buckets: %w", err)
	}
	defer rows.Close()
	var out []usageSpanBucket
	for rows.Next() {
		var kind, key string
		var bucket usageSpanBucket
		if err := rows.Scan(&kind, &key, &bucket.model, &bucket.requests, &bucket.failures, &bucket.tokens, &bucket.cost); err != nil {
			return nil, err
		}
		layout, rangeOf := windowSpendDayLayout, localDayBucketRange
		if kind == rollupBucketHour {
			layout, rangeOf = windowSpendHourLayout, localHourBucketRange
		}
		at, err := time.ParseInLocation(layout, key, loc)
		if err != nil {
			continue
		}
		bucket.start, bucket.end = rangeOf(at, loc)
		// A bucket still filling holds requests only up to now.
		if bucket.end.After(now) {
			bucket.end = now
		}
		if bucket.start.Before(bucket.end) {
			out = append(out, bucket)
		}
	}
	return out, rows.Err()
}

// QueryAIAccountDailyTotals returns what each account used per local day since
// the given day, whoever sent the requests.
func QueryAIAccountDailyTotals(subjectIDs []string, fromDay string) (map[string]map[string]UsageTotals, error) {
	out := make(map[string]map[string]UsageTotals)
	err := scanAIAccountUsageBuckets(subjectIDs, "day", fromDay, func(subject, start string, totals UsageTotals) {
		if out[subject] == nil {
			out[subject] = make(map[string]UsageTotals)
		}
		out[subject][start] = totals
	})
	return out, err
}

// AIAccountCycleTotals is what an account used in one period of its main
// window, as the requests were counted when they came in.
type AIAccountCycleTotals struct {
	StartedAt time.Time
	UsageTotals
}

// QueryAIAccountCycleTotals returns the periods that started since the given
// moment, oldest first.
func QueryAIAccountCycleTotals(subjectIDs []string, since time.Time) (map[string][]AIAccountCycleTotals, error) {
	out := make(map[string][]AIAccountCycleTotals)
	err := scanAIAccountUsageBuckets(subjectIDs, "cycle", formatAIAccountSubjectCycleBucketStart(since), func(subject, start string, totals UsageTotals) {
		if at, ok := parseStoredTimeString(start); ok {
			out[subject] = append(out[subject], AIAccountCycleTotals{StartedAt: at, UsageTotals: totals})
		}
	})
	return out, err
}

func scanAIAccountUsageBuckets(subjectIDs []string, kind, from string, add func(subject, start string, totals UsageTotals)) error {
	db := getReadDB()
	ids := dedupeExactStrings(subjectIDs)
	if db == nil {
		return nil
	}
	for start := 0; start < len(ids); start += quotaReadingsChunk {
		chunk := ids[start:min(start+quotaReadingsChunk, len(ids))]
		args := []any{kind, from}
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := db.Query(`
			SELECT auth_subject_id, bucket_start, request_count, failure_count, total_tokens, cost_total
			FROM ai_account_subject_usage_buckets
			WHERE bucket_kind = ? AND bucket_start >= ? AND auth_subject_id IN (`+placeholders(len(chunk))+`)
			ORDER BY auth_subject_id, bucket_start
		`, args...)
		if err != nil {
			return fmt.Errorf("usage: account %s totals: %w", kind, err)
		}
		for rows.Next() {
			var subject, bucketStart string
			var totals UsageTotals
			if err := rows.Scan(&subject, &bucketStart, &totals.Requests, &totals.Failures, &totals.Tokens, &totals.Cost); err != nil {
				rows.Close()
				return err
			}
			totals.Cost = roundCost(totals.Cost)
			add(subject, bucketStart, totals)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

// AttachCycleTotals pairs the periods of an account's main window with what was
// counted in them, and puts the periods from before the quota history in front:
// those have totals but no share. The result lines up with the totals returned.
func AttachCycleTotals(quotaKey string, periods []AIAccountQuotaPeriod, cycles []AIAccountCycleTotals, now time.Time) ([]AIAccountQuotaPeriod, map[int64]UsageTotals) {
	totals := make(map[int64]UsageTotals, len(cycles))
	var earlier []AIAccountQuotaPeriod
	for _, cycle := range cycles {
		matched := false
		for i := range periods {
			if sameAIAccountSubjectCycle(cycle.StartedAt, periods[i].StartedAt, periods[i].WindowSeconds) {
				sum := totals[periods[i].StartedAt.UnixNano()]
				sum.Requests += cycle.Requests
				sum.Failures += cycle.Failures
				sum.Tokens += cycle.Tokens
				sum.Cost = roundCost(sum.Cost + cycle.Cost)
				totals[periods[i].StartedAt.UnixNano()] = sum
				matched = true
				break
			}
		}
		if !matched && (len(periods) == 0 || cycle.StartedAt.Before(periods[0].StartedAt)) {
			earlier = append(earlier, AIAccountQuotaPeriod{
				QuotaKey: quotaKey, StartedAt: cycle.StartedAt, WindowSeconds: aiAccountSubjectWeeklyWindowSeconds,
				DueAt: cycle.StartedAt.Add(7 * 24 * time.Hour),
			})
			totals[cycle.StartedAt.UnixNano()] = cycle.UsageTotals
		}
	}
	if len(earlier) > 0 {
		all := append(earlier, periods...)
		closeQuotaPeriods(all[:len(earlier)], now)
		if len(periods) > 0 {
			last := &all[len(earlier)-1]
			last.EndedAt = last.DueAt
			if periods[0].StartedAt.Before(last.DueAt) {
				last.EndedAt = periods[0].StartedAt
			}
		}
		periods = all
	}
	return periods, totals
}

func roundCost(value float64) float64 { return math.Round(value*1e6) / 1e6 }
