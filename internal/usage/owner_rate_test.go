package usage

import (
	"math"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/testutil/postgrestest"
)

func TestOwnerRates(t *testing.T) {
	initTestUsageDB(t, config.RequestLogStorageConfig{})
	createEndUsersTable(t)
	exerciseOwnerRates(t)
}

func TestPostgresOwnerRates(t *testing.T) {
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
		period_window_anchors, end_user_daily_spending_resets, api_key_daily_spending_resets, pricing_resync_jobs CASCADE`); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	exerciseOwnerRates(t)
}

// exerciseOwnerRates follows the requests of a key its owner bills at 0.8 while
// the account is billed at 0.6: both rates count from the cost, the key's limits
// and its holder's pages get the one, the account's budgets and portal the other.
func exerciseOwnerRates(t *testing.T) {
	t.Helper()
	db := getDB()
	at := time.Now().UTC().Add(-2 * time.Second)
	priceModel(t, systemTenantID, billedModel, 1, 0, 0)
	r := func(v float64) *float64 { return &v }
	expect := func(what string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 1e-9 {
			t.Fatalf("%s = %v, want %v", what, got, want)
		}
	}
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	account := func() string {
		id := uuid.NewString()
		_, err := db.Exec(`INSERT INTO end_users (id, tenant_id, username, username_normalized, display_name, password_hash, pricing)
			VALUES (?, ?, ?, ?, 'owner', 'x', ?)`, id, systemTenantID, "owner-"+id, "owner-"+id, quota.EncodePricing(quota.Pricing{Rate: r(0.6)}))
		must("account", err)
		return id
	}
	key := func(owner string, pricing quota.Pricing) APIKeyRow {
		row := APIKeyRow{TenantID: systemTenantID, ID: uuid.NewString(), Key: "sk-" + uuid.NewString(), Name: "owned", EndUserID: owner, CreatedAt: at.Format(time.RFC3339)}
		must("key", UpsertAPIKey(row))
		if !pricing.IsZero() {
			_, err := db.Exec(`INSERT INTO portal_key_rates (key_id, end_user_id, pricing) VALUES (?, ?, ?)`, row.ID, owner, quota.EncodePricing(pricing))
			must("owner rate", err)
		}
		return row
	}
	var settledAccount, settledKey float64
	SetRequestLogSettledHook(func(_ string, billed bool, cost, keyCost float64, _ int64) {
		if billed {
			settledAccount, settledKey = cost, keyCost
		}
	})
	t.Cleanup(func() { SetRequestLogSettledHook(nil) })
	subject := "owner-subject-" + uuid.NewString()
	request := func(k APIKeyRow, when time.Time) {
		InsertRequestLog(RequestLogEntry{RequestID: uuid.NewString(), APIKey: k.Key, AuthSubjectID: subject,
			Model: billedModel, Source: "codex", Timestamp: when, Tokens: billedTokens})
	}

	user := account()
	sold := key(user, quota.Pricing{Rate: r(0.8)})
	given := key(user, quota.Pricing{Rate: r(0)})
	usual := key(user, quota.Pricing{})
	for _, tc := range []struct {
		name string
		key  APIKeyRow
		own  float64
	}{{"sold", sold, 0.8}, {"given away", given, 0}, {"without a rate", usual, 0.6}} {
		request(tc.key, at)
		expect(tc.name+": taken from the account", settledAccount, 0.6)
		expect(tc.name+": taken from the key", settledKey, tc.own)
		used, err := QueryTotalCostByKey(tc.key.Key)
		must(tc.name, err)
		expect(tc.name+": lifetime", used, tc.own)
		today, err := QueryTodayCostByKey(tc.key.Key)
		must(tc.name, err)
		expect(tc.name+": today", today, tc.own)
		periods, err := QueryPeriodSpendingByAPIKeyIDForTenant(systemTenantID, tc.key.ID)
		must(tc.name, err)
		snapshot, err := QueryAPIKeyQuotaUsageSnapshot(systemTenantID, tc.key.ID)
		must(tc.name, err)
		for _, period := range []quota.Period{quota.PeriodFiveHour, quota.PeriodDay, quota.PeriodWeek, quota.PeriodMonth, quota.PeriodLifetime} {
			expect(tc.name+": limit "+string(period), snapshot.Total.Value(quota.MetricCost, period), tc.own)
			expect(tc.name+": model rule "+string(period), snapshot.MatchedUsage([]string{billedModel}).Value(quota.MetricCost, period), tc.own)
		}
		expect(tc.name+": 5h spending", periods.FiveHour, tc.own)
		expect(tc.name+": month spending", periods.Month, tc.own)

		// The holder's pages, and the price list both sides see.
		holder := LogQueryParams{TenantID: systemTenantID, APIKeys: []string{tc.key.Key}, Days: 1, Billed: true}
		stats, err := QueryStats(holder)
		must(tc.name, err)
		expect(tc.name+": holder's total", stats.TotalCost, tc.own)
		logs, err := QueryLogs(holder)
		must(tc.name, err)
		if len(logs.Items) != 1 || logs.Items[0].BillingRate != nil {
			t.Fatalf("%s: holder's rows = %+v", tc.name, logs.Items)
		}
		expect(tc.name+": holder's row", logs.Items[0].Cost, tc.own)
		chart, err := QueryPublicChartData(tc.key.Key, 7)
		must(tc.name, err)
		expect(tc.name+": holder's chart", chart.Stats.TotalCost, tc.own)
		days, err := QuerySubjectDays(systemTenantID, "", tc.key.ID, "2000-01-01")
		must(tc.name, err)
		expect(tc.name+": holder's day", days[0].Cost, tc.own)
		expect(tc.name+": holder's price", BillingPricingForKey(tc.key.Key).RateAt(quota.BilledModel{Name: billedModel}, time.Time{}), tc.own)
		expect(tc.name+": owner's price", BillingPricingForKeyOwner(tc.key.Key).RateAt(quota.BilledModel{Name: billedModel}, time.Time{}), 0.6)
	}

	// The account is charged and shown its own rate throughout.
	accountAmounts := func(what string, want float64) {
		t.Helper()
		snapshot, err := QueryEndUserQuotaUsageSnapshot(systemTenantID, user)
		must(what, err)
		for _, period := range []quota.Period{quota.PeriodFiveHour, quota.PeriodDay, quota.PeriodMonth, quota.PeriodLifetime} {
			expect(what+": account "+string(period), snapshot.Total.Value(quota.MetricCost, period), want)
		}
		chart, err := QueryPublicChartDataForEndUser(systemTenantID, user, 7)
		must(what, err)
		expect(what+": portal chart", chart.Stats.TotalCost, want)
		shares := 0.0
		for _, point := range chart.APIKeyDistribution {
			shares += point.Cost
		}
		expect(what+": shares of the keys", shares, want)
	}
	accountAmounts("after three requests", 1.8)
	rows, err := QueryLogs(LogQueryParams{TenantID: systemTenantID, EndUserID: user, APIKeyIDs: []string{sold.ID}, Days: 1, Billed: true})
	must("portal rows", err)
	expect("portal row of the sold key", rows.Items[0].Cost, 0.6)
	console, err := QueryStats(LogQueryParams{TenantID: systemTenantID, EndUserID: user, Days: 1})
	must("console", err)
	expect("console total", console.TotalCost, 3)

	charged, err := QueryAccountSpendingByAPIKeyIDsForTenant(systemTenantID, []string{sold.ID, given.ID, usual.ID})
	must("account spending", err)
	if len(charged) != 2 {
		t.Fatalf("account spending = %+v, want only the keys that count something else", charged)
	}
	expect("sold key took from the account", charged[sold.ID].Lifetime, 0.6)
	expect("free key took from the account today", charged[given.ID].Day, 0.6)
	real, err := QueryRealSpendingByAPIKeyIDsForTenant(systemTenantID, []string{sold.ID, given.ID, usual.ID})
	must("real spending", err)
	if len(real) != 3 || real[sold.ID].Lifetime != 1 {
		t.Fatalf("real spending = %+v", real)
	}

	// What is left of the account, by the prices of the key's holder.
	expect("account's $6 to the holder of the sold key", 6*KeyAmountPerAccountDollar(sold.Key), 8)
	expect("to a holder billed nothing", KeyAmountPerAccountDollar(given.Key), 0)
	expect("without a rate", KeyAmountPerAccountDollar(usual.Key), 1)

	// The key's window opens by what the key is billed, the account's by its own.
	var anchors int
	must("anchors", db.QueryRow(`SELECT COUNT(*) FROM period_window_anchors WHERE subject_id IN (?, ?)`, given.ID, user).Scan(&anchors))
	if anchors != 1 {
		t.Fatalf("windows of the free key and its account = %d, want the account's only", anchors)
	}

	// Resets remember the amount of whoever was reset, and a corrected price moves
	// what they remember at that one's rate.
	_, err = ResetPeriodSpendingByAPIKeyIDForTenant(systemTenantID, sold.ID, []quota.Period{quota.PeriodDay, quota.PeriodLifetime}, PeriodSpendingResetActor{Kind: "test"})
	must("reset", err)
	time.Sleep(10 * time.Millisecond)
	request(sold, time.Now().UTC())
	soldAmounts := func(what string, sinceReset, total float64) {
		t.Helper()
		snapshot, err := QueryAPIKeyQuotaUsageSnapshot(systemTenantID, sold.ID)
		must(what, err)
		expect(what+": day since the reset", snapshot.Total.Cost.Day, sinceReset)
		expect(what+": lifetime since the reset", snapshot.Total.Cost.Lifetime, sinceReset)
		expect(what+": month", snapshot.Total.Cost.Month, total)
	}
	soldAmounts("after the reset", 0.8, 1.6)
	priceModel(t, systemTenantID, billedModel, 10, 0, 0)
	runResync(t, systemTenantID, []string{billedModel}, PricingResyncReprice)
	soldAmounts("corrected price", 8, 16)
	accountAmounts("corrected price", 24)

	// Rebuilding the buckets from the logs gives the same amounts.
	must("marker", setProjectionMarker(db, usageRollupBackfillMarker, rollupMarkerPending))
	must("rebuild", runUsageRollupBackfillAtInitDB(db, time.UTC, rollupMarkerDone))
	soldAmounts("rebuilt", 8, 16)
	accountAmounts("rebuilt", 24)

	// A key handed to another account does not take the rate along.
	other := account()
	_, err = db.Exec(`UPDATE api_keys SET end_user_id = ? WHERE id = ?`, other, sold.ID)
	must("hand over", err)
	request(sold, time.Now().UTC())
	expect("handed over: taken from the key", settledKey, 6)
}

// Merging two identities of one AI account moves the key's part with the rest, and
// a node of the previous build writes rows that read like the account's.
func TestOwnerDeltaSurvivesMergesAndOldRows(t *testing.T) {
	initTestUsageDB(t, config.RequestLogStorageConfig{})
	db := getDB()
	for _, subject := range []string{"legacy", "current"} {
		if _, err := db.Exec(`INSERT INTO usage_rollup_buckets (tenant_id, bucket_kind, bucket_start, auth_subject_id, model, cost_total, billed_delta, owner_delta, updated_at)
			VALUES (?, 'lifetime', ?, ?, 'm', 1, -0.4, 0.2, ?)`, systemTenantID, rollupLifetimeStart, subject, time.Now()); err != nil {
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
	var merged float64
	if err := db.QueryRow(`SELECT SUM(` + rollupKeyCostSQL + `) FROM usage_rollup_buckets WHERE auth_subject_id = 'current'`).Scan(&merged); err != nil || math.Abs(merged-1.6) > 1e-9 {
		t.Fatalf("the key's amount after the merge = %v (%v), want 1.6", merged, err)
	}
	if _, err := db.Exec(`INSERT INTO request_logs (tenant_id, timestamp, api_key, model, cost, billing_rate) VALUES (?, ?, 'k', 'm', 1, 0.6)`, systemTenantID, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	var old float64
	if err := db.QueryRow(`SELECT ` + requestLogKeyCostSQL + ` FROM request_logs`).Scan(&old); err != nil || old != 0.6 {
		t.Fatalf("a row without the column = %v (%v), want the account's 0.6", old, err)
	}
}
