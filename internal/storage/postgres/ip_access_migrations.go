package postgres

// laterRuntimeMigrations carries migrations added after migrations.go reached
// its size ceiling. RuntimeMigrations appends this list, so new schema changes
// land here instead of growing a file that the structure gate only lets shrink.
// Order still matters: entries run after every migration in the main list.
func laterRuntimeMigrations() []Migration {
	return []Migration{
		// Operator-managed IP allow/deny list, authentication attempt log, and
		// source address on audit rows.
		{Version: "202608100001_ip_access_control", SQL: ipAccessControlSQL},
		// Drop model/channel scopes stranded on end users by an unbound permission
		// profile. See endUserUnboundProfileScopeCleanupSQL.
		{Version: "202608270001_end_user_unbound_profile_scope_cleanup", SQL: endUserUnboundProfileScopeCleanupSQL},
		// Record the model an upstream declares in its own response, so a silent
		// reroute to a different build is visible in the request log.
		{Version: "202609210001_request_log_upstream_response_model", SQL: requestLogUpstreamResponseModelSQL},
		// Completion marker for the one-shot pass that locks portal accounts
		// still on the legacy backfill password.
		{Version: "202609240001_end_user_legacy_password_lock_state", SQL: endUserLegacyPasswordLockStateSQL},
		// Membership heartbeats of multi-instance deployments. See clusterNodesSQL.
		{Version: "202609250001_cluster_nodes", SQL: clusterNodesSQL},
		// Exactly-once keys for request log writes retried or replayed across a
		// database failover. See requestLogIdempotencyKeysSQL.
		{Version: "202609250002_request_log_idempotency_keys", SQL: requestLogIdempotencyKeysSQL},
		// Shared credential store for cluster mode: one row per credential,
		// versioned for compare-and-swap writes across nodes.
		{Version: "202609250003_cluster_auth_credentials", SQL: authCredentialsSQL},
		// Per-row versions on runtime_settings/routing_config and per-collection
		// counters, so a management write based on stale data fails instead of
		// silently overwriting a change made on another node.
		{Version: "202609250004_config_optimistic_versions", SQL: configOptimisticVersionsSQL},
		// Cross-node sessions and asynchronous work; see
		// cluster_session_migrations.go.
		{Version: "202609250005_oauth_sessions", SQL: oauthSessionsSQL},
		{Version: "202609250006_async_task_routes", SQL: asyncTaskRoutesSQL},
		{Version: "202609250007_management_jobs", SQL: managementJobsSQL},
		{Version: "202609250008_warmup_policies", SQL: warmupPoliciesSQL},
		// Which tenants may use the system tenant's shared proxies and AI
		// account credentials. See shared_resource_migrations.go.
		{Version: "202610130001_platform_resource_grants", SQL: platformResourceGrantsSQL},
		// Explicit Codex context window of a CC Switch import preset.
		{Version: "202610130002_ccswitch_codex_context_window", SQL: ccSwitchCodexContextWindowSQL},
		// Per-window request/token limits, per-model quota rules and model routes
		// for accounts, keys and permission profiles. See access_policy_migrations.go.
		{Version: "202610190001_access_policy", SQL: accessPolicySQL},
		// Cache reads, cache writes, prompt size and client session on
		// request_logs, and cache totals on usage_rollup_buckets. See
		// request_log_cache_migrations.go.
		{Version: "202610300001_request_log_cache_and_session", SQL: requestLogCacheAndSessionSQL},
		// Which loop protection check ended a request, so the log can show and
		// filter it and the monitor can count it.
		{Version: "202611010001_request_log_guard_kind", SQL: requestLogGuardKindSQL},
		// Generation-speed samples on usage_rollup_buckets: output tokens over
		// the time after the first token. See
		// usage_rollup_generation_migrations.go.
		{Version: "202611040001_usage_rollup_generation_speed", SQL: usageRollupGenerationSpeedSQL},
		// Read one AI account's rollup buckets across tenants (quota window
		// spend). See usage_rollup_subject_index_migrations.go.
		{Version: "202611100001_usage_rollup_subject_index", SQL: usageRollupSubjectIndexSQL},
		// Whether a request_log_content row's bodies were stripped, and a partial
		// index over the rows that may still hold them, so the purge with body
		// storage off stops re-reading the whole table every pass. See
		// request_log_content_body_migrations.go.
		{Version: "202611100002_request_log_content_bodies_stripped", SQL: requestLogContentBodiesStrippedSQL},
		{Version: "202611100003_request_log_content_unstripped_index", SQL: requestLogContentUnstrippedIndexSQL},
		// Per-provider freezes of requesters an upstream refused for their
		// content. See access_freeze_migrations.go.
		{Version: "202611130001_access_freezes", SQL: accessFreezesSQL},
		// Resource snapshots in the membership rows. See clusterNodeSnapshotSQL.
		{Version: "202611170001_cluster_node_snapshot", SQL: clusterNodeSnapshotSQL},
		// Machine snapshots of hosts without a node (the database host). See
		// clusterHostsSQL.
		{Version: "202611170002_cluster_hosts", SQL: clusterHostsSQL},
		// Who sent each request, for the request log's Agent column. See
		// requestLogClientSQL.
		{Version: "202611180001_request_log_client", SQL: requestLogClientSQL},
		// One-hour cache writes on request_logs, so a price change can recompute
		// a stored cost exactly. See requestLogCacheWrite1hSQL.
		{Version: "202611180002_request_log_cache_write_1h", SQL: requestLogCacheWrite1hSQL},
		// Queue of request-cost recomputations after a price change. See
		// pricing_resync_migrations.go.
		{Version: "202611180003_pricing_resync_jobs", SQL: pricingResyncJobsSQL},
		// Live billing-cycle columns on the shared AI-account status, and the
		// stale token snapshots dropped. See aiAccountSubscriptionCycleSQL.
		{Version: "202611200001_ai_account_subscription_cycle", SQL: aiAccountSubscriptionCycleSQL},
		// Tenant-scoped portal billing settings, plans, key/account bindings,
		// subscription expiration entitlements, and order ledger. See billing_migrations.go.
		{Version: "202611220001_portal_billing", SQL: billingTablesSQL},
		// Request paths of the removed CC Switch presets, kept as path routes. See
		// ccswitch_route_migrations.go.
		{Version: "202612250001_ccswitch_routes_to_path_routes", SQL: ccSwitchRoutesToPathRoutesSQL},
		// The last reading of the page that follows Codex quota resets. See
		// quota_reset_migrations.go.
		{Version: "202612270001_quota_reset_feed", SQL: quotaResetFeedSQL},
		// What each reset period and each day used of an AI account's quota. See
		// quota_history_migrations.go.
		{Version: "202612270002_ai_account_quota_days", SQL: aiAccountQuotaDaysSQL},
		// Prices operators set, and the state of the automatic price refresh. See
		// model_price_refresh_migrations.go.
		{Version: "202612270003_model_price_refresh", SQL: modelPriceRefreshSQL},
		// What an admin changed on a system menu, put back on top of the catalog
		// at every start. See menu_override_migrations.go.
		{Version: "202612280001_menu_overrides", SQL: menuOverridesSQL},
		// Billing rates of keys, accounts and templates, and what each request was
		// billed. See billing_rate_migrations.go.
		{Version: "202612300001_billing_pricing", SQL: billingPricingSQL},
		{Version: "202612300002_billed_usage", SQL: billedUsageSQL},
		// Announcements to portal users and key holders. See
		// announcement_migrations.go.
		{Version: "202612300003_announcements", SQL: announcementsSQL},
		// The templates portal users keep for their own API keys. See
		// key_template_migrations.go.
		{Version: "202612300004_portal_key_templates", SQL: portalKeyTemplatesSQL},
		// Requests and tokens added to a lifetime limit. See
		// quota_bonus_migrations.go.
		{Version: "202612300005_quota_bonus", SQL: quotaBonusSQL},
		// Tutorials a tenant writes for its users, and their pictures. See
		// tutorial_migrations.go.
		{Version: "202612300006_tutorials", SQL: tutorialsSQL},
		// The rates portal users set for their own keys, and what requests were
		// billed at them. See owner_rate_migrations.go.
		{Version: "202612310001_owner_rates", SQL: ownerRatesSQL},
		{Version: "202612310002_owner_billed_usage", SQL: ownerBilledUsageSQL},
		// Portal sign-up: mail channel, email codes, invite codes, and a record per
		// account opened this way. See signup_migrations.go.
		{Version: "202701010001_portal_signup", SQL: signupSQL},
		// Invite terms, a code for every portal user, and the rewards promised.
		// See invite_rules_migrations.go.
		{Version: "202701010002_invite_rules", SQL: inviteRulesSQL},
	}
}

// endUserUnboundProfileScopeCleanupSQL clears model/channel scopes left on end
// users that have no permission profile.
//
// Binding a profile copied its allowed-models / allowed-channels /
// allowed-channel-groups onto the account row; unbinding cleared the quota
// fields and left those three behind. The console renders them only while a
// profile is attached, so the account showed "unrestricted" while a stale
// channel-group whitelist kept every credential outside that group unreachable
// — invisible in the UI, and with no way to clear it from there either.
//
// The unbind path now clears them, but that only helps the next unbind: an
// account already in this state can no longer reach the code that would fix it.
// Hence this one-off pass.
//
// Scope is deliberately narrow: only rows with no profile, and only the fields
// a profile owns. A tenant that set these through the API without a profile is
// outside what the console can express, and would have been equally invisible
// there; the trade is a visible empty list over a silent unreachable one.
const endUserUnboundProfileScopeCleanupSQL = `
UPDATE end_users
SET allowed_models         = '[]',
    allowed_channels       = '[]',
    allowed_channel_groups = '[]',
    system_prompt          = '',
    updated_at             = CURRENT_TIMESTAMP
WHERE COALESCE(TRIM(permission_profile_id), '') = ''
  AND (
        COALESCE(allowed_models, '[]')         NOT IN ('[]', '')
     OR COALESCE(allowed_channels, '[]')       NOT IN ('[]', '')
     OR COALESCE(allowed_channel_groups, '[]') NOT IN ('[]', '')
     OR COALESCE(system_prompt, '')            <> ''
      );
`

// ipAccessControlSQL adds the operator-managed IP allow/deny list, the
// authentication attempt log that makes an attack source identifiable, and the
// source address on audit rows.
//
// Attempts live in their own table rather than in audit_logs because they are
// high-volume, low-value-per-row telemetry with a short retention: mixing them
// into audit_logs would bury the deliberate, compliance-relevant records under
// failed-login noise, and audit_logs' actor_kind/result CHECK constraints have
// no vocabulary for "an anonymous source failed a guess".
const ipAccessControlSQL = `
-- 1) allow / deny rules -----------------------------------------------------
-- allow and deny share one table because every lookup consults both and must
-- resolve their precedence in one place; splitting them only creates two
-- queries and a window where the two halves disagree.
CREATE TABLE IF NOT EXISTS ip_access_rules (
  id           UUID PRIMARY KEY,
  cidr         TEXT NOT NULL,
  family       SMALLINT NOT NULL,
  effect       TEXT NOT NULL CHECK (effect IN ('allow', 'deny')),
  source       TEXT NOT NULL CHECK (source IN ('manual', 'auto')),
  reason       TEXT NOT NULL DEFAULT '',
  note         TEXT NOT NULL DEFAULT '',
  enabled      BOOLEAN NOT NULL DEFAULT true,
  expires_at   TIMESTAMPTZ,
  created_by   UUID REFERENCES users(id),
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  hit_count    BIGINT NOT NULL DEFAULT 0,
  last_hit_at  TIMESTAMPTZ
);

-- CIDRs are normalised (host bits cleared) before insert, so this constraint
-- makes "1.2.3.0/24" and "1.2.3.5/24" collide as the one network they describe.
CREATE UNIQUE INDEX IF NOT EXISTS idx_ip_access_rules_effect_cidr
  ON ip_access_rules(effect, cidr);
CREATE INDEX IF NOT EXISTS idx_ip_access_rules_active
  ON ip_access_rules(enabled, expires_at);

-- 2) authentication attempts ------------------------------------------------
CREATE TABLE IF NOT EXISTS auth_attempt_events (
  id           BIGSERIAL PRIMARY KEY,
  occurred_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  ip           TEXT NOT NULL DEFAULT '',
  -- ip_prefix is the throttle bucket key (/32 or /64) so aggregation here lines
  -- up with what the rate limiter actually counted.
  ip_prefix    TEXT NOT NULL DEFAULT '',
  -- trusted records whether the address identified a client at all; without it
  -- a report built from proxy addresses would read as a single mega-attacker.
  trusted      BOOLEAN NOT NULL DEFAULT false,
  scope        TEXT NOT NULL DEFAULT '',
  surface      TEXT NOT NULL DEFAULT '',
  username     TEXT NOT NULL DEFAULT '',
  outcome      TEXT NOT NULL,
  reason       TEXT NOT NULL DEFAULT '',
  user_agent   TEXT NOT NULL DEFAULT '',
  request_path TEXT NOT NULL DEFAULT '',
  request_id   TEXT NOT NULL DEFAULT '',
  tenant_id    UUID
);

CREATE INDEX IF NOT EXISTS idx_auth_attempts_time
  ON auth_attempt_events(occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_auth_attempts_prefix_time
  ON auth_attempt_events(ip_prefix, occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_auth_attempts_username_time
  ON auth_attempt_events(username, occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_auth_attempts_outcome_time
  ON auth_attempt_events(outcome, occurred_at DESC);

-- 3) audit rows carry their source address ----------------------------------
-- Every audit event gains provenance, not just logins: "who changed this" is
-- only half an answer without "from where".
ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS ip_address TEXT NOT NULL DEFAULT '';
`
