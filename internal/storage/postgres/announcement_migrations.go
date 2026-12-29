package postgres

// announcementsSQL creates the announcements to portal users and key holders
// (package announcement).
//
// Until 2026-12-30 a tenant had a single notice, kept in its service-status row
// of runtime_settings. The second statement takes the ones that are up over, for
// everyone and without an end, as they were shown. The old rows stay: a node of
// the previous build still reads them during a rolling deploy, and nothing here
// does. A row nobody can parse showed no notice and is skipped; it must not keep
// the server from starting.
const announcementsSQL = `
CREATE TABLE IF NOT EXISTS announcements (
  id          UUID PRIMARY KEY,
  tenant_id   UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  title       TEXT NOT NULL DEFAULT '',
  body        TEXT NOT NULL,
  level       TEXT NOT NULL DEFAULT 'normal',
  audience    TEXT NOT NULL,
  account_ids TEXT NOT NULL DEFAULT '[]',
  key_ids     TEXT NOT NULL DEFAULT '[]',
  starts_at   TIMESTAMPTZ NOT NULL,
  ends_at     TIMESTAMPTZ,
  revised_at  TIMESTAMPTZ NOT NULL,
  created_by  TEXT NOT NULL DEFAULT '',
  created_at  TIMESTAMPTZ NOT NULL,
  updated_by  TEXT NOT NULL DEFAULT '',
  updated_at  TIMESTAMPTZ NOT NULL,
  version     BIGINT NOT NULL DEFAULT 1
);

CREATE INDEX IF NOT EXISTS idx_announcements_tenant_start ON announcements(tenant_id, starts_at DESC);

DO $body$
DECLARE
  setting RECORD;
  notice  TEXT;
  shown   TIMESTAMPTZ;
BEGIN
  FOR setting IN SELECT tenant_id, payload FROM runtime_settings WHERE setting_key = 'service-status' LOOP
    BEGIN
      notice := btrim(COALESCE(setting.payload::jsonb->>'notice', ''));
      shown := COALESCE((setting.payload::jsonb->>'notice_at')::timestamptz, now());
      IF notice <> '' THEN
        INSERT INTO announcements (id, tenant_id, body, audience, starts_at, revised_at, created_at, updated_at)
        VALUES (gen_random_uuid(), setting.tenant_id, notice, 'everyone', shown, shown, shown, shown);
      END IF;
    EXCEPTION WHEN data_exception THEN
      RAISE WARNING 'announcements: the notice of tenant % is unreadable and is left behind', setting.tenant_id;
    END;
  END LOOP;
END
$body$;
`
