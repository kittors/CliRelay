package postgres

// portalKeyTemplatesSQL creates the templates a portal user keeps for their own
// API keys (enduser.KeyTemplate): limits and per-model rules that several keys
// share.
//
// Which template a key follows has a table of its own instead of a column of
// api_keys: replacing the whole key list rewrites every row there, and a node of
// the previous build would drop a column it does not know. key_id has no foreign
// key for the same reason; a row whose key is gone is skipped when it is read.
const portalKeyTemplatesSQL = `
CREATE TABLE IF NOT EXISTS portal_key_templates (
  id          TEXT PRIMARY KEY,
  tenant_id   UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  end_user_id UUID NOT NULL REFERENCES end_users(id) ON DELETE CASCADE,
  name        TEXT NOT NULL,
  policy      TEXT NOT NULL DEFAULT '{}',
  version     BIGINT NOT NULL DEFAULT 1,
  created_at  TEXT NOT NULL DEFAULT '',
  updated_at  TEXT NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_portal_key_templates_name ON portal_key_templates(end_user_id, LOWER(name));

CREATE TABLE IF NOT EXISTS portal_key_template_keys (
  key_id      TEXT PRIMARY KEY,
  template_id TEXT NOT NULL REFERENCES portal_key_templates(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_portal_key_template_keys_template ON portal_key_template_keys(template_id);
`
