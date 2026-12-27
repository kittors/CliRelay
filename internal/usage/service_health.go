package usage

import "time"

// ServiceHealthRow is how one consumer's requests for one model went in one
// rollup bucket. It feeds the service status the portal shows
// (see package servicestatus), which needs to tell "the upstream is failing"
// from "one key keeps sending requests that cannot succeed".
type ServiceHealthRow struct {
	At    time.Time
	Model string
	// Consumer is the portal account, or the API key when it belongs to none.
	// It only ever separates consumers from each other; it is not shown.
	Consumer        string
	Success         int64
	Failed          int64
	FirstTokenSumMs int64
	FirstTokenCount int64
}

// ServiceHealthByMinute returns the per-minute outcomes of [from, to). Minute
// buckets are kept for 24 hours.
func ServiceHealthByMinute(tenantID string, from, to time.Time) ([]ServiceHealthRow, error) {
	return serviceHealthRows(tenantID, rollupBucketMinute, from, to)
}

// ServiceHealthByHour returns the per-hour outcomes of [from, to).
func ServiceHealthByHour(tenantID string, from, to time.Time) ([]ServiceHealthRow, error) {
	return serviceHealthRows(tenantID, rollupBucketHour, from, to)
}

func serviceHealthRows(tenantID, kind string, from, to time.Time) ([]ServiceHealthRow, error) {
	loc := getUsageLocation()
	rows, err := runMonitorRollup(monitorRollupQuery{
		filter: MonitorFilter{TenantID: tenantID}, kind: kind, from: from, to: to, loc: loc,
		groupCols: []string{"bucket_start", "model", "end_user_id", "api_key_id"},
	})
	if err != nil {
		return nil, err
	}
	out := make([]ServiceHealthRow, 0, len(rows))
	for _, row := range rows {
		at, ok := parseRollupKey(kind, row.dims[0], loc)
		if !ok {
			continue
		}
		consumer := "user:" + row.dims[2]
		if row.dims[2] == "" {
			consumer = "key:" + row.dims[3]
		}
		out = append(out, ServiceHealthRow{
			At: at, Model: row.dims[1], Consumer: consumer,
			Success: row.agg.Success, Failed: row.agg.Failed,
			FirstTokenSumMs: row.agg.FirstTokenSum, FirstTokenCount: row.agg.FirstTokenCount,
		})
	}
	return out, nil
}

// RequestsPerMinute returns how many requests each minute of [from, to) had.
// Minutes without any are absent.
func RequestsPerMinute(tenantID string, from, to time.Time) (map[time.Time]int64, error) {
	loc := getUsageLocation()
	rows, err := runMonitorRollup(monitorRollupQuery{
		filter: MonitorFilter{TenantID: tenantID}, kind: rollupBucketMinute, from: from, to: to, loc: loc,
		groupCols: []string{"bucket_start"},
	})
	if err != nil {
		return nil, err
	}
	out := make(map[time.Time]int64, len(rows))
	for _, row := range rows {
		if at, ok := parseRollupKey(rollupBucketMinute, row.dims[0], loc); ok {
			out[at.UTC()] += row.agg.Requests
		}
	}
	return out, nil
}

// NowInUsageZone is the current time on the clock the rollup buckets are cut by.
func NowInUsageZone() time.Time { return time.Now().In(getUsageLocation()) }
