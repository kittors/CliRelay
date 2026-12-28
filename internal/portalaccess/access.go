// Package portalaccess decides which parts of the portal a user gets.
//
// A tenant's portal users are told apart by the permission profile bound to
// their account: it already carries what they may call and how much, and this
// adds what they may see and do in the portal itself. A tenant sets one default
// for everyone and, where a profile should differ, an exception for it.
//
// A user's own sensitive words are not listed here: they have a permission of
// their own, per account, that the gateway checks on every request (package
// contentmoderation).
package portalaccess

import (
	"fmt"
	"slices"
)

// SettingKey is the tenant's runtime_settings row.
const SettingKey = "portal-access"

// Feature is one part of the portal that can be given or withheld.
type Feature string

const (
	// QuotaResets is the news of Codex quota handed out ahead of schedule
	// (package quotareset).
	QuotaResets Feature = "quota-resets"
	// ResetPeriods is how the account pools renew: what each day took and which
	// day brings how much back (package poolperiods).
	ResetPeriods Feature = "reset-periods"
	// ServiceStatus is how the upstreams are doing. The tenant also has to
	// publish it (package servicestatus).
	ServiceStatus Feature = "service-status"
	// ManageKeys is creating, changing, rotating and deleting one's own API keys.
	// Without it a user still sees and copies them.
	ManageKeys Feature = "manage-keys"
	// PrivacyMasking is the records of what was masked in one's own requests.
	PrivacyMasking Feature = "privacy-masking"
	// Billing is buying a plan. The tenant also has to offer one.
	Billing Feature = "billing"
)

// builtin is what applies until a tenant decides. Everything that was in the
// portal before this package stays. The news from outside starts off because it
// makes the server read somebody else's page, the reset periods because they say
// how hard the tenant's accounts are used.
var builtin = map[Feature]bool{
	QuotaResets:    false,
	ResetPeriods:   false,
	ServiceStatus:  true,
	ManageKeys:     true,
	PrivacyMasking: true,
	Billing:        true,
}

// Features lists every feature in the order the panel shows them.
func Features() []Feature {
	return []Feature{QuotaResets, ResetPeriods, ServiceStatus, ManageKeys, PrivacyMasking, Billing}
}

// Settings is what a tenant has decided. The zero value is the built-in default.
type Settings struct {
	Default map[Feature]bool `json:"default,omitempty"`
	// Profiles holds the exceptions by permission profile id. A feature a profile
	// does not mention follows the default.
	Profiles map[string]map[Feature]bool `json:"profiles,omitempty"`
}

// DefaultAllowed is the answer for a user whose profile makes no exception.
func (s Settings) DefaultAllowed(feature Feature) bool {
	if allowed, ok := s.Default[feature]; ok {
		return allowed
	}
	return builtin[feature]
}

// Allowed reports whether a user bound to profileID ("" for none) gets feature.
func (s Settings) Allowed(profileID string, feature Feature) bool {
	if profileID != "" {
		if allowed, ok := s.Profiles[profileID][feature]; ok {
			return allowed
		}
	}
	return s.DefaultAllowed(feature)
}

// For is every feature's answer for one user.
func (s Settings) For(profileID string) map[Feature]bool {
	out := make(map[Feature]bool, len(builtin))
	for _, feature := range Features() {
		out[feature] = s.Allowed(profileID, feature)
	}
	return out
}

// AllowsAnyone reports whether at least one user could get feature. It does not
// know which profiles are in use, so it can say yes for an unused one.
func (s Settings) AllowsAnyone(feature Feature) bool {
	if s.DefaultAllowed(feature) {
		return true
	}
	for _, exceptions := range s.Profiles {
		if exceptions[feature] {
			return true
		}
	}
	return false
}

// Change is a partial update: what it does not mention stays as it is. A null
// for a profile's feature removes the exception, so the default applies again.
type Change struct {
	Default  map[Feature]bool             `json:"default"`
	Profiles map[string]map[Feature]*bool `json:"profiles"`
}

// UnknownFeatureError names a feature this version does not have.
type UnknownFeatureError struct{ Feature Feature }

func (e UnknownFeatureError) Error() string {
	return fmt.Sprintf("unknown portal feature %q", string(e.Feature))
}

// Apply returns s with the change made. Exceptions of profiles that keep does
// not know are dropped: a deleted profile's id could be used again.
func (s Settings) Apply(change Change, keep func(profileID string) bool) (Settings, error) {
	next := Settings{Default: map[Feature]bool{}, Profiles: map[string]map[Feature]bool{}}
	for feature, allowed := range s.Default {
		next.Default[feature] = allowed
	}
	for feature, allowed := range change.Default {
		if !slices.Contains(Features(), feature) {
			return Settings{}, UnknownFeatureError{feature}
		}
		next.Default[feature] = allowed
	}
	exceptions := func(profileID string) map[Feature]bool {
		if next.Profiles[profileID] == nil {
			next.Profiles[profileID] = map[Feature]bool{}
		}
		return next.Profiles[profileID]
	}
	for profileID, features := range s.Profiles {
		for feature, allowed := range features {
			exceptions(profileID)[feature] = allowed
		}
	}
	for profileID, features := range change.Profiles {
		for feature, allowed := range features {
			if !slices.Contains(Features(), feature) {
				return Settings{}, UnknownFeatureError{feature}
			}
			if allowed == nil {
				delete(exceptions(profileID), feature)
			} else {
				exceptions(profileID)[feature] = *allowed
			}
		}
	}
	for profileID, features := range next.Profiles {
		if len(features) == 0 || profileID == "" || (keep != nil && !keep(profileID)) {
			delete(next.Profiles, profileID)
		}
	}
	return next, nil
}
