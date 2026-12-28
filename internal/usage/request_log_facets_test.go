package usage

import (
	"math"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
)

func assertFacetTotal(t *testing.T, facet string, totals map[string]FacetTotal, value string, requests int64, cost float64) {
	t.Helper()
	got, ok := totals[value]
	if !ok {
		t.Fatalf("%s totals = %#v, want an entry for %q", facet, totals, value)
	}
	if got.Requests != requests || math.Abs(got.Cost-cost) > 1e-9 {
		t.Fatalf("%s totals[%q] = %+v, want %d requests costing %v", facet, value, got, requests, cost)
	}
}

// The panel ranks keys, models, channels and clients by requests or by cost, so
// every one of those facets has to say both for each of its values.
func TestQueryFiltersForLogsTotalsRequestsAndCost(t *testing.T) {
	initTestUsageDB(t, config.RequestLogStorageConfig{})
	registerTestAPIKey(t, "key-many", "sk-many-secret-01", "Many")
	registerTestAPIKey(t, "key-dear", "sk-dear-secret-02", "Dear")
	// Per million tokens, so one request of a million input tokens costs the price.
	if err := UpsertModelPricing("cheap", 1, 1, 0); err != nil {
		t.Fatalf("UpsertModelPricing(cheap): %v", err)
	}
	if err := UpsertModelPricing("dear", 40, 40, 0); err != nil {
		t.Fatalf("UpsertModelPricing(dear): %v", err)
	}

	now := time.Now().UTC()
	insert := func(secret, id, model, channel, authIndex, client string) {
		t.Helper()
		InsertRequestLog(RequestLogEntry{
			APIKey: secret, APIKeyID: id, Model: model, Source: "codex",
			ChannelName: channel, AuthIndex: authIndex, ClientName: client, Timestamp: now,
			Tokens: TokenStats{InputTokens: 1_000_000, TotalTokens: 1_000_000},
		})
	}
	insert("sk-many-secret-01", "key-many", "cheap", "East", "auth-east", "curl")
	insert("sk-many-secret-01", "key-many", "cheap", "East", "auth-east", "curl")
	insert("sk-many-secret-01", "key-many", "cheap", "East", "auth-east", "")
	insert("sk-dear-secret-02", "key-dear", "dear", "West", "auth-west", "codex-cli")

	filters, err := QueryFiltersForLogs(LogQueryParams{Days: 7})
	if err != nil {
		t.Fatalf("QueryFiltersForLogs: %v", err)
	}
	assertFacetTotal(t, "key", filters.Totals.APIKeyIDs, "key-many", 3, 3)
	assertFacetTotal(t, "key", filters.Totals.APIKeyIDs, "key-dear", 1, 40)
	assertFacetTotal(t, "model", filters.Totals.Models, "cheap", 3, 3)
	assertFacetTotal(t, "model", filters.Totals.Models, "dear", 1, 40)
	assertFacetTotal(t, "client", filters.Totals.ClientNames, "curl", 2, 2)
	assertFacetTotal(t, "client", filters.Totals.ClientNames, ClientNameUnknown, 1, 1)
	for _, option := range filters.ChannelOptions {
		want := map[string]FacetTotal{"East": {Requests: 3, Cost: 3}, "West": {Requests: 1, Cost: 40}}[option.Label]
		assertFacetTotal(t, "channel", filters.Totals.Channels, option.Value, want.Requests, want.Cost)
	}
	if len(filters.ChannelOptions) != 2 {
		t.Fatalf("channel options = %#v, want East and West", filters.ChannelOptions)
	}

	// A facet keeps listing its own values and follows every other filter.
	narrowed, err := QueryFiltersForLogs(LogQueryParams{Days: 7, Models: []string{"dear"}})
	if err != nil {
		t.Fatalf("QueryFiltersForLogs(dear): %v", err)
	}
	if _, listed := narrowed.Totals.APIKeyIDs["key-many"]; listed {
		t.Fatalf("key totals = %#v, want only the key that used the selected model", narrowed.Totals.APIKeyIDs)
	}
	assertFacetTotal(t, "model", narrowed.Totals.Models, "cheap", 3, 3)
}
