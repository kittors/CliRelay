package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/configsync"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/tutorial"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	log "github.com/sirupsen/logrus"
)

// PortalTutorialSettings stores which tutorials a tenant shows to whom, as a
// runtime_settings row of that tenant.
type PortalTutorialSettings struct{}

// Load returns the tenant's choice. A row nobody can read counts as none made:
// the built-in tutorials give nothing away.
func (PortalTutorialSettings) Load(ctx context.Context, tenantID string) (tutorial.Selection, int64, error) {
	if !usage.ConfigStoreAvailable() {
		return tutorial.Selection{}.Normalized(), 0, nil
	}
	payload, version, ok, err := usage.LoadRuntimeSettingForTenantContext(ctx, tenantID, tutorial.SettingKey)
	if err != nil || !ok {
		return tutorial.Selection{}.Normalized(), 0, err
	}
	var selection tutorial.Selection
	if err := json.Unmarshal(payload, &selection); err != nil {
		log.Warnf("portal tutorials: the stored choice of tenant %s is unreadable: %v", tenantID, err)
		selection = tutorial.Selection{}
	}
	return selection.Normalized(), version, nil
}

// Update applies change on top of what is stored, again if someone else saved in
// between: the two pages are chosen for separately.
func (s PortalTutorialSettings) Update(ctx context.Context, tenantID string, change tutorial.SelectionChange, exists func(id string) bool) (tutorial.Selection, error) {
	if !usage.ConfigStoreAvailable() {
		return tutorial.Selection{}, tutorial.ErrNoDatabase
	}
	var lastErr error
	for range portalAccessAttempts {
		current, version, err := s.Load(ctx, tenantID)
		if err != nil {
			return tutorial.Selection{}, err
		}
		next, err := current.Apply(change, exists)
		if err != nil {
			return tutorial.Selection{}, err
		}
		if _, lastErr = usage.CompareAndSwapRuntimeSetting(ctx, tenantID, tutorial.SettingKey, next, version); lastErr == nil {
			return next, nil
		}
		if !errors.Is(lastErr, configsync.ErrVersionConflict) {
			break
		}
	}
	return tutorial.Selection{}, lastErr
}
