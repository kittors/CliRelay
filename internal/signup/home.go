package signup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/configsync"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// HomeKey is the system tenant's runtime_settings row that says whose accounts
// people open from the portal's plain address, the one that names no tenant.
//
// The system tenant's, unless the platform's operator picks another: a gateway
// whose users all live in a business tenant would otherwise have a sign-in page
// without any way to sign up. It is the operator's choice and not each tenant's,
// because that page belongs to all of them.
const HomeKey = "portal-registration-home"

type homeRow struct {
	TenantID string `json:"tenant_id"`
}

// Home is the tenant the portal's plain address signs people up with.
type Home struct {
	ID   string
	Name string
}

// Home reads it from the database, for the reason LoadSettings does. A tenant
// that was deleted, suspended or has expired since gives way to the system tenant.
func (s *Service) Home(ctx context.Context) (Home, error) {
	if !s.usable() {
		return Home{}, ErrClosed
	}
	chosen, _, err := loadHome(ctx)
	if err != nil {
		return Home{}, err
	}
	if chosen != identity.SystemTenantID {
		home, err := s.activeTenant(ctx, "id", chosen)
		if !errors.Is(err, ErrClosed) {
			return home, err
		}
	}
	return s.activeTenant(ctx, "id", identity.SystemTenantID)
}

// SetHome makes the tenant the home, or hands the plain address back to the
// system tenant. Handing back what another tenant has by now changes nothing.
func (s *Service) SetHome(ctx context.Context, tenantID string, here bool) error {
	if !s.usable() || !usage.ConfigStoreAvailable() {
		return ErrNotPersistent
	}
	if here {
		if _, err := s.activeTenant(ctx, "id", tenantID); err != nil {
			return err
		}
	}
	var lastErr error
	for range saveAttempts {
		current, version, err := loadHome(ctx)
		if err != nil {
			return err
		}
		if here == (current == tenantID) {
			return nil
		}
		next := homeRow{TenantID: identity.SystemTenantID}
		if here {
			next.TenantID = tenantID
		}
		if _, lastErr = usage.CompareAndSwapRuntimeSetting(ctx, identity.SystemTenantID, HomeKey, next, version); !errors.Is(lastErr, configsync.ErrVersionConflict) {
			return lastErr
		}
	}
	return lastErr
}

func loadHome(ctx context.Context) (string, int64, error) {
	if !usage.ConfigStoreAvailable() {
		return identity.SystemTenantID, 0, nil
	}
	payload, version, ok, err := usage.LoadRuntimeSettingForTenantContext(ctx, identity.SystemTenantID, HomeKey)
	if err != nil {
		return "", 0, err
	}
	var row homeRow
	if !ok || json.Unmarshal(payload, &row) != nil || row.TenantID == "" {
		return identity.SystemTenantID, version, nil
	}
	return row.TenantID, version, nil
}

// activeTenant finds a tenant by its slug or id; an unknown, suspended or
// expired one is simply closed.
func (s *Service) activeTenant(ctx context.Context, column, value string) (Home, error) {
	var found Home
	var kind, status string
	var expires sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT id, name, type, status, expires_at FROM tenants WHERE `+column+` = ?`, value).Scan(&found.ID, &found.Name, &kind, &status, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return Home{}, ErrClosed
	}
	if err != nil {
		return Home{}, err
	}
	if status != "active" || (kind != "system" && expires.Valid && !expires.Time.After(s.clock())) {
		return Home{}, ErrClosed
	}
	return found, nil
}
