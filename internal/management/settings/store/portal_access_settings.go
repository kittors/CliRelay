package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/configsync"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalaccess"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// ErrPortalAccessNotPersistent is returned when there is no database to keep
// the settings in.
var ErrPortalAccessNotPersistent = errors.New("the portal access settings cannot be saved: no settings store is attached")

// portalAccessAttempts bounds how often an update is applied again on top of a
// concurrent one.
const portalAccessAttempts = 4

// PortalAccessSettings stores which portal features a tenant gives to whom, as
// a runtime_settings row of that tenant.
type PortalAccessSettings struct{}

// Load returns the tenant's settings. A row nobody can read is an error: the
// settings may be withholding something, and falling back to the defaults would
// hand it out. Only such a row comes with a version, so that Update can replace
// it.
func (s PortalAccessSettings) Load(ctx context.Context, tenantID string) (portalaccess.Settings, int64, error) {
	settings, version, err := s.loadRow(ctx, tenantID)
	if err != nil {
		return portalaccess.Settings{}, version, err
	}
	// Whether the service status is published used to be part of the notice's
	// row. It is read there until the tenant's own row says it.
	if _, merged := settings.Default[portalaccess.AccountPools]; !merged {
		published, _, err := ServiceStatusSettings{}.Load(ctx, tenantID)
		if err != nil {
			return portalaccess.Settings{}, 0, err
		}
		settings = settings.Merged(published.Enabled, published.ShowPools)
	}
	// The next save writes the switches of the key lookup down.
	return settings.SplitKeys(func() []portalaccess.KeyOwner { return keyOwners(tenantID) }), version, nil
}

// keyOwners is what decided about each key's lookup while it followed the portal
// account it belongs to.
func keyOwners(tenantID string) []portalaccess.KeyOwner {
	var out []portalaccess.KeyOwner
	profileOf := map[string]string{}
	for _, key := range usage.ListAPIKeysForTenant(tenantID) {
		owner := portalaccess.KeyOwner{KeyID: key.ID, AccountID: strings.TrimSpace(key.EndUserID), ProfileID: strings.TrimSpace(key.PermissionProfileID)}
		if owner.AccountID != "" {
			profile, known := profileOf[owner.AccountID]
			if account := usage.GetEndUserQuota(owner.AccountID); !known && account != nil {
				profile = strings.TrimSpace(account.PermissionProfileID)
			}
			profileOf[owner.AccountID] = profile
			owner.ProfileID = profile
		}
		out = append(out, owner)
	}
	return out
}

func (PortalAccessSettings) loadRow(ctx context.Context, tenantID string) (portalaccess.Settings, int64, error) {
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
	for range portalAccessAttempts {
		current, version, err := s.Load(ctx, tenantID)
		if err != nil && version == 0 {
			return portalaccess.Settings{}, err
		}
		if err != nil {
			// Nobody can read the row, so this save replaces it. Naming both keeps
			// the next Load from taking them over from the old place.
			current = portalaccess.Settings{}.Merged(false, false).SplitKeys(func() []portalaccess.KeyOwner { return nil })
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
// its users. It reads the rows as they are, so it is only for a feature that is
// no part of another one.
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
