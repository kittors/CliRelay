package usage

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func initModelPriceRefreshTestDB(t *testing.T) {
	t.Helper()
	initPricingResyncTestDB(t)
	modelPriceJumps.reset()
	t.Cleanup(modelPriceJumps.reset)
}

func refreshPrices(t *testing.T, now time.Time) {
	t.Helper()
	ResetOpenRouterModelListForTest()
	if err := runModelPriceRefresh(context.Background(), now); err != nil {
		t.Fatalf("refresh: %v", err)
	}
}

func catalogPrice(t *testing.T, tenantID, modelID string) ModelPricePoint {
	t.Helper()
	row, ok := modelConfigStoreForTenant(tenantID).GetModelConfig(modelID)
	if !ok {
		t.Fatalf("no row %s", modelID)
	}
	return modelPricePoint(row)
}

func TestPriceRefreshMovesPricesToWhatIsListedNow(t *testing.T) {
	initModelPriceRefreshTestDB(t)
	useOpenRouterListing(t, listing("openai/moved", "0.0000015", "0.000008"), listing("openai/steady", "0.000001", "0.000004"))
	priceModel(t, systemTenantID, "moved", 2, 10, 0.3)
	priceModel(t, systemTenantID, "steady", 1, 4, 0.2)
	refreshPrices(t, time.Now())

	want := ModelPricePoint{Input: 1.5, Output: 8, CacheRead: 0.2}
	if got := catalogPrice(t, systemTenantID, "moved"); got != want {
		t.Fatalf("catalog price = %+v, want %+v", got, want)
	}
	// Requests are billed from the price table, also for tenants that inherit it.
	if billed, ok := GetModelPricingForTenant(resyncTenant, "moved"); !ok || billed.InputPricePerMillion != 1.5 || billed.OutputPricePerMillion != 8 {
		t.Fatalf("billed price = %+v (found %v)", billed, ok)
	}
	state := GetModelPriceRefreshStateForTenant(systemTenantID)
	if !state.Enabled || state.CheckedAt == "" || state.Error != "" || state.IntervalMinutes != 30 {
		t.Fatalf("state = %+v", state)
	}
	if len(state.Changes) != 1 || state.Changes[0].ModelID != "moved" || state.Changes[0].Old.Input != 2 || state.Changes[0].New != want {
		t.Fatalf("changes = %+v", state.Changes)
	}
	// A tenant without a row of its own sees the change it is billed by; one with
	// its own row does not.
	if inherited := GetModelPriceRefreshStateForTenant(resyncTenant); len(inherited.Changes) != 1 || inherited.CheckedAt == "" {
		t.Fatalf("inherited state = %+v", inherited)
	}
	priceModel(t, otherTenant, "moved", 7, 7, 0)
	if own := GetModelPriceRefreshStateForTenant(otherTenant); len(own.Changes) != 0 {
		t.Fatalf("own state = %+v", own)
	}
}

func TestPriceRefreshLeavesRowsItHasNoSayIn(t *testing.T) {
	initModelPriceRefreshTestDB(t)
	useOpenRouterListing(t,
		listing("openai/by-hand", "0.000005", "0.00002"), listing("openai/per-call", "0.000005", "0.00002"),
		listing("openai/switched-off", "0.000005", "0.00002"), listing("openai/no-price", "0.000005", "0.00002"),
		listing("openai/now-free", "0", "0"))
	for _, row := range []ModelConfigRow{
		{ModelID: "by-hand", Enabled: true, PricingMode: "token", InputPricePerMillion: 3, OutputPricePerMillion: 9, PriceLocked: true},
		{ModelID: "per-call", Enabled: true, PricingMode: "call", PricePerCall: 0.5},
		{ModelID: "switched-off", PricingMode: "token", InputPricePerMillion: 3, OutputPricePerMillion: 9},
		{ModelID: "no-price", Enabled: true, PricingMode: "token"},
		{ModelID: "now-free", Enabled: true, PricingMode: "token", InputPricePerMillion: 3, OutputPricePerMillion: 9},
		{ModelID: "not-listed", Enabled: true, PricingMode: "token", InputPricePerMillion: 3, OutputPricePerMillion: 9},
	} {
		if err := UpsertModelConfigForTenant(systemTenantID, row); err != nil {
			t.Fatalf("%s: %v", row.ModelID, err)
		}
	}
	now := time.Now()
	refreshPrices(t, now)
	refreshPrices(t, now.Add(2*modelPriceJumpConfirm))

	for _, id := range []string{"by-hand", "switched-off", "now-free", "not-listed"} {
		if got := catalogPrice(t, systemTenantID, id); got.Input != 3 || got.Output != 9 {
			t.Errorf("%s = %+v", id, got)
		}
	}
	if row, _ := modelConfigStoreForTenant(systemTenantID).GetModelConfig("per-call"); row.PricingMode != "call" || row.PricePerCall != 0.5 || row.InputPricePerMillion != 0 {
		t.Errorf("per-call = %+v", row)
	}
	if got := catalogPrice(t, systemTenantID, "no-price"); got != (ModelPricePoint{}) {
		t.Errorf("no-price = %+v", got)
	}
	if changes := GetModelPriceRefreshStateForTenant(systemTenantID).Changes; len(changes) != 0 {
		t.Errorf("changes = %+v", changes)
	}
}

func TestPriceRefreshFindsTheListingOfWrappedAndDatedModels(t *testing.T) {
	initModelPriceRefreshTestDB(t)
	useOpenRouterListing(t,
		listing("deepseek/wrapped-v9", "0.000002", "0.000006"), listing("openai/dated-pro", "0.000003", "0.000012"),
		// Listed under dates only: the base model takes the highest of them.
		listing("qwen/only-dated-2026-05-01", "0.000001", "0.000002"), listing("qwen/only-dated-2026-07-01", "0.0000015", "0.000003"))
	for _, id := range []string{"cline-pass/wrapped-v9", "ollama/wrapped-v9", "dated-pro-2026-03-05", "only-dated"} {
		priceModel(t, systemTenantID, id, 1.2, 2.5, 0.1)
	}
	refreshPrices(t, time.Now())
	for id, want := range map[string]ModelPricePoint{
		"cline-pass/wrapped-v9": {Input: 2, Output: 6, CacheRead: 0.2},
		"ollama/wrapped-v9":     {Input: 2, Output: 6, CacheRead: 0.2},
		"dated-pro-2026-03-05":  {Input: 3, Output: 12, CacheRead: 0.2},
		"only-dated":            {Input: 1.5, Output: 3, CacheRead: 0.2},
	} {
		if got := catalogPrice(t, systemTenantID, id); got != want {
			t.Errorf("%s = %+v, want %+v", id, got, want)
		}
	}
}

func TestPriceRefreshWaitsForAnImplausiblePriceToLast(t *testing.T) {
	initModelPriceRefreshTestDB(t)
	useOpenRouterListing(t, listing("openai/leaps", "0.00005", "0.0002"))
	priceModel(t, systemTenantID, "leaps", 1, 4, 0.2)
	start := time.Now()
	refreshPrices(t, start)
	refreshPrices(t, start.Add(modelPriceRefreshInterval))
	if got := catalogPrice(t, systemTenantID, "leaps"); got.Input != 1 {
		t.Fatalf("took a fiftyfold price after half an hour: %+v", got)
	}
	// The listing recovers and leaps again: the hour starts over.
	useOpenRouterListing(t, listing("openai/leaps", "0.000001", "0.000004"))
	refreshPrices(t, start.Add(45*time.Minute))
	useOpenRouterListing(t, listing("openai/leaps", "0.00005", "0.0002"))
	refreshPrices(t, start.Add(modelPriceJumpConfirm))
	if got := catalogPrice(t, systemTenantID, "leaps"); got.Input != 1 {
		t.Fatalf("counted the time before the listing recovered: %+v", got)
	}
	refreshPrices(t, start.Add(2*modelPriceJumpConfirm))
	if got := catalogPrice(t, systemTenantID, "leaps"); got.Input != 50 || got.Output != 200 {
		t.Fatalf("never took a price listed for an hour: %+v", got)
	}
}

func TestPriceRefreshIsOnUntilATenantTurnsItOff(t *testing.T) {
	initModelPriceRefreshTestDB(t)
	useOpenRouterListing(t, listing("openai/per-tenant", "0.000002", "0.000008"))
	priceModel(t, resyncTenant, "per-tenant", 1, 4, 0.2)
	priceModel(t, otherTenant, "per-tenant", 1, 4, 0.2)
	if err := SetModelPriceRefreshEnabledForTenant(otherTenant, false); err != nil {
		t.Fatalf("turn off: %v", err)
	}
	refreshPrices(t, time.Now())
	if got := catalogPrice(t, resyncTenant, "per-tenant"); got.Input != 2 {
		t.Errorf("tenant that never chose = %+v", got)
	}
	if got := catalogPrice(t, otherTenant, "per-tenant"); got.Input != 1 {
		t.Errorf("tenant that turned it off = %+v", got)
	}
	if GetModelPriceRefreshStateForTenant(otherTenant).Enabled {
		t.Error("the setting does not read back as off")
	}
	// Checking by hand works either way.
	if changed, err := RefreshModelPricesForTenant(context.Background(), otherTenant); err != nil || changed != 1 {
		t.Errorf("manual check changed %d: %v", changed, err)
	}
	// Turning the full sync on or off does not touch it.
	if _, err := UpdateOpenRouterModelSyncSettingsForTenant(otherTenant, true, 120); err != nil {
		t.Fatalf("sync settings: %v", err)
	}
	if GetModelPriceRefreshStateForTenant(otherTenant).Enabled {
		t.Error("the full sync's settings turned the price refresh on")
	}
}

func TestPriceRefreshReportsAFailureAndTriesAgainSoon(t *testing.T) {
	initModelPriceRefreshTestDB(t)
	priceModel(t, systemTenantID, "later", 1, 4, 0.2)
	calls := 0
	var fail error
	t.Cleanup(SetOpenRouterModelFetcherForTest(func(context.Context) ([]OpenRouterRemoteModel, error) {
		calls++
		return []OpenRouterRemoteModel{listing("openai/later", "0.000002", "0.000008")}, fail
	}))
	worker := &pricingResyncWorkerState{reconciled: map[string]int64{}}
	start := time.Now()
	worker.tick(context.Background(), start)
	checked := GetModelPriceRefreshStateForTenant(systemTenantID).CheckedAt
	if calls != 1 || checked == "" {
		t.Fatalf("first pass: %d fetches, checked %q", calls, checked)
	}
	worker.tick(context.Background(), start.Add(modelPriceRefreshInterval-time.Minute))
	if calls != 1 {
		t.Fatalf("fetched again after %d calls before the interval was over", calls)
	}
	fail = errors.New("connection refused")
	at := start.Add(modelPriceRefreshInterval)
	worker.tick(context.Background(), at)
	state := GetModelPriceRefreshStateForTenant(systemTenantID)
	if !strings.Contains(state.Error, "connection refused") || state.CheckedAt != checked || len(state.Changes) != 1 {
		t.Fatalf("state after a failure = %+v", state)
	}
	fail = nil
	worker.tick(context.Background(), at.Add(modelPriceRefreshRetry))
	if state := GetModelPriceRefreshStateForTenant(systemTenantID); state.Error != "" || state.CheckedAt == checked {
		t.Fatalf("state after the retry = %+v", state)
	}
}

func TestPriceWriteLosesToAnEditMadeMeanwhile(t *testing.T) {
	initModelPriceRefreshTestDB(t)
	priceModel(t, systemTenantID, "edited", 1, 4, 0.2)
	priceModel(t, systemTenantID, "locked", 1, 4, 0.2)
	store := modelConfigStoreForTenant(systemTenantID)
	updates := make([]modelPriceUpdate, 0, 2)
	for _, id := range []string{"edited", "locked"} {
		row, _ := store.GetModelConfig(id)
		updates = append(updates, modelPriceUpdate{before: row, after: openRouterPriceRow(row, ModelPricePoint{Input: 2, Output: 8})})
	}
	priceModel(t, systemTenantID, "edited", 6, 6, 0.2)
	if err := LockModelPricesForTenant(systemTenantID, []string{"locked"}); err != nil {
		t.Fatalf("lock: %v", err)
	}
	applied, err := writeModelPrices(context.Background(), systemTenantID, updates, time.Now())
	if err != nil || len(applied) != 0 {
		t.Fatalf("applied %d: %v", len(applied), err)
	}
	if got := catalogPrice(t, systemTenantID, "edited"); got.Input != 6 {
		t.Errorf("edited = %+v", got)
	}
	if got := catalogPrice(t, systemTenantID, "locked"); got.Input != 1 {
		t.Errorf("locked = %+v", got)
	}
}

func TestOpenRouterSyncKeepsAPriceSetByHand(t *testing.T) {
	initModelPriceRefreshTestDB(t)
	for _, row := range []ModelConfigRow{
		{ModelID: "hand-priced", Enabled: true, PricingMode: "token", InputPricePerMillion: 3, OutputPricePerMillion: 9, Source: "seed", PriceLocked: true},
		{ModelID: "hand-per-call", Enabled: true, PricingMode: "call", PricePerCall: 0.5, Source: "seed", PriceLocked: true},
	} {
		if err := UpsertModelConfigForTenant(systemTenantID, row); err != nil {
			t.Fatalf("%s: %v", row.ModelID, err)
		}
	}
	if _, err := SyncOpenRouterModelList(context.Background(), []OpenRouterRemoteModel{
		listing("openai/hand-priced", "0.000005", "0.00002"), listing("openai/hand-per-call", "0.000005", "0.00002"),
	}); err != nil {
		t.Fatalf("sync: %v", err)
	}
	store := modelConfigStoreForTenant(systemTenantID)
	if row, _ := store.GetModelConfig("hand-priced"); row.InputPricePerMillion != 3 || row.OutputPricePerMillion != 9 || !row.PriceLocked || row.ContextLength != 400_000 {
		t.Errorf("hand-priced = %+v", row)
	}
	if row, _ := store.GetModelConfig("hand-per-call"); row.PricingMode != "call" || row.PricePerCall != 0.5 || row.InputPricePerMillion != 0 || !row.PriceLocked {
		t.Errorf("hand-per-call = %+v", row)
	}
}

// The merge used to start from the row's own price, so a model listed under
// dates only could get dearer but never cheaper.
func TestOpenRouterSyncLowersAPriceListedUnderDatesOnly(t *testing.T) {
	initModelPriceRefreshTestDB(t)
	seedBaseModelForTest(t, "dates-only", "qwen")
	for _, price := range []string{"0.000004", "0.000002"} {
		if _, err := SyncOpenRouterModelList(context.Background(), []OpenRouterRemoteModel{
			listing("qwen/dates-only-2026-05-01", price, "0.000008"),
		}); err != nil {
			t.Fatalf("sync: %v", err)
		}
	}
	if got := catalogPrice(t, systemTenantID, "dates-only"); got.Input != 2 || got.Output != 8 {
		t.Fatalf("price = %+v", got)
	}
}

func TestOpenRouterSyncRetriesAFailedRunBeforeTheInterval(t *testing.T) {
	now := time.Now().UTC()
	state := OpenRouterModelSyncState{Enabled: true, IntervalMinutes: 24 * 60, LastSyncAt: now.Add(-20 * time.Minute).Format(time.RFC3339)}
	if isOpenRouterModelSyncDue(state, now) {
		t.Fatal("a run that worked is due again after 20 minutes")
	}
	state.LastError = "timeout"
	if !isOpenRouterModelSyncDue(state, now) {
		t.Fatal("a failed run waits for the whole interval")
	}
	if isOpenRouterModelSyncDue(state, now.Add(-10*time.Minute)) {
		t.Fatal("a failed run is repeated without a pause")
	}
}

func TestOpenRouterListGoesThroughTheGlobalProxyThenDirect(t *testing.T) {
	served := map[string]int{}
	handler := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			served[name]++
			_, _ = w.Write([]byte(`{"data":[{"id":"openai/` + name + `"}]}`))
		}
	}
	direct := httptest.NewServer(handler("direct"))
	defer direct.Close()
	proxy := httptest.NewServer(handler("proxied"))
	previous := openRouterModelsURL
	openRouterModelsURL = direct.URL
	t.Cleanup(func() {
		openRouterModelsURL = previous
		SetOpenRouterProxyURL("")
	})
	fetch := func() string {
		t.Helper()
		models, err := fetchOpenRouterModels(context.Background())
		if err != nil || len(models) != 1 {
			t.Fatalf("fetch: %v, %v", models, err)
		}
		return models[0].ID
	}
	SetOpenRouterProxyURL(proxy.URL)
	if got := fetch(); got != "openai/proxied" {
		t.Fatalf("with a proxy = %s", got)
	}
	proxy.Close()
	if got := fetch(); got != "openai/direct" {
		t.Fatalf("with a dead proxy = %s", got)
	}
	SetOpenRouterProxyURL("")
	if got := fetch(); got != "openai/direct" || served["proxied"] != 1 {
		t.Fatalf("without a proxy = %s, served %v", got, served)
	}
}
