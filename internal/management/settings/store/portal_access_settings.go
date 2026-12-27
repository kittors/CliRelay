package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/configsync"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalaccess"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// ErrPortalAccessNotPersistent is returned when there is no database to keep
// the settings in.
var ErrPortalAccessNotPersistent = errors.New("the portal access settings cannot be saved: no settings store is attached")

// PortalAccessSettings stores which portal features a tenant gives to whom, as
// a runtime_settings row of that tenant.
type PortalAccessSettings struct{}

// Load returns the tenant's settings. Unlike what a tenant publishes, a row
// nobody can read is an error: the settings may be withholding something, and
// falling back to the defaults would hand it out.
func (PortalAccessSettings) Load(ctx context.Context, tenantID string) (portalaccess.Settings, int64, error) {
	if !usage.ConfigStoreAvailable() {
		return portalaccess.Settings{}, 0, nil
	}
	payload, version, ok, err := usage.LoadRuntimeSettingForTenantContext(ctx, tenantID, portalaccess.SettingKey)
	if err != nil || !ok {
		return portalaccess.Settings{}, 0, err
	}
	var settings portalaccess.Settings
	if err := json.Unmarshal(payload, &settings); err != nil {
		return portalaccess.Settings{}, version, err
	}
	return settings, version, nil
}

// Update applies change on top of what is stored, again if someone else saved in
// between: each switch is a decision of its own.
func (s PortalAccessSettings) Update(ctx context.Context, tenantID string, change func(portalaccess.Settings) (portalaccess.Settings, error)) (portalaccess.Settings, error) {
	if !usage.ConfigStoreAvailable() {
		return portalaccess.Settings{}, ErrPortalAccessNotPersistent
	}
	var lastErr error
	for range serviceStatusAttempts {
		current, version, err := s.Load(ctx, tenantID)
		if err != nil && version == 0 {
			return portalaccess.Settings{}, err
		}
		next, err := change(current)
		if err != nil {
			return portalaccess.Settings{}, err
		}
		if _, lastErr = usage.CompareAndSwapRuntimeSetting(ctx, tenantID, portalaccess.SettingKey, next, version); lastErr == nil {
			return next, nil
		}
		if !errors.Is(lastErr, configsync.ErrVersionConflict) {
			return portalaccess.Settings{}, lastErr
		}
	}
	return portalaccess.Settings{}, lastErr
}

// AnyTenantAllows reports whether some tenant gives feature to at least one of
// its users.
func (PortalAccessSettings) AnyTenantAllows(ctx context.Context, feature portalaccess.Feature) (bool, error) {
	payloads, err := usage.RuntimeSettingPayloadsByKeyContext(ctx, portalaccess.SettingKey)
	if err != nil {
		return false, err
	}
	for _, payload := range payloads {
		var settings portalaccess.Settings
		if json.Unmarshal(payload, &settings) == nil && settings.AllowsAnyone(feature) {
			return true, nil
		}
	}
	return false, nil
}
