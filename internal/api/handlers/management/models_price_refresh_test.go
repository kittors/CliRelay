package management

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

func TestModelPriceRefreshHandlers(t *testing.T) {
	initManagementModelsTestDB(t)
	h := NewHandler(&config.Config{}, "", nil)
	var fail error
	t.Cleanup(usage.SetOpenRouterModelFetcherForTest(func(context.Context) ([]usage.OpenRouterRemoteModel, error) {
		return []usage.OpenRouterRemoteModel{
			{ID: "openai/price-handler-test", Pricing: usage.OpenRouterRemotePricing{Prompt: "0.000002", Completion: "0.000008"}},
			{ID: "openai/not-in-the-catalog", Pricing: usage.OpenRouterRemotePricing{Prompt: "0.000002", Completion: "0.000008"}},
		}, fail
	}))
	if err := usage.UpsertModelConfig(usage.ModelConfigRow{
		ModelID: "price-handler-test", Enabled: true, PricingMode: "token", InputPricePerMillion: 3, OutputPricePerMillion: 12,
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	type response struct {
		Enabled         bool                          `json:"enabled"`
		IntervalMinutes int                           `json:"interval_minutes"`
		PriceRefresh    *usage.ModelPriceRefreshState `json:"price_refresh"`
		Changed         int                           `json:"changed"`
		State           struct {
			PriceRefresh *usage.ModelPriceRefreshState `json:"price_refresh"`
		} `json:"state"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	call := func(method, target, body string, want int) response {
		t.Helper()
		run := h.Models().GetOpenRouterModelSync
		switch method {
		case http.MethodPut:
			run = h.Models().PutOpenRouterModelSync
		case http.MethodPost:
			run = h.Models().PostOpenRouterModelSyncRun
		}
		rec := performModelsRequest(method, target, []byte(body), run)
		if rec.Code != want {
			t.Fatalf("%s %s = %d %s", method, target, rec.Code, rec.Body.String())
		}
		var decoded response
		if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
			t.Fatalf("%s %s: %v", method, target, err)
		}
		return decoded
	}

	if got := call(http.MethodGet, "/model-openrouter-sync", "", http.StatusOK); got.PriceRefresh == nil || !got.PriceRefresh.Enabled || got.PriceRefresh.Changes == nil {
		t.Fatalf("state = %+v", got.PriceRefresh)
	}
	// Each setting is saved without touching the other.
	call(http.MethodPut, "/model-openrouter-sync", `{"enabled":true,"interval_minutes":120}`, http.StatusOK)
	got := call(http.MethodPut, "/model-openrouter-sync", `{"price_refresh_enabled":false}`, http.StatusOK)
	if got.PriceRefresh.Enabled || !got.Enabled || got.IntervalMinutes != 120 {
		t.Fatalf("after turning the refresh off = %+v, %+v", got, got.PriceRefresh)
	}
	got = call(http.MethodPut, "/model-openrouter-sync", `{"enabled":false,"interval_minutes":240}`, http.StatusOK)
	if got.PriceRefresh.Enabled || got.Enabled || got.IntervalMinutes != 240 {
		t.Fatalf("after changing the sync = %+v, %+v", got, got.PriceRefresh)
	}

	got = call(http.MethodPost, "/model-openrouter-sync/run?scope=prices", "", http.StatusOK)
	if got.Changed != 1 || len(got.State.PriceRefresh.Changes) != 1 || got.State.PriceRefresh.Changes[0].Old.Input != 3 {
		t.Fatalf("run = %+v, %+v", got, got.State.PriceRefresh)
	}
	if _, ok := usage.GetModelConfig("not-in-the-catalog"); ok {
		t.Fatal("checking prices added a model")
	}
	rows := performModelsRequest(http.MethodGet, "/model-configs?scope=all", nil, h.Models().GetModelConfigs)
	var list struct {
		Data []struct {
			ID          string `json:"id"`
			PriceLocked *bool  `json:"price_locked"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rows.Body.Bytes(), &list); err != nil {
		t.Fatalf("models: %v", err)
	}
	for _, row := range list.Data {
		if row.ID == "price-handler-test" && (row.PriceLocked == nil || *row.PriceLocked) {
			t.Fatalf("price_locked = %v", row.PriceLocked)
		}
	}

	usage.ResetOpenRouterModelListForTest()
	fail = errors.New("connection refused")
	got = call(http.MethodPost, "/model-openrouter-sync/run?scope=prices", "", http.StatusBadGateway)
	if got.Error.Code == "" || got.State.PriceRefresh.Error == "" {
		t.Fatalf("failed run = %+v, %+v", got, got.State.PriceRefresh)
	}
}
