package postgres

// inviteRulesSQL turns what an invite code is worth from one amount into terms:
// who gets what, and when. Every portal user can have a code of their own
// (owner_id), and what a sign-up promises either side is a row of its own, so it
// can be given later and only once.
//
// signup_rewards.rule keeps the rule as it read on the day of the sign-up. Like
// signup_records it has no foreign keys: it says what was given away.
//
// Codes made so far gave their amount to the new user on the spot; they keep
// doing that, and what they gave becomes rewards that were granted.
//
// The last statement drops the setting that said whose accounts the portal's
// plain address opens. It opens none any more: only a link names a tenant.
const inviteRulesSQL = `
ALTER TABLE signup_invite_codes ADD COLUMN IF NOT EXISTS owner_id TEXT NOT NULL DEFAULT '';
ALTER TABLE signup_invite_codes ADD COLUMN IF NOT EXISTS terms TEXT NOT NULL DEFAULT '{}';
CREATE UNIQUE INDEX IF NOT EXISTS uq_signup_invite_codes_owner ON signup_invite_codes(tenant_id, owner_id) WHERE owner_id <> '';

CREATE TABLE IF NOT EXISTS signup_rewards (
  id         TEXT PRIMARY KEY,
  tenant_id  UUID NOT NULL,
  record_id  TEXT NOT NULL,
  rule_index INTEGER NOT NULL,
  recipient  TEXT NOT NULL,
  user_id    TEXT NOT NULL,
  invitee_id TEXT NOT NULL,
  rule       TEXT NOT NULL,
  max_people INTEGER NOT NULL DEFAULT 0,
  max_usd    DOUBLE PRECISION NOT NULL DEFAULT 0,
  amount_usd DOUBLE PRECISION NOT NULL DEFAULT 0,
  status     TEXT NOT NULL,
  reason     TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL,
  checked_at TIMESTAMPTZ NOT NULL,
  settled_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_signup_rewards_rule ON signup_rewards(record_id, rule_index);
CREATE INDEX IF NOT EXISTS idx_signup_rewards_user ON signup_rewards(tenant_id, user_id, recipient, status);
CREATE INDEX IF NOT EXISTS idx_signup_rewards_pending ON signup_rewards(checked_at, id) WHERE status = 'pending';

UPDATE signup_invite_codes SET terms = jsonb_build_object('max_people', 0, 'max_usd', 0, 'rules', jsonb_build_array(
  jsonb_build_object('to', 'invitee', 'when', 'signup', 'when_params', '{}'::jsonb, 'give', 'credit', 'give_params', jsonb_build_object('usd', reward_usd))
))::text WHERE reward_usd > 0;
INSERT INTO signup_rewards (id, tenant_id, record_id, rule_index, recipient, user_id, invitee_id, rule, amount_usd, status, created_at, checked_at, settled_at)
SELECT id, tenant_id, id, 0, 'invitee', end_user_id, end_user_id,
  jsonb_build_object('to', 'invitee', 'when', 'signup', 'when_params', '{}'::jsonb, 'give', 'credit', 'give_params', jsonb_build_object('usd', reward_usd))::text,
  reward_usd, 'granted', created_at, created_at, created_at
FROM signup_records WHERE reward_usd > 0
ON CONFLICT DO NOTHING;
ALTER TABLE signup_invite_codes DROP COLUMN IF EXISTS reward_usd;
ALTER TABLE signup_records DROP COLUMN IF EXISTS reward_usd;

DELETE FROM runtime_settings WHERE setting_key = 'portal-registration-home';
`
