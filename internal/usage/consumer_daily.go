package usage

import (
	"fmt"
	"strings"
)

// ConsumerDay is what one consumer sent through one AI account on one day.
type ConsumerDay struct {
	Day string
	// Consumer is the monitor center's selector: "eu:<user>" for a portal user,
	// "key:<key>" for a key nobody owns, "" when the request named neither.
	Consumer string
	// Subject is the AI account, "" for upstreams that are not accounts.
	Subject string
	UsageTotals
}

// ConsumerName is how a consumer is shown.
type ConsumerName struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Kind  string `json:"kind"`
	Hint  string `json:"hint,omitempty"`
}

// QueryConsumerDays returns a tenant's daily usage since a local day, split by
// consumer and by the AI account that served it.
func QueryConsumerDays(tenantID, fromDay string) ([]ConsumerDay, []ConsumerName, error) {
	db := getReadDB()
	if db == nil {
		return nil, nil, nil
	}
	rows, err := db.Query(`
		SELECT bucket_start, end_user_id, consumer_key, auth_subject_id,
		       SUM(request_count), SUM(failure_count), SUM(total_tokens), COALESCE(SUM(cost_total), 0)
		FROM (
			SELECT bucket_start, end_user_id, CASE WHEN end_user_id = '' THEN api_key_id ELSE '' END AS consumer_key,
			       auth_subject_id, request_count, failure_count, total_tokens, cost_total
			FROM usage_rollup_buckets
			WHERE tenant_id = ? AND bucket_kind = ? AND bucket_start >= ?
		) days
		GROUP BY bucket_start, end_user_id, consumer_key, auth_subject_id
		ORDER BY bucket_start, end_user_id, consumer_key, auth_subject_id
	`, tenantID, rollupBucketDay, fromDay)
	if err != nil {
		return nil, nil, fmt.Errorf("usage: consumer days: %w", err)
	}
	defer rows.Close()
	var days []ConsumerDay
	for rows.Next() {
		var day ConsumerDay
		var endUser, key string
		if err := rows.Scan(&day.Day, &endUser, &key, &day.Subject, &day.Requests, &day.Failures, &day.Tokens, &day.Cost); err != nil {
			return nil, nil, err
		}
		if endUser, key = strings.TrimSpace(endUser), strings.TrimSpace(key); endUser != "" || key != "" {
			day.Consumer = monitorConsumerKey(endUser, key)
		}
		day.Cost = roundCost(day.Cost)
		days = append(days, day)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	resolver := newMonitorConsumerNames(tenantID)
	seen := make(map[string]struct{})
	names := make([]ConsumerName, 0)
	for _, day := range days {
		if _, dup := seen[day.Consumer]; dup || day.Consumer == "" {
			continue
		}
		seen[day.Consumer] = struct{}{}
		name := resolver.resolve(day.Consumer)
		names = append(names, ConsumerName{Key: day.Consumer, Label: name.label, Kind: name.kind, Hint: name.hint})
	}
	return days, names, nil
}
