package postgres

// tutorialsSQL creates the tutorials a tenant writes for its users and the
// pictures in them (package tutorial). The panel's own are not stored.
const tutorialsSQL = `
CREATE TABLE IF NOT EXISTS tutorials (
  id         UUID PRIMARY KEY,
  tenant_id  UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  title      TEXT NOT NULL,
  summary    TEXT NOT NULL DEFAULT '',
  body       TEXT NOT NULL,
  based_on   TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL,
  updated_by TEXT NOT NULL DEFAULT '',
  updated_at TIMESTAMPTZ NOT NULL,
  version    BIGINT NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS idx_tutorials_tenant ON tutorials(tenant_id, created_at);

CREATE TABLE IF NOT EXISTS tutorial_images (
  id           UUID PRIMARY KEY,
  tenant_id    UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  content_type TEXT NOT NULL,
  data         BYTEA NOT NULL,
  created_by   TEXT NOT NULL DEFAULT '',
  created_at   TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_tutorial_images_tenant ON tutorial_images(tenant_id, created_at);
`
