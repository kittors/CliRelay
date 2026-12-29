package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/configsync"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/servicestatus"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	log "github.com/sirupsen/logrus"
)

// serviceStatusAttempts bounds how often an update is applied again on top of a
// concurrent one.
const serviceStatusAttempts = 4

// ErrServiceStatusNotPersistent is returned when there is no database to keep
// the settings in.
var ErrServiceStatusNotPersistent = errors.New("the service status settings cannot be saved: no settings store is attached")

// ServiceStatusSettings stores a tenant's notice to its portal users as a
// runtime_settings row of that tenant.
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
		log.Warnf("service status: the stored settings of tenant %s are unreadable and will be replaced by the next save: %v", tenantID, err)
		return servicestatus.Settings{}, version, nil
	}
	return settings, version, nil
}

// Update applies change on top of what is stored, again if someone else saved in
// between: each field is a decision of its own, so two people changing different
// ones do not conflict.
func (s ServiceStatusSettings) Update(ctx context.Context, tenantID string, change func(servicestatus.Settings) (servicestatus.Settings, error)) (servicestatus.Settings, error) {
	if !usage.ConfigStoreAvailable() {
		return servicestatus.Settings{}, ErrServiceStatusNotPersistent
	}
	var lastErr error
	for range serviceStatusAttempts {
		current, version, err := s.Load(ctx, tenantID)
		if err != nil {
			return servicestatus.Settings{}, err
		}
		next, err := change(current)
		if err != nil {
			return servicestatus.Settings{}, err
		}
		if _, lastErr = usage.CompareAndSwapRuntimeSetting(ctx, tenantID, servicestatus.SettingKey, next, version); lastErr == nil {
			return next, nil
		}
		if !errors.Is(lastErr, configsync.ErrVersionConflict) {
			return servicestatus.Settings{}, lastErr
		}
	}
	return servicestatus.Settings{}, lastErr
}
