package postgres

// signupSQL adds self-service sign-up to the portal: the mail channel a tenant
// sends its codes through, codes waiting to be confirmed, invite codes, and one
// row per account that was opened this way.
//
// Existing accounts keep an empty email: an administrator created them and
// nobody confirmed an address. The partial index leaves all of them out.
//
// signup_records keeps no foreign key to end_users or to the invite code. It is
// the record of what was given away, and the unique index on it is what stops
// one mailbox from cashing a code in twice, also after its account is deleted.
const signupSQL = `
ALTER TABLE end_users ADD COLUMN IF NOT EXISTS email TEXT NOT NULL DEFAULT '';
ALTER TABLE end_users ADD COLUMN IF NOT EXISTS email_key TEXT NOT NULL DEFAULT '';
ALTER TABLE end_users ADD COLUMN IF NOT EXISTS email_verified_at TIMESTAMPTZ;
CREATE UNIQUE INDEX IF NOT EXISTS uq_end_users_email_key ON end_users(email_key) WHERE email_key <> '';

CREATE TABLE IF NOT EXISTS mail_settings (
  tenant_id             UUID PRIMARY KEY,
  provider              TEXT NOT NULL DEFAULT '',
  from_address          TEXT NOT NULL DEFAULT '',
  from_name             TEXT NOT NULL DEFAULT '',
  smtp_host             TEXT NOT NULL DEFAULT '',
  smtp_port             INTEGER NOT NULL DEFAULT 0,
  smtp_security         TEXT NOT NULL DEFAULT 'tls',
  smtp_username         TEXT NOT NULL DEFAULT '',
  smtp_password         TEXT NOT NULL DEFAULT '',
  cloudflare_account_id TEXT NOT NULL DEFAULT '',
  cloudflare_api_token  TEXT NOT NULL DEFAULT '',
  tested_at             TIMESTAMPTZ,
  last_error            TEXT NOT NULL DEFAULT '',
  last_error_at         TIMESTAMPTZ,
  version               BIGINT NOT NULL DEFAULT 1,
  updated_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_by            TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS signup_email_codes (
  tenant_id         UUID NOT NULL,
  email_key         TEXT NOT NULL,
  email             TEXT NOT NULL,
  code_hash         TEXT NOT NULL DEFAULT '',
  attempts          INTEGER NOT NULL DEFAULT 0,
  sent_at           TIMESTAMPTZ NOT NULL,
  expires_at        TIMESTAMPTZ NOT NULL,
  window_started_at TIMESTAMPTZ NOT NULL,
  window_sends      INTEGER NOT NULL DEFAULT 1,
  ticket_hash       TEXT NOT NULL DEFAULT '',
  ticket_expires_at TIMESTAMPTZ,
  PRIMARY KEY (tenant_id, email_key)
);

CREATE TABLE IF NOT EXISTS signup_invite_codes (
  id          TEXT PRIMARY KEY,
  tenant_id   UUID NOT NULL,
  code        TEXT NOT NULL,
  code_key    TEXT NOT NULL,
  note        TEXT NOT NULL DEFAULT '',
  reward_usd  DOUBLE PRECISION NOT NULL DEFAULT 0 CHECK (reward_usd >= 0),
  max_uses    INTEGER NOT NULL DEFAULT 1 CHECK (max_uses >= 0),
  used_count  INTEGER NOT NULL DEFAULT 0 CHECK (used_count >= 0),
  expires_at  TIMESTAMPTZ,
  enabled     BOOLEAN NOT NULL DEFAULT true,
  created_by  TEXT NOT NULL DEFAULT '',
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_signup_invite_codes_key ON signup_invite_codes(tenant_id, code_key);

CREATE TABLE IF NOT EXISTS signup_records (
  id                 TEXT PRIMARY KEY,
  tenant_id          UUID NOT NULL,
  end_user_id        TEXT NOT NULL,
  email              TEXT NOT NULL,
  email_key          TEXT NOT NULL,
  email_verified     BOOLEAN NOT NULL DEFAULT false,
  invite_code_id     TEXT NOT NULL DEFAULT '',
  invite_code        TEXT NOT NULL DEFAULT '',
  initial_credit_usd DOUBLE PRECISION NOT NULL DEFAULT 0,
  reward_usd         DOUBLE PRECISION NOT NULL DEFAULT 0,
  created_at         TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_signup_records_tenant_created ON signup_records(tenant_id, created_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS uq_signup_records_invite_email
  ON signup_records(tenant_id, invite_code_id, email_key) WHERE invite_code_id <> '';
`
