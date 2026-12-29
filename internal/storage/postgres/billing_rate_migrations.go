package postgres

// billingPricingSQL adds the billing rate settings: what a request is billed
// relative to what it costs. They live in three places, the most specific one
// that names a request's model winning: the API key, its portal account and the
// permission template (quota.Pricing, JSON). '{}' configures nothing, which
// bills at 1, so existing rows need no backfill.
const billingPricingSQL = `
ALTER TABLE end_users ADD COLUMN IF NOT EXISTS pricing TEXT NOT NULL DEFAULT '{}';
ALTER TABLE api_keys ADD COLUMN IF NOT EXISTS pricing TEXT NOT NULL DEFAULT '{}';
ALTER TABLE api_key_permission_profiles ADD COLUMN IF NOT EXISTS pricing TEXT NOT NULL DEFAULT '{}';
`

// billedUsageSQL records what requests were billed. request_logs.billing_rate
// is the rate of one request, and usage_rollup_buckets.billed_delta sums
// cost*(rate-1), so a bucket billed cost_total + billed_delta while cost_total
// stays the real cost.
//
// Keeping the difference instead of the billed total means that existing
// buckets, and the ones a node of the previous build still writes during a
// rolling deploy, already read right without a backfill.
//
// Constant defaults only update the catalog on PostgreSQL 11 and later, so the
// locks are held for a moment, not for a rewrite; they are taken in the order a
// request log write takes them.
const billedUsageSQL = `
ALTER TABLE request_logs ADD COLUMN IF NOT EXISTS billing_rate DOUBLE PRECISION NOT NULL DEFAULT 1;
ALTER TABLE usage_rollup_buckets ADD COLUMN IF NOT EXISTS billed_delta DOUBLE PRECISION NOT NULL DEFAULT 0;
`
