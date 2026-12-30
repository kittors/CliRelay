package postgres

// quotaBonusSQL gives accounts and keys a place of their own for the requests
// and tokens added to their lifetime limits: packs bought, amounts given by an
// administrator (quota.Bonus). They used to be written into the limits
// themselves, which a permission template replaces, so whoever was bound to one
// paid for nothing. Zero adds nothing, so existing rows need no backfill.
//
// Constant defaults only update the catalog on PostgreSQL 11 and later.
const quotaBonusSQL = `
ALTER TABLE end_users ADD COLUMN IF NOT EXISTS bonus_requests BIGINT NOT NULL DEFAULT 0;
ALTER TABLE end_users ADD COLUMN IF NOT EXISTS bonus_tokens BIGINT NOT NULL DEFAULT 0;
ALTER TABLE api_keys ADD COLUMN IF NOT EXISTS bonus_requests BIGINT NOT NULL DEFAULT 0;
ALTER TABLE api_keys ADD COLUMN IF NOT EXISTS bonus_tokens BIGINT NOT NULL DEFAULT 0;
`
