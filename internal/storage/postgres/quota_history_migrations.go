package postgres

// aiAccountQuotaDaysSQL keeps how much of its quota each AI account used, per
// reset period and per day, after the readings themselves are gone (they are
// kept for eight days). See usage.AIAccountQuotaPeriod.
//
// It has no foreign key to ai_account_subjects: a row is history, and the
// readings and cycles beside it already refuse accounts that do not exist.
const aiAccountQuotaDaysSQL = `
CREATE TABLE IF NOT EXISTS ai_account_subject_quota_days (
  auth_subject_id TEXT NOT NULL,
  quota_key       TEXT NOT NULL,
  cycle_start_at  TIMESTAMPTZ NOT NULL,
  day             TEXT NOT NULL,
  reset_at        TIMESTAMPTZ NOT NULL,
  window_seconds  BIGINT NOT NULL,
  low_percent     DOUBLE PRECISION NOT NULL,
  updated_at      TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (auth_subject_id, quota_key, cycle_start_at, day)
);
`
