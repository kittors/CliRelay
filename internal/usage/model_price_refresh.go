package usage

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
)

// The price refresh keeps catalog prices current. The full OpenRouter sync also
// adds and renames models, so many operators leave it off, and where it is on it
// runs once a day: a price change reached new requests a day late or never. The
// refresh only moves prices, runs every half hour and is on by default.
//
//   - It changes token prices of rows that have one. Rows billed per call keep
//     the price they have, and rows without a price are the autofill's.
//   - A price an operator set (PriceLocked) stays.
//   - It never makes a priced model free, and a price that moves more than
//     tenfold must still be listed an hour later before it is taken.
//   - It does not touch the cost of requests already logged: they were billed at
//     the price of their time.

const (
	modelPriceRefreshInterval = 30 * time.Minute
	// A failed fetch is tried again soon rather than after the whole interval.
	modelPriceRefreshRetry = 5 * time.Minute
	// Manual checks close together share one fetch.
	modelPriceRefreshManualTTL = time.Minute

	modelPriceJumpRatio   = 10
	modelPriceJumpConfirm = time.Hour
	modelPriceChangesKept = 100
)

// ErrModelPriceRefreshRunning means the tenant's prices are being checked already.
var ErrModelPriceRefreshRunning = errors.New("usage: model price refresh already running")

// ModelPricePoint is a token price in USD per million tokens.
type ModelPricePoint struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cache_read"`
	CacheWrite float64 `json:"cache_write"`
}

// ModelPriceChange is one price the refresh replaced.
type ModelPriceChange struct {
	ModelID string          `json:"model_id"`
	At      string          `json:"at"`
	Old     ModelPricePoint `json:"old"`
	New     ModelPricePoint `json:"new"`
}

func modelPricePoint(row ModelConfigRow) ModelPricePoint {
	price := ModelPricePoint{
		Input:      row.InputPricePerMillion,
		Output:     row.OutputPricePerMillion,
		CacheRead:  row.CacheReadPricePerMillion,
		CacheWrite: row.CacheWritePricePerMillion,
	}
	if price.CacheRead == 0 {
		price.CacheRead = row.CachedPricePerMillion
	}
	return price
}

// SameModelPrice reports whether two rows bill the same. Panels round what they
// show and send the resolved cache prices back, so the comparison allows for both.
func SameModelPrice(a, b ModelConfigRow) bool {
	if normalizePricingMode(a.PricingMode) != normalizePricingMode(b.PricingMode) {
		return false
	}
	readA, writeA := resolveCachePrices(a.CachedPricePerMillion, a.CacheReadPricePerMillion, a.CacheWritePricePerMillion, 0)
	readB, writeB := resolveCachePrices(b.CachedPricePerMillion, b.CacheReadPricePerMillion, b.CacheWritePricePerMillion, 0)
	same := func(x, y float64) bool { return math.Abs(x-y) < 1e-6 }
	return same(a.InputPricePerMillion, b.InputPricePerMillion) && same(a.OutputPricePerMillion, b.OutputPricePerMillion) &&
		same(readA, readB) && same(writeA, writeB) && same(a.PricePerCall, b.PricePerCall)
}

// openRouterListedPrice is the highest price the listings of one model carry,
// per field, the rule the full sync's variant merge uses.
func openRouterListedPrice(listings []OpenRouterRemoteModel) ModelPricePoint {
	var price ModelPricePoint
	for _, listing := range listings {
		price.Input = max(price.Input, openRouterPricePerMillion(listing.Pricing.Prompt))
		price.Output = max(price.Output, openRouterPricePerMillion(listing.Pricing.Completion))
		price.CacheRead = max(price.CacheRead, openRouterPricePerMillion(listing.Pricing.InputCacheRead))
		price.CacheWrite = max(price.CacheWrite, openRouterPricePerMillion(listing.Pricing.InputCacheWrite))
	}
	return price
}

// openRouterPriceRow writes price into row the way the full sync does: a cache
// price the listing leaves out does not clear the one the row has.
func openRouterPriceRow(row ModelConfigRow, price ModelPricePoint) ModelConfigRow {
	row.InputPricePerMillion = price.Input
	row.OutputPricePerMillion = price.Output
	row.CachedPricePerMillion = price.CacheRead
	if price.CacheRead > 0 {
		row.CacheReadPricePerMillion = price.CacheRead
	}
	if price.CacheWrite > 0 {
		row.CacheWritePricePerMillion = price.CacheWrite
	}
	return row
}

// modelPriceListings finds the listings that price a catalog row.
type modelPriceListings struct {
	exact map[string][]OpenRouterRemoteModel // by the ID the sync gives the row
	group map[string][]OpenRouterRemoteModel // by the ID without a date suffix
}

func newModelPriceListings(models []OpenRouterRemoteModel) modelPriceListings {
	listings := modelPriceListings{exact: autofillRemoteIndex(models), group: map[string][]OpenRouterRemoteModel{}}
	for _, model := range models {
		if key := strings.ToLower(strings.TrimSpace(openRouterCanonicalGroupID(model.ID))); key != "" {
			listings.group[key] = append(listings.group[key], model)
		}
	}
	return listings
}

func (l modelPriceListings) forModel(modelID string) []OpenRouterRemoteModel {
	id := strings.ToLower(strings.TrimSpace(modelID))
	if group := l.group[id]; len(group) > 0 {
		return group
	}
	if exact := l.exact[id]; len(exact) > 0 {
		return exact
	}
	// The same model under a subscription prefix, or under a dated ID that has no
	// listing of its own: the sync prices both from the base model.
	base := id
	for _, prefix := range []string{"cline-pass/", "ollama/"} {
		base = strings.TrimPrefix(base, prefix)
	}
	base = openRouterStripDateSuffix(base)
	if base == id {
		return nil
	}
	if exact := l.exact[base]; len(exact) > 0 {
		return exact
	}
	return l.group[base]
}

// refreshedModelPrice is row at its listed price; ok is false when there is
// nothing to change or the refresh has no say in this row.
func (l modelPriceListings) refreshedModelPrice(row ModelConfigRow) (ModelConfigRow, bool) {
	if row.PriceLocked || !row.Enabled || normalizePricingMode(row.PricingMode) != "token" ||
		!hasEffectiveModelPricing(row) || openRouterIsImageGenerationRow(row) {
		return ModelConfigRow{}, false
	}
	price := openRouterListedPrice(l.forModel(row.ModelID))
	if price.Input == 0 && price.Output == 0 {
		return ModelConfigRow{}, false
	}
	next := openRouterPriceRow(row, price)
	return next, !samePricing(row, next)
}

func modelPriceJumped(before, after ModelPricePoint) bool {
	far := func(a, b float64) bool {
		if a == 0 {
			return false
		}
		return b == 0 || b/a > modelPriceJumpRatio || a/b > modelPriceJumpRatio
	}
	return far(before.Input, after.Input) || far(before.Output, after.Output)
}

// modelPriceJumpWatch holds back prices that move more than tenfold until they
// have been listed for an hour. It lives in memory: after a restart or a leader
// change the hour starts again.
type modelPriceJumpWatch struct {
	mu   sync.Mutex
	seen map[string]modelPriceJump
}

type modelPriceJump struct {
	price ModelPricePoint
	since time.Time
}

var modelPriceJumps = &modelPriceJumpWatch{seen: map[string]modelPriceJump{}}

func (w *modelPriceJumpWatch) allow(tenantID, modelID string, before, after ModelPricePoint, now time.Time) bool {
	key := tenantID + "\x00" + modelID
	w.mu.Lock()
	defer w.mu.Unlock()
	if !modelPriceJumped(before, after) {
		delete(w.seen, key)
		return true
	}
	pending, ok := w.seen[key]
	if !ok || pending.price.Input != after.Input || pending.price.Output != after.Output {
		w.seen[key] = modelPriceJump{price: after, since: now}
		log.Infof("usage: model price refresh holds %s for tenant %s: %.6g/%.6g to %.6g/%.6g", modelID, tenantID,
			before.Input, before.Output, after.Input, after.Output)
		return false
	}
	if now.Sub(pending.since) < modelPriceJumpConfirm {
		return false
	}
	delete(w.seen, key)
	return true
}

func (w *modelPriceJumpWatch) reset() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seen = map[string]modelPriceJump{}
}

var modelPriceRefreshRunning sync.Map

// refreshTenantModelPrices moves the tenant's own rows to their listed prices
// and records the outcome. It returns how many rows changed.
func refreshTenantModelPrices(ctx context.Context, tenantID string, listings modelPriceListings, now time.Time) (int, error) {
	tenantID = normalizeTenantID(tenantID)
	if _, running := modelPriceRefreshRunning.LoadOrStore(tenantID, struct{}{}); running {
		return 0, ErrModelPriceRefreshRunning
	}
	defer modelPriceRefreshRunning.Delete(tenantID)

	updates := make([]modelPriceUpdate, 0)
	for _, row := range modelConfigStoreForTenant(tenantID).ListModelConfigs() {
		next, ok := listings.refreshedModelPrice(row)
		if !ok || !modelPriceJumps.allow(tenantID, row.ModelID, modelPricePoint(row), modelPricePoint(next), now) {
			continue
		}
		updates = append(updates, modelPriceUpdate{before: row, after: next})
	}
	applied, err := writeModelPrices(ctx, tenantID, updates, now)
	if len(applied) > 0 {
		ReloadPricingCache()
	}
	recordModelPriceRefresh(tenantID, modelPriceChanges(applied, now), err, now)
	return len(applied), err
}

// modelPriceChanges lists the updates worth showing. Filling in a cache price
// the row never had is not a price change.
func modelPriceChanges(updates []modelPriceUpdate, now time.Time) []ModelPriceChange {
	changes := make([]ModelPriceChange, 0, len(updates))
	for _, update := range updates {
		before, after := modelPricePoint(update.before), modelPricePoint(update.after)
		if before.Input == after.Input && before.Output == after.Output &&
			(before.CacheRead == 0 || before.CacheRead == after.CacheRead) {
			continue
		}
		changes = append(changes, ModelPriceChange{
			ModelID: update.after.ModelID,
			At:      now.UTC().Format(time.RFC3339),
			Old:     before,
			New:     after,
		})
	}
	sortModelPriceChanges(changes)
	return changes
}

// sortModelPriceChanges puts the newest first, one check's changes by name.
func sortModelPriceChanges(changes []ModelPriceChange) {
	sort.SliceStable(changes, func(i, j int) bool {
		if changes[i].At != changes[j].At {
			return changes[i].At > changes[j].At
		}
		return changes[i].ModelID < changes[j].ModelID
	})
}

// runModelPriceRefresh refreshes every tenant that has the refresh on. The
// worker calls it on the cluster leader; an error asks for an early retry.
func runModelPriceRefresh(ctx context.Context, now time.Time) error {
	tenants, err := modelPriceRefreshTenants()
	if err != nil {
		return err
	}
	if len(tenants) == 0 {
		return nil
	}
	remote, err := openRouterModelList(ctx, now, modelCatalogAutofillListTTL)
	if err == nil && len(remote) == 0 {
		err = errors.New("usage: OpenRouter listed no models")
	}
	if err != nil {
		for _, tenantID := range tenants {
			recordModelPriceRefresh(tenantID, nil, err, now)
		}
		return err
	}
	listings := newModelPriceListings(remote)
	var failed error
	for _, tenantID := range tenants {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		changed, err := refreshTenantModelPrices(ctx, tenantID, listings, now)
		if err != nil && !errors.Is(err, ErrModelPriceRefreshRunning) {
			failed = fmt.Errorf("tenant %s: %w", tenantID, err)
			continue
		}
		if changed > 0 {
			log.Infof("usage: model price refresh updated %d models for tenant %s", changed, tenantID)
		}
	}
	return failed
}

// RefreshModelPricesForTenant checks the tenant's prices now, whatever its
// setting. It returns how many rows changed.
func RefreshModelPricesForTenant(ctx context.Context, tenantID string) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	now := time.Now()
	remote, err := openRouterModelList(ctx, now, modelPriceRefreshManualTTL)
	if err == nil && len(remote) == 0 {
		err = errors.New("usage: OpenRouter listed no models")
	}
	if err != nil {
		recordModelPriceRefresh(tenantID, nil, err, now)
		return 0, err
	}
	return refreshTenantModelPrices(ctx, tenantID, newModelPriceListings(remote), now)
}
