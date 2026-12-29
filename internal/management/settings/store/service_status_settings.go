package store

import (
	"context"
	"encoding/json"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/servicestatus"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	log "github.com/sirupsen/logrus"
)

// ServiceStatusSettings reads what a tenant published before the switches moved
// to PortalAccessSettings. Nothing writes the row any more.
type ServiceStatusSettings struct{}

// Load returns the tenant's settings. A row nobody can read counts as "show
// nothing": publishing by mistake is worse than not publishing.
func (ServiceStatusSettings) Load(ctx context.Context, tenantID string) (servicestatus.Settings, int64, error) {
	if !usage.ConfigStoreAvailable() {
		return servicestatus.Settings{}, 0, nil
	}
	payload, version, ok, err := usage.LoadRuntimeSettingForTenantContext(ctx, tenantID, servicestatus.SettingKey)
	if err != nil || !ok {
		return servicestatus.Settings{}, 0, err
	}
	var settings servicestatus.Settings
	if err := json.Unmarshal(payload, &settings); err != nil {
		log.Warnf("service status: the stored settings of tenant %s are unreadable: %v", tenantID, err)
		return servicestatus.Settings{}, version, nil
	}
	return settings, version, nil
}
