package postgres

// ownerRatesSQL lets a portal user bill their own API keys at rates of their
// own: what the holder of such a key sees, and what its own limits are spent in.
// The account keeps being billed as before (billing_rate_migrations.go).
//
// The rate of a key has a table of its own for the reason its template has
// (portalKeyTemplatesSQL). end_user_id says whose rate it is: a key handed to
// another account does not take it along.
const ownerRatesSQL = `
CREATE TABLE IF NOT EXISTS portal_key_rates (
  key_id      TEXT PRIMARY KEY,
  end_user_id UUID NOT NULL REFERENCES end_users(id) ON DELETE CASCADE,
  pricing     TEXT NOT NULL
);
ALTER TABLE portal_key_templates ADD COLUMN IF NOT EXISTS pricing TEXT NOT NULL DEFAULT '{}';
`

// ownerBilledUsageSQL records it. request_logs.owner_rate is NULL where the key
// had no rate of its own, and usage_rollup_buckets.owner_delta sums
// cost*(owner_rate-billing_rate): existing rows, and the ones a node of the
// previous build writes during a rolling deploy, read as billed like the account.
const ownerBilledUsageSQL = `
ALTER TABLE request_logs ADD COLUMN IF NOT EXISTS owner_rate DOUBLE PRECISION;
ALTER TABLE usage_rollup_buckets ADD COLUMN IF NOT EXISTS owner_delta DOUBLE PRECISION NOT NULL DEFAULT 0;
`
