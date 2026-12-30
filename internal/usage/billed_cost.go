package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	log "github.com/sirupsen/logrus"
)

// Every request has two amounts. The cost is what it really cost at the
// catalog price: the console's statistics, the request logs and the AI accounts
// show that one. The billed amount is the cost times the rate of its key,
// account or template (quota.Pricing): the budgets are spent in it, and it is
// the only amount key holders and portal accounts see.
//
// request_logs keeps the rate a request was billed at, so a changed rate only
// affects the requests after it. A rollup bucket keeps the difference,
// Σ cost*(rate-1), next to its cost: buckets written before the column, or by a
// node of the previous build during a rolling deploy, read as billed at 1.
const (
	rollupCostSQL           = "cost_total"
	rollupBilledCostSQL     = "(cost_total + billed_delta)"
	requestLogCostSQL       = "cost"
	requestLogBilledCostSQL = "(cost * billing_rate)"
)

// rollupCostExpr is the per-bucket amount a query sums.
func rollupCostExpr(billed bool) string {
	if billed {
		return rollupBilledCostSQL
	}
	return rollupCostSQL
}

// costExpr is the per-row amount a request log query reads.
func (p LogQueryParams) costExpr() string {
	if p.Billed {
		return requestLogBilledCostSQL
	}
	return requestLogCostSQL
}

// billedDelta is what a request adds to billed_delta.
func billedDelta(cost, rate float64) float64 { return cost * (rate - 1) }

// billedAmount drops the residue floating point leaves when a bucket mixes
// requests billed at 0 with others: a spend is never below zero.
func billedAmount(v float64) float64 {
	if v < 0 {
		return 0
	}
	return v
}

// modelToBill is what a rate can be set for: the model's name, and what the
// tenant's catalog says it can do.
func modelToBill(tenantID, model string) quota.BilledModel {
	billed := quota.BilledModel{Name: model}
	if row, ok := resolveModelPricingRowForTenant(tenantID, model); ok {
		billed.Tags = quota.TagsOf(row.InputModalities, row.OutputModalities)
	}
	return billed
}

// billingClock puts a moment on the clock the time windows of a rate are read by:
// the one the days of every usage figure are.
func billingClock(at time.Time) time.Time {
	if at.IsZero() {
		at = time.Now()
	}
	return at.In(getUsageLocation())
}

// BillingUTCOffset is that clock's distance from UTC now, for a panel that shows
// the windows.
func BillingUTCOffset() time.Duration {
	_, seconds := billingClock(time.Time{}).Zone()
	return time.Duration(seconds) * time.Second
}

// BillingRateNow is the rate a model is billed at right now under pricing, and
// what it becomes next, nil if it does not change by itself.
func BillingRateNow(pricing quota.Pricing, tenantID, model string) (float64, *quota.RateChange) {
	billed, now := modelToBill(tenantID, model), billingClock(time.Time{})
	return pricing.RateAt(billed, now), pricing.NextChange(billed, now)
}

// lookupBillingRate reads the rate model is billed at for a key, at the moment
// of the request: a record retried later must not get the rate of that hour.
//
// Like lookupRequestLogKeyIdentity it surfaces connection failures, because a
// record retried later must not be billed at a rate made up during an outage.
// Anything else (an unexpected schema, say) bills at 1 rather than drop the log.
func lookupBillingRate(db *sql.DB, tenantID, apiKey, model string, at time.Time, timeout time.Duration) (float64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	pricing, err := lookupBillingPricing(ctx, db, apiKey)
	if err != nil {
		if isTransientDBError(err) {
			return 0, err
		}
		log.Warnf("usage: read billing rate, billing at 1: %v", err)
	}
	return pricing.RateAt(modelToBill(tenantID, model), billingClock(at)), nil
}

// BillingPricingForKey is what the holder of a key is billed, for the prices
// shown to them. A failed read shows catalog prices.
func BillingPricingForKey(apiKey string) quota.Pricing {
	db := getReadDB()
	if db == nil {
		return quota.Pricing{}
	}
	pricing, err := lookupBillingPricing(context.Background(), db, apiKey)
	if err != nil {
		log.Warnf("usage: read billing pricing: %v", err)
	}
	return pricing
}

// lookupBillingPricing merges the three places a rate is set: the key's own
// pricing, then its account's, then the template's (the account's template for
// an owned key, the key's own for a standalone one).
func lookupBillingPricing(ctx context.Context, db *sql.DB, apiKey string) (quota.Pricing, error) {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return quota.Pricing{}, nil
	}
	var own, account, profile string
	err := db.QueryRowContext(ctx, `
		SELECT k.pricing, COALESCE(u.pricing, '{}'), COALESCE(p.pricing, '{}')
		FROM api_keys k
		LEFT JOIN end_users u ON u.id = k.end_user_id
		LEFT JOIN api_key_permission_profiles p ON p.tenant_id = k.tenant_id
		  AND p.id = CASE WHEN u.id IS NULL THEN k.permission_profile_id ELSE u.permission_profile_id END
		WHERE k.key = ?`, key).Scan(&own, &account, &profile)
	if errors.Is(err, sql.ErrNoRows) {
		return quota.Pricing{}, nil
	}
	if err != nil {
		return quota.Pricing{}, err
	}
	return decodeStoredPricing(own).Over(decodeStoredPricing(account).Over(decodeStoredPricing(profile))), nil
}

func decodeStoredPricing(raw string) quota.Pricing {
	pricing, err := quota.DecodePricing(raw)
	if err != nil {
		log.Warnf("usage: unreadable pricing, billing at 1: %v", err)
		return quota.Pricing{}
	}
	return pricing
}

// migrateRequestLogBillingRateColumn and migrateUsageRollupBilledColumn add the
// billing columns to a SQLite store. On PostgreSQL they come from the runtime
// migration.
func migrateRequestLogBillingRateColumn(db *sql.DB) {
	addSQLiteColumns(db, "request_logs", []string{"billing_rate REAL NOT NULL DEFAULT 1"})
}

func migrateUsageRollupBilledColumn(db *sql.DB) {
	if metadataForUsageDB(db).driver == "postgres" {
		return
	}
	addSQLiteColumns(db, "usage_rollup_buckets", []string{"billed_delta REAL NOT NULL DEFAULT 0"})
}

// QueryRealSpendingByEndUsersForTenant and QueryRealSpendingByAPIKeyIDsForTenant
// return what the requests of accounts or keys really cost, today and overall,
// for the ones billed anything else at some point: the console shows it next to
// a budget's progress, which counts billed amounts.
func QueryRealSpendingByEndUsersForTenant(tenantID string, endUserIDs []string) (map[string]quota.RealSpending, error) {
	return queryRealSpending(tenantID, periodSubjectEndUser, endUserIDs)
}

func QueryRealSpendingByAPIKeyIDsForTenant(tenantID string, apiKeyIDs []string) (map[string]quota.RealSpending, error) {
	return queryRealSpending(tenantID, periodSubjectAPIKey, apiKeyIDs)
}

func queryRealSpending(tenantID string, subject periodSubject, ids []string) (map[string]quota.RealSpending, error) {
	out := make(map[string]quota.RealSpending)
	db := getReadDB()
	ids = dedupeExactStrings(ids)
	if db == nil || len(ids) == 0 {
		return out, nil
	}
	for start := 0; start < len(ids); start += subjectChunkSize {
		chunk := ids[start:min(start+subjectChunkSize, len(ids))]
		column := string(subject)
		args := []any{normalizeTenantID(tenantID), rollupBucketLifetime, rollupBucketDay, localDayKeyAt(time.Now())}
		for _, id := range chunk {
			args = append(args, id)
		}
		if err := collectRealSpending(db, out, `
			SELECT `+column+`,
				COALESCE(SUM(CASE WHEN bucket_kind = 'day' THEN cost_total ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN bucket_kind = 'lifetime' THEN cost_total ELSE 0 END), 0)
			FROM usage_rollup_buckets
			WHERE tenant_id = ? AND (bucket_kind = ? OR (bucket_kind = ? AND bucket_start = ?))
			  AND `+column+` IN (`+placeholders(len(chunk))+`)
			GROUP BY `+column+`
			HAVING SUM(ABS(billed_delta)) > 0`, args); err != nil {
			return nil, fmt.Errorf("usage: real spending by %s: %w", column, err)
		}
	}
	return out, nil
}

func collectRealSpending(db *sql.DB, out map[string]quota.RealSpending, query string, args []any) error {
	rows, err := db.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var spending quota.RealSpending
		if err := rows.Scan(&id, &spending.Day, &spending.Lifetime); err != nil {
			return err
		}
		out[strings.TrimSpace(id)] = spending
	}
	return rows.Err()
}
