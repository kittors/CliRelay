package usage

import (
	"database/sql"
	"fmt"
	"time"
)

// AIAccountQuotaRefill is one account's allowance going back up between two
// consecutive readings of the same window.
type AIAccountQuotaRefill struct {
	AuthSubjectID string
	QuotaKey      string
	// At is the reading that first showed it. Readings are minutes apart, so the
	// refill itself happened a little before.
	At time.Time
	// DueAt is the reset time the previous reading gave: when the allowance was
	// going to come back anyway.
	DueAt time.Time
}

// refillMinShift is how much later the reset time has to be after a refill. A
// new period starts a whole window of its own; a percentage that merely wobbles
// between two readings keeps the reset time it had.
const refillMinShift = time.Hour

// QueryAIAccountQuotaRefills finds the refills of the named windows of the named
// accounts since a point in time, oldest first. It compares each reading with
// the one before it inside the database, so only the refills come back: the
// readings of a pool over a week are thousands of rows and the refills a handful.
//
// Readings are kept for eight days (see cleanupExpiredAIAccountSubjectQuotaPoints), and a
// refill right at since is missed when the reading before it is older than that.
func QueryAIAccountQuotaRefills(subjectIDs, quotaKeys []string, since time.Time) ([]AIAccountQuotaRefill, error) {
	db := getReadDB()
	ids := dedupeExactStrings(subjectIDs)
	keys := dedupeExactStrings(quotaKeys)
	if db == nil || len(ids) == 0 || len(keys) == 0 {
		return nil, nil
	}
	var out []AIAccountQuotaRefill
	for start := 0; start < len(ids); start += quotaReadingsChunk {
		refills, err := queryQuotaRefillsChunk(db, ids[start:min(start+quotaReadingsChunk, len(ids))], keys, since)
		if err != nil {
			return nil, err
		}
		out = append(out, refills...)
	}
	return out, nil
}

func queryQuotaRefillsChunk(db *sql.DB, ids, keys []string, since time.Time) ([]AIAccountQuotaRefill, error) {
	args := make([]any, 0, len(ids)+len(keys)+1)
	for _, id := range ids {
		args = append(args, id)
	}
	for _, key := range keys {
		args = append(args, key)
	}
	args = append(args, since.UTC().Format(time.RFC3339Nano))
	rows, err := db.Query(`
		SELECT auth_subject_id, quota_key, recorded_at, reset_at, previous_reset
		FROM (
			SELECT auth_subject_id, quota_key, recorded_at, reset_at, percent,
			       LAG(percent) OVER w AS previous_percent,
			       LAG(reset_at) OVER w AS previous_reset
			FROM ai_account_subject_quota_points
			WHERE auth_subject_id IN (`+placeholders(len(ids))+`)
			  AND quota_key IN (`+placeholders(len(keys))+`)
			  AND recorded_at >= ?
			  AND percent IS NOT NULL
			  AND reset_at IS NOT NULL
			WINDOW w AS (PARTITION BY auth_subject_id, quota_key ORDER BY recorded_at)
		) readings
		WHERE percent > previous_percent
		ORDER BY recorded_at ASC
	`, args...)
	if err != nil {
		return nil, fmt.Errorf("usage: shared quota refills: %w", err)
	}
	defer rows.Close()

	var out []AIAccountQuotaRefill
	for rows.Next() {
		var refill AIAccountQuotaRefill
		var at, reset, due storedTime
		if err := rows.Scan(&refill.AuthSubjectID, &refill.QuotaKey, &at, &reset, &due); err != nil {
			return nil, err
		}
		if !at.Valid || !reset.Valid || !due.Valid || reset.Time.Sub(due.Time) < refillMinShift {
			continue
		}
		refill.At, refill.DueAt = at.Time, due.Time
		out = append(out, refill)
	}
	return out, rows.Err()
}
