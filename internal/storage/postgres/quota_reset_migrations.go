package postgres

// quotaResetFeedSQL keeps the last reading of the public page that follows Codex
// quota resets (package quotareset): one row for the whole deployment, written by
// the leader every quarter of an hour. It is not a runtime_settings row because
// a version change there makes every node reload its configuration.
const quotaResetFeedSQL = `
CREATE TABLE IF NOT EXISTS quota_reset_feed (
  id         TEXT PRIMARY KEY,
  payload    TEXT NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL
);
`
