package modelcatalog

import (
	"context"

	modelconfigsettings "github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/modelconfig"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// External sync contract:
// - Owner: external model catalog synchronization boundary.
// - Responsibility: surface OpenRouter sync and price refresh state, settings updates, and manual runs.

func (s *Service) OpenRouterModelSyncState() usage.OpenRouterModelSyncState {
	return modelconfigsettings.GetOpenRouterSyncStateForTenant(s.tenantID)
}

func (s *Service) UpdateOpenRouterModelSyncSettings(enabled bool, intervalMinutes int) (usage.OpenRouterModelSyncState, error) {
	return modelconfigsettings.UpdateOpenRouterSyncSettingsForTenant(s.tenantID, enabled, intervalMinutes)
}

func (s *Service) SetPriceRefreshEnabled(enabled bool) (usage.OpenRouterModelSyncState, error) {
	return modelconfigsettings.SetPriceRefreshEnabledForTenant(s.tenantID, enabled)
}

func (s *Service) RefreshPrices(ctx context.Context) (int, usage.OpenRouterModelSyncState, error) {
	return modelconfigsettings.RefreshPricesForTenant(ctx, s.tenantID)
}

func (s *Service) RunOpenRouterModelSync(ctx context.Context) (usage.OpenRouterModelSyncResult, usage.OpenRouterModelSyncState, error) {
	return modelconfigsettings.RunOpenRouterSyncForTenant(ctx, s.tenantID)
}
