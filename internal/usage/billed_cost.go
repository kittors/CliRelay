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
// A portal user can bill a key of their own at another rate, which counts from
// the cost as well. That is a third amount, for the key alone: its own limits are
// spent in it and whoever holds the key sees it, while the account is charged and
// shown the billed amount as before. A key without such a rate has the two equal.
//
// request_logs keeps the rate a request was billed at, so a changed rate only
// affects the requests after it. A rollup bucket keeps the difference,
// Σ cost*(rate-1), next to its cost: buckets written before the column, or by a
// node of the previous build during a rolling deploy, read as billed at 1.
// owner_rate and owner_delta, Σ cost*(owner_rate-rate), are the same for a key's
// own rate; without one they are NULL and 0.
const (
	rollupCostSQL           = "cost_total"
	rollupBilledCostSQL     = "(cost_total + billed_delta)"
	rollupKeyCostSQL        = "(cost_total + billed_delta + owner_delta)"
	requestLogCostSQL       = "cost"
	requestLogBilledCostSQL = "(cost * billing_rate)"
	requestLogKeyCostSQL    = "(cost * COALESCE(owner_rate, billing_rate))"
)

// chargedCostSQL is the per-bucket amount the budgets of an account or a key are
// spent in.
func (s periodSubject) chargedCostSQL() string {
	if s == periodSubjectAPIKey {
		return rollupKeyCostSQL
	}
	return rollupBilledCostSQL
}

// costExpr is the per-bucket amount a query sums. A billed query about an account
// reads what the account is charged, any other one what the key is.
func (f rollupFilter) costExpr() string {
	switch {
	case !f.Billed:
		return rollupCostSQL
	case strings.TrimSpace(f.EndUserID) != "":
		return periodSubjectEndUser.chargedCostSQL()
	default:
		return periodSubjectAPIKey.chargedCostSQL()
	}
}

// costExpr is the per-row amount a request log query reads, by the same rule.
func (p LogQueryParams) costExpr() string {
	switch {
	case !p.Billed:
		return requestLogCostSQL
	case strings.TrimSpace(p.EndUserID) != "":
		return requestLogBilledCostSQL
	default:
		return requestLogKeyCostSQL
	}
}

// billedDelta is what a request adds to billed_delta.
func billedDelta(cost, rate float64) float64 { return cost * (rate - 1) }

// ownerDelta is what it adds to owner_delta.
func ownerDelta(cost float64, rates billingRates) float64 {
	return cost * (rates.key() - rates.account)
}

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

// billingRates are the rates of one request: the account's, and the key's own
// where its owner set one.
type billingRates struct {
	account float64
	owner   *float64
}

// key is the rate the key's own limits and its holder's pages count.
func (r billingRates) key() float64 {
	if r.owner != nil {
		return *r.owner
	}
	return r.account
}

// lookupBillingRates reads the rates model is billed at for a key, at the moment
// of the request: a record retried later must not get the rate of that hour.
//
// Like lookupRequestLogKeyIdentity it surfaces connection failures, because a
// record retried later must not be billed at a rate made up during an outage.
// Anything else (an unexpected schema, say) bills at 1 rather than drop the log.
func lookupBillingRates(db *sql.DB, tenantID, apiKey, model string, at time.Time, timeout time.Duration) (billingRates, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	pricing, err := lookupBillingPricing(ctx, db, apiKey)
	if err != nil {
		if isTransientDBError(err) {
			return billingRates{}, err
		}
		log.Warnf("usage: read billing rate, billing at 1: %v", err)
	}
	billed, at := modelToBill(tenantID, model), billingClock(at)
	rates := billingRates{account: pricing.account.RateAt(billed, at)}
	if !pricing.owner.IsZero() {
		rate := pricing.owner.RateAt(billed, at)
		rates.owner = &rate
	}
	return rates, nil
}

// keyPricing is what the requests of a key are billed at: account to the account
// it belongs to, owner, if that account's user set one, to the key itself.
type keyPricing struct{ account, owner quota.Pricing }

func (p keyPricing) key() quota.Pricing {
	if p.owner.IsZero() {
		return p.account
	}
	return p.owner
}

// readBillingPricing is for figures shown to somebody: a failed read shows
// catalog prices.
func readBillingPricing(apiKey string) keyPricing {
	db := getReadDB()
	if db == nil {
		return keyPricing{}
	}
	pricing, err := lookupBillingPricing(context.Background(), db, apiKey)
	if err != nil {
		log.Warnf("usage: read billing pricing: %v", err)
	}
	return pricing
}

// BillingPricingForKey is what the holder of a key is billed, for the prices
// shown to them.
func BillingPricingForKey(apiKey string) quota.Pricing { return readBillingPricing(apiKey).key() }

// BillingPricingForKeyOwner is what the account of a key is billed for its
// requests, for the prices shown to the account's own user.
func BillingPricingForKeyOwner(apiKey string) quota.Pricing {
	return readBillingPricing(apiKey).account
}

// KeyAmountPerAccountDollar turns money left on the account of a key into what
// the holder of the key can still use of it by their own prices, going by the
// rates of all models right now. It is 0 where either side is billed nothing:
// there is no such amount then.
func KeyAmountPerAccountDollar(apiKey string) float64 {
	pricing := readBillingPricing(apiKey)
	if pricing.owner.IsZero() {
		return 1
	}
	now := billingClock(time.Time{})
	account, key := pricing.account.RateAt(quota.BilledModel{}, now), pricing.owner.RateAt(quota.BilledModel{}, now)
	if account <= 0 {
		return 0
	}
	return key / account
}

// lookupBillingPricing merges the three places the account's rate is set: the
// key's pricing, then its account's, then the template's (the account's template
// for an owned key, the key's own for a standalone one). The rate the user of the
// account set for the key stands apart from them.
func lookupBillingPricing(ctx context.Context, db *sql.DB, apiKey string) (keyPricing, error) {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return keyPricing{}, nil
	}
	var own, account, profile, owner string
	err := db.QueryRowContext(ctx, `
		SELECT k.pricing, COALESCE(u.pricing, '{}'), COALESCE(p.pricing, '{}'), COALESCE(r.pricing, '{}')
		FROM api_keys k
		LEFT JOIN end_users u ON u.id = k.end_user_id
		LEFT JOIN api_key_permission_profiles p ON p.tenant_id = k.tenant_id
		  AND p.id = CASE WHEN u.id IS NULL THEN k.permission_profile_id ELSE u.permission_profile_id END
		LEFT JOIN portal_key_rates r ON r.key_id = k.id AND r.end_user_id = u.id
		WHERE k.key = ?`, key).Scan(&own, &account, &profile, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return keyPricing{}, nil
	}
	if err != nil {
		return keyPricing{}, err
	}
	return keyPricing{
		account: decodeStoredPricing(own).Over(decodeStoredPricing(account).Over(decodeStoredPricing(profile))),
		owner:   decodeStoredPricing(owner),
	}, nil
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
	addSQLiteColumns(db, "request_logs", []string{"billing_rate REAL NOT NULL DEFAULT 1", "owner_rate REAL"})
}

func migrateUsageRollupBilledColumn(db *sql.DB) {
	if metadataForUsageDB(db).driver == "postgres" {
		return
	}
	addSQLiteColumns(db, "usage_rollup_buckets", []string{"billed_delta REAL NOT NULL DEFAULT 0", "owner_delta REAL NOT NULL DEFAULT 0"})
}

// QueryRealSpendingByEndUsersForTenant and QueryRealSpendingByAPIKeyIDsForTenant
// return what the requests of accounts or keys really cost, today and overall,
// for the ones billed anything else at some point: the console shows it next to
// a budget's progress, which counts billed amounts.
func QueryRealSpendingByEndUsersForTenant(tenantID string, endUserIDs []string) (map[string]quota.RealSpending, error) {
	return querySpendingWhere(tenantID, periodSubjectEndUser, endUserIDs, rollupCostSQL, "ABS(billed_delta)")
}

func QueryRealSpendingByAPIKeyIDsForTenant(tenantID string, apiKeyIDs []string) (map[string]quota.RealSpending, error) {
	return querySpendingWhere(tenantID, periodSubjectAPIKey, apiKeyIDs, rollupCostSQL, "ABS(billed_delta) + ABS(owner_delta)")
}

// QueryAccountSpendingByAPIKeyIDsForTenant returns what keys took from the budget
// of their account, for the ones whose own budget counts something else.
func QueryAccountSpendingByAPIKeyIDsForTenant(tenantID string, apiKeyIDs []string) (map[string]quota.RealSpending, error) {
	return querySpendingWhere(tenantID, periodSubjectAPIKey, apiKeyIDs, rollupBilledCostSQL, "ABS(owner_delta)")
}

// querySpendingWhere sums amount, today and overall, for the ones where
// difference is not 0 throughout.
func querySpendingWhere(tenantID string, subject periodSubject, ids []string, amount, difference string) (map[string]quota.RealSpending, error) {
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
				COALESCE(SUM(CASE WHEN bucket_kind = 'day' THEN `+amount+` ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN bucket_kind = 'lifetime' THEN `+amount+` ELSE 0 END), 0)
			FROM usage_rollup_buckets
			WHERE tenant_id = ? AND (bucket_kind = ? OR (bucket_kind = ? AND bucket_start = ?))
			  AND `+column+` IN (`+placeholders(len(chunk))+`)
			GROUP BY `+column+`
			HAVING SUM(`+difference+`) > 0`, args); err != nil {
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
