package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/configsync"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalappearance"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	log "github.com/sirupsen/logrus"
)

// PortalAppearanceSettings stores how a tenant's portal looks, as a
// runtime_settings row of that tenant.
type PortalAppearanceSettings struct{}

// Load returns the tenant's settings. A row nobody can read counts as the
// defaults: nothing is withheld or given away by how the page looks.
func (PortalAppearanceSettings) Load(ctx context.Context, tenantID string) (portalappearance.Settings, int64, error) {
	if !usage.ConfigStoreAvailable() {
		return portalappearance.Settings{}.Normalized(), 0, nil
	}
	payload, version, ok, err := usage.LoadRuntimeSettingForTenantContext(ctx, tenantID, portalappearance.SettingKey)
	if err != nil || !ok {
		return portalappearance.Settings{}.Normalized(), 0, err
	}
	var settings portalappearance.Settings
	if err := json.Unmarshal(payload, &settings); err != nil {
		log.Warnf("portal appearance: the stored settings of tenant %s are unreadable: %v", tenantID, err)
		settings = portalappearance.Settings{}
	}
	return settings.Normalized(), version, nil
}

// Update applies change on top of what is stored, again if someone else saved in
// between: each choice is a decision of its own.
func (s PortalAppearanceSettings) Update(ctx context.Context, tenantID string, change portalappearance.Change) (portalappearance.Settings, error) {
	if !usage.ConfigStoreAvailable() {
		return portalappearance.Settings{}, ErrPortalAccessNotPersistent
	}
	var lastErr error
	for range portalAccessAttempts {
		current, version, err := s.Load(ctx, tenantID)
		if err != nil {
			return portalappearance.Settings{}, err
		}
		next, err := current.Apply(change)
		if err != nil {
			return portalappearance.Settings{}, err
		}
		if _, lastErr = usage.CompareAndSwapRuntimeSetting(ctx, tenantID, portalappearance.SettingKey, next, version); lastErr == nil {
			return next, nil
		}
		if !errors.Is(lastErr, configsync.ErrVersionConflict) {
			break
		}
	}
	return portalappearance.Settings{}, lastErr
}
