package usage

import (
	"context"
	"math"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/testutil/postgrestest"
)

const billedModel = "billed-model"

// A million input tokens of billedModel cost $1 at its catalog price.
var billedTokens = TokenStats{InputTokens: 1_000_000, TotalTokens: 1_000_000}

func TestBilledCosts(t *testing.T) {
	initTestUsageDB(t, config.RequestLogStorageConfig{})
	createEndUsersTable(t)
	exerciseBilledCosts(t)
}

func TestPostgresBilledCosts(t *testing.T) {
	dsn := os.Getenv("CLIRELAY_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("CLIRELAY_POSTGRES_TEST_DSN is not set")
	}
	postgrestest.LockSharedRuntimeDB(t, dsn)
	CloseDB()
	t.Cleanup(CloseDB)
	if err := InitPostgres(config.PostgresConfig{DSN: dsn, MaxOpenConns: 4, MaxIdleConns: 1}, config.RequestLogStorageConfig{}, time.UTC); err != nil {
		t.Fatalf("InitPostgres: %v", err)
	}
	stopRequestLogMaintenance()
	if _, err := getDB().Exec(`TRUNCATE request_logs, usage_rollup_buckets, period_spending_resets, period_spending_reset_events,
		period_window_anchors, end_user_daily_spending_resets, pricing_resync_jobs CASCADE`); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	exerciseBilledCosts(t)
}

// exerciseBilledCosts follows requests through every total they are counted in:
// the console and the AI account keep the real cost, the budgets and the pages
// of the key's holder get the billed amount.
func exerciseBilledCosts(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	db := getDB()
	at := time.Now().UTC().Add(-2 * time.Second)
	priceModel(t, systemTenantID, billedModel, 1, 0, 0)

	r := func(v float64) *float64 { return &v }
	profile := APIKeyPermissionProfileRow{ID: "billed-" + uuid.NewString()[:8], Name: "billed", Pricing: quota.Pricing{Rate: r(0.6)}}
	if err := ReplaceAllAPIKeyPermissionProfilesForTenant(systemTenantID, []APIKeyPermissionProfileRow{profile}); err != nil {
		t.Fatalf("profile: %v", err)
	}
	account := func(profileID string, pricing quota.Pricing) string {
		id := uuid.NewString()
		if _, err := db.Exec(`INSERT INTO end_users (id, tenant_id, username, username_normalized, display_name, password_hash, permission_profile_id, pricing)
			VALUES (?, ?, ?, ?, 'billed', 'x', ?, ?)`, id, systemTenantID, "billed-"+id, "billed-"+id, profileID, quota.EncodePricing(pricing)); err != nil {
			t.Fatalf("account: %v", err)
		}
		return id
	}
	key := func(owner, profileID string, pricing quota.Pricing) APIKeyRow {
		row := APIKeyRow{TenantID: systemTenantID, ID: uuid.NewString(), Key: "sk-" + uuid.NewString(), Name: "billed",
			EndUserID: owner, PermissionProfileID: profileID, CreatedAt: at.Format(time.RFC3339)}
		if err := UpsertAPIKey(row); err != nil {
			t.Fatalf("key: %v", err)
		}
		if ok, err := SetAPIKeyPricingForTenant(ctx, systemTenantID, row.ID, pricing); err != nil || !ok {
			t.Fatalf("key pricing: %v %v", ok, err)
		}
		return row
	}
	var settled float64
	SetRequestLogSettledHook(func(_ string, billed bool, cost, _ float64, _ int64) {
		if billed {
			settled += cost
		}
	})
	t.Cleanup(func() { SetRequestLogSettledHook(nil) })
	subject := "billed-subject-" + uuid.NewString()
	request := func(k APIKeyRow, when time.Time) {
		InsertRequestLog(RequestLogEntry{RequestID: uuid.NewString(), APIKey: k.Key, AuthSubjectID: subject,
			Model: billedModel, Source: "codex", Timestamp: when, Tokens: billedTokens})
	}
	expect := func(what string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 1e-9 {
			t.Fatalf("%s = %v, want %v", what, got, want)
		}
	}

	// Who sets the rate: the template, the account over it, the key over both,
	// the template of a key without an account, nobody.
	bound := account(profile.ID, quota.Pricing{})
	own := account(profile.ID, quota.Pricing{ModelRates: []quota.ModelRate{{Models: []string{"billed-*"}, Rate: 0.3}}})
	templateKey := key(bound, "", quota.Pricing{})
	ownKey := key(own, "", quota.Pricing{})
	keyRate := key(bound, "", quota.Pricing{Rate: r(2)})
	standalone := key("", profile.ID, quota.Pricing{})
	plain := key("", "", quota.Pricing{})
	free := key("", "", quota.Pricing{Rate: r(0)})
	for _, tc := range []struct {
		name string
		key  APIKeyRow
		want float64
	}{
		{"template rate", templateKey, 0.6}, {"account rate", ownKey, 0.3}, {"key rate", keyRate, 2},
		{"standalone key on a template", standalone, 0.6}, {"no rate", plain, 1}, {"free", free, 0},
	} {
		settled = 0
		request(tc.key, at)
		used, err := QueryTotalCostByKey(tc.key.Key)
		if err != nil {
			t.Fatal(err)
		}
		expect(tc.name+": billed", used, tc.want)
		expect(tc.name+": settled reservation", settled, tc.want)
		expect(tc.name+": list price shown to the holder", BillingPricingForKey(tc.key.Key).RateAt(quota.BilledModel{Name: billedModel}, time.Time{}), tc.want)
	}

	// The account's budgets add up its keys at their own rates, in every window.
	spent, err := QueryTotalCostByEndUser(bound)
	if err != nil {
		t.Fatal(err)
	}
	expect("account lifetime", spent, 2.6)
	today, err := QueryTodayCostByEndUser(bound)
	if err != nil {
		t.Fatal(err)
	}
	expect("account today", today, 2.6)
	snapshot, err := QueryEndUserQuotaUsageSnapshot(systemTenantID, bound)
	if err != nil {
		t.Fatal(err)
	}
	for _, period := range []quota.Period{quota.PeriodFiveHour, quota.PeriodDay, quota.PeriodWeek, quota.PeriodMonth, quota.PeriodLifetime} {
		expect("account "+string(period), snapshot.Total.Value(quota.MetricCost, period), 2.6)
		expect("account model "+string(period), snapshot.MatchedUsage([]string{billedModel}).Value(quota.MetricCost, period), 2.6)
	}
	periods, err := QueryPeriodSpendingByEndUserForTenant(systemTenantID, bound)
	if err != nil {
		t.Fatal(err)
	}
	expect("account 5h spending", periods.FiveHour, 2.6)
	expect("account month spending", periods.Month, 2.6)

	// A free request opens no five-hour window.
	var anchors int
	if err := db.QueryRow(`SELECT COUNT(*) FROM period_window_anchors WHERE subject_id = ?`, free.ID).Scan(&anchors); err != nil || anchors != 0 {
		t.Fatalf("free key window anchors = %d (%v)", anchors, err)
	}

	// The console keeps the real cost and is told the rate where there is one.
	console, err := QueryStats(LogQueryParams{TenantID: systemTenantID, EndUserID: bound, Days: 1})
	if err != nil {
		t.Fatal(err)
	}
	expect("console total", console.TotalCost, 2)
	logs, err := QueryLogs(LogQueryParams{TenantID: systemTenantID, APIKeyIDs: []string{templateKey.ID, plain.ID}, Days: 1})
	if err != nil || len(logs.Items) != 2 {
		t.Fatalf("console logs = %+v (%v)", logs.Items, err)
	}
	for _, row := range logs.Items {
		expect("console row", row.Cost, 1)
		if row.APIKeyID == plain.ID && row.BillingRate != nil {
			t.Fatalf("rate of an undiscounted row = %v", *row.BillingRate)
		}
		if row.APIKeyID == templateKey.ID && (row.BillingRate == nil || *row.BillingRate != 0.6) {
			t.Fatalf("rate of a discounted row = %v", row.BillingRate)
		}
	}
	var account1 float64
	if err := db.QueryRow(`SELECT cost_total FROM ai_account_subject_usage_buckets WHERE auth_subject_id = ? AND bucket_kind = 'lifetime'`, subject).Scan(&account1); err != nil {
		t.Fatal(err)
	}
	expect("AI account", account1, 6)

	real, err := QueryRealSpendingByEndUsersForTenant(systemTenantID, []string{bound, own})
	if err != nil || len(real) != 2 {
		t.Fatalf("real spending = %+v (%v)", real, err)
	}
	expect("real cost today", real[bound].Day, 2)
	expect("real cost overall", real[bound].Lifetime, 2)
	realKeys, err := QueryRealSpendingByAPIKeyIDsForTenant(systemTenantID, []string{plain.ID, free.ID})
	if err != nil || len(realKeys) != 1 || realKeys[free.ID].Lifetime != 1 {
		t.Fatalf("real spending of keys = %+v (%v), want only the one billed differently", realKeys, err)
	}

	// The holder's pages: charts, totals, rows and facets are billed, and none
	// of them names the rate.
	chart, err := QueryPublicChartDataForEndUser(systemTenantID, bound, 7)
	if err != nil {
		t.Fatal(err)
	}
	expect("portal chart total", chart.Stats.TotalCost, 2.6)
	expect("portal heatmap", chart.HeatmapSeries[len(chart.HeatmapSeries)-1].Cost, 2.6)
	expect("portal model share", chart.ModelDistribution[0].Cost, 2.6)
	byKey := map[string]float64{}
	for _, point := range chart.APIKeyDistribution {
		byKey[point.APIKeyID] = point.Cost
	}
	expect("portal key share", byKey[keyRate.ID], 2)
	params := LogQueryParams{TenantID: systemTenantID, EndUserID: bound, Days: 1, Billed: true, Statuses: []string{"success"}}
	stats, err := QueryStats(params)
	if err != nil {
		t.Fatal(err)
	}
	expect("portal totals read from the logs", stats.TotalCost, 2.6)
	public, err := QueryLogs(params)
	if err != nil {
		t.Fatal(err)
	}
	rows := 0.0
	for _, row := range public.Items {
		rows += row.Cost
		if row.BillingRate != nil {
			t.Fatal("a portal row names its rate")
		}
	}
	expect("portal rows", rows, 2.6)
	facets, err := QueryFiltersForLogs(params)
	if err != nil {
		t.Fatal(err)
	}
	expect("portal model facet", facets.Totals.Models[billedModel].Cost, 2.6)

	// A reset taken now remembers the billed amount; a later price correction
	// moves both the spend and what the reset remembered, at the row's rate.
	if _, err := ResetPeriodSpendingByEndUserForTenant(systemTenantID, bound, []quota.Period{quota.PeriodDay, quota.PeriodLifetime}, PeriodSpendingResetActor{Kind: "test"}); err != nil {
		t.Fatalf("reset: %v", err)
	}
	// The template gets another rate: only what comes after it is billed at it.
	profile.Pricing = quota.Pricing{Rate: r(0.5)}
	if err := ReplaceAllAPIKeyPermissionProfilesForTenant(systemTenantID, []APIKeyPermissionProfileRow{profile}); err != nil {
		t.Fatalf("profile: %v", err)
	}
	time.Sleep(10 * time.Millisecond)
	request(templateKey, time.Now().UTC())
	expectAccount := func(what string, sinceReset, total float64) {
		t.Helper()
		snapshot, err := QueryEndUserQuotaUsageSnapshot(systemTenantID, bound)
		if err != nil {
			t.Fatal(err)
		}
		expect(what+": day since the reset", snapshot.Total.Cost.Day, sinceReset)
		expect(what+": lifetime since the reset", snapshot.Total.Cost.Lifetime, sinceReset)
		expect(what+": month", snapshot.Total.Cost.Month, total)
	}
	expectAccount("new rate", 0.5, 3.1)

	priceModel(t, systemTenantID, billedModel, 10, 0, 0)
	runResync(t, systemTenantID, []string{billedModel}, PricingResyncReprice)
	expectAccount("corrected price", 5, 31)
	if err := db.QueryRow(`SELECT cost_total FROM ai_account_subject_usage_buckets WHERE auth_subject_id = ? AND bucket_kind = 'lifetime'`, subject).Scan(&account1); err != nil {
		t.Fatal(err)
	}
	expect("AI account after the correction", account1, 70)

	// Rebuilding the buckets from the logs gives the same amounts.
	if err := setProjectionMarker(db, usageRollupBackfillMarker, rollupMarkerPending); err != nil {
		t.Fatal(err)
	}
	if err := runUsageRollupBackfillAtInitDB(db, time.UTC, rollupMarkerDone); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	expectAccount("rebuilt", 5, 31)
	if used, err := QueryTotalCostByKey(free.Key); err != nil || used != 0 {
		t.Fatalf("free key billed %v (%v)", used, err)
	}
}

// Merging two identities of one AI account moves the billed part with the rest.
func TestMergeLegacyRollupKeepsBilledDelta(t *testing.T) {
	initTestUsageDB(t, config.RequestLogStorageConfig{})
	db := getDB()
	for _, subject := range []string{"legacy", "current"} {
		if _, err := db.Exec(`INSERT INTO usage_rollup_buckets (tenant_id, bucket_kind, bucket_start, auth_subject_id, model, cost_total, billed_delta, updated_at)
			VALUES (?, 'lifetime', ?, ?, 'm', 1, -0.4, ?)`, systemTenantID, rollupLifetimeStart, subject, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := mergeLegacyUsageRollupBucketsTx(tx, "legacy", "current"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var billed float64
	if err := db.QueryRow(`SELECT SUM(` + rollupBilledCostSQL + `) FROM usage_rollup_buckets WHERE auth_subject_id = 'current'`).Scan(&billed); err != nil || math.Abs(billed-1.2) > 1e-9 {
		t.Fatalf("billed after the merge = %v (%v), want 1.2", billed, err)
	}
}

// createEndUsersTable makes the part of the account table that a key's rate is read
// with; the enduser package owns the real one.
func createEndUsersTable(t *testing.T) {
	t.Helper()
	if _, err := getDB().Exec(`
		CREATE TABLE IF NOT EXISTS end_users (
			id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, username TEXT NOT NULL, username_normalized TEXT NOT NULL,
			display_name TEXT NOT NULL, password_hash TEXT NOT NULL DEFAULT 'x', status TEXT NOT NULL DEFAULT 'active',
			permission_profile_id TEXT NOT NULL DEFAULT '', daily_limit INTEGER NOT NULL DEFAULT 0,
			total_quota INTEGER NOT NULL DEFAULT 0, bonus_requests INTEGER NOT NULL DEFAULT 0, bonus_tokens INTEGER NOT NULL DEFAULT 0, spending_limit REAL NOT NULL DEFAULT 0,
			daily_spending_limit REAL NOT NULL DEFAULT 0, concurrency_limit INTEGER NOT NULL DEFAULT 0,
			rpm_limit INTEGER NOT NULL DEFAULT 0, tpm_limit INTEGER NOT NULL DEFAULT 0,
			allowed_models TEXT NOT NULL DEFAULT '[]', allowed_channels TEXT NOT NULL DEFAULT '[]',
			allowed_channel_groups TEXT NOT NULL DEFAULT '[]', system_prompt TEXT NOT NULL DEFAULT '',
			pricing TEXT NOT NULL DEFAULT '{}'
		)`); err != nil {
		t.Fatalf("create end_users: %v", err)
	}
}

// A request is billed by the clock of the moment it was made, also when its record
// is written later, and a tag is what the tenant's catalog says about the model.
func TestRatesByTimeAndTag(t *testing.T) {
	initTestUsageDB(t, config.RequestLogStorageConfig{})
	createEndUsersTable(t)
	priceModel(t, systemTenantID, billedModel, 1, 0, 0)
	if err := UpsertModelConfig(ModelConfigRow{ModelID: "painter", Enabled: true, PricingMode: "call", PricePerCall: 1,
		OutputModalities: []string{"image"}, Source: "user"}); err != nil {
		t.Fatal(err)
	}
	usual := 1.0
	pricing, err := quota.NormalizePricing(quota.Pricing{Rate: &usual,
		Schedule:   []quota.RateWindow{{From: "22:00", To: "06:00", Rate: 0.5}},
		ModelRates: []quota.ModelRate{{Models: []string{"tag:image"}, Rate: 3}},
	})
	if err != nil {
		t.Fatal(err)
	}
	row := APIKeyRow{ID: uuid.NewString(), Key: "sk-by-the-clock", Name: "clock"}
	if err := UpsertAPIKey(row); err != nil {
		t.Fatal(err)
	}
	if ok, err := SetAPIKeyPricingForTenant(t.Context(), systemTenantID, row.ID, pricing); err != nil || !ok {
		t.Fatalf("key pricing: %v %v", ok, err)
	}
	now := billingClock(time.Time{})
	yesterday := func(hour int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day()-1, hour, 30, 0, 0, now.Location())
	}
	for i, test := range []struct {
		model string
		at    time.Time
		want  float64
	}{{billedModel, yesterday(12), 1}, {billedModel, yesterday(23), 0.5}, {billedModel, yesterday(3).UTC(), 0.5}, {"painter", yesterday(23), 3}} {
		InsertRequestLog(RequestLogEntry{RequestID: uuid.NewString(), APIKey: row.Key, Model: test.model, Source: "codex", Timestamp: test.at, Tokens: billedTokens})
		var rate float64
		if err := getDB().QueryRow(`SELECT billing_rate FROM request_logs ORDER BY id DESC LIMIT 1`).Scan(&rate); err != nil || rate != test.want {
			t.Fatalf("request %d was billed at %v (%v), want %v", i, rate, err, test.want)
		}
	}
	if rate, next := BillingRateNow(BillingPricingForKey(row.Key), "", billedModel); next == nil || (rate == next.Rate) || (rate != 1 && rate != 0.5) {
		t.Fatalf("now %v, then %+v", rate, next)
	}
}
