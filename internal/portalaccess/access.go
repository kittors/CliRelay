// Package portalaccess decides which parts of the portal a user gets.
//
// A tenant sets one switch per feature for everyone. Where the users of a
// permission profile should differ, the profile makes an exception: it already
// carries what they may call and how much, and it is where the panel edits the
// exceptions.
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
	// day brings how much back (package poolperiods). What is left of a pool can
	// be read off it.
	ResetPeriods Feature = "reset-periods"
	// ServiceStatus is how the upstreams are doing (package servicestatus).
	ServiceStatus Feature = "service-status"
	// AccountPools adds to it how much the account pools have left.
	AccountPools Feature = "account-pools"
	// ManageKeys is creating, changing, rotating and deleting one's own API keys.
	// Without it a user still sees and copies them.
	ManageKeys Feature = "manage-keys"
	// PrivacyMasking is the records of what was masked in one's own requests.
	PrivacyMasking Feature = "privacy-masking"
	// Billing is buying a plan. The tenant also has to offer one.
	Billing Feature = "billing"
)

// builtin is what applies until a tenant decides. What a user does with their
// own keys, requests and orders starts on. What tells them about the tenant's
// upstreams and accounts starts off, and so does the news from outside, because
// it makes the server read somebody else's page.
var builtin = map[Feature]bool{
	ServiceStatus:  false,
	AccountPools:   false,
	ResetPeriods:   false,
	QuotaResets:    false,
	ManageKeys:     true,
	PrivacyMasking: true,
	Billing:        true,
}

// requires names the feature another one is a part of. A user without the first
// does not get the second either, whatever its own switch says: a tenant that
// keeps to itself what its pools have left must not give it away through the
// days they renew on.
var requires = map[Feature]Feature{
	AccountPools: ServiceStatus,
	ResetPeriods: AccountPools,
}

// Features lists every feature in the order the panel shows them.
func Features() []Feature {
	return []Feature{ServiceStatus, AccountPools, ResetPeriods, QuotaResets, ManageKeys, PrivacyMasking, Billing}
}

// Requires returns the feature that has to be on for this one, or "".
func Requires(feature Feature) Feature { return requires[feature] }

// Settings is what a tenant has decided. The zero value is the built-in default.
type Settings struct {
	Default map[Feature]bool `json:"default,omitempty"`
	// Profiles holds the exceptions by permission profile id. A feature a profile
	// does not mention follows the default.
	Profiles map[string]map[Feature]bool `json:"profiles,omitempty"`
}

// Merged takes over the two switches that used to publish the service status,
// kept with the notice in the tenant's service-status row until 2026-12-29. What
// the users see stays the same: they saw the status where both switches said so,
// and an exception could not publish what the tenant had not.
//
// A row that names AccountPools was written since and is left alone.
func (s Settings) Merged(published, pools bool) Settings {
	if _, done := s.Default[AccountPools]; done {
		return s
	}
	next := s.clone()
	shown, decided := s.Default[ServiceStatus]
	next.Default[ServiceStatus] = published && (shown || !decided)
	next.Default[AccountPools] = pools
	for _, features := range next.Profiles {
		if !published && features[ServiceStatus] {
			delete(features, ServiceStatus)
		}
	}
	return next
}

func (s Settings) clone() Settings {
	next := Settings{Default: map[Feature]bool{}, Profiles: map[string]map[Feature]bool{}}
	for feature, on := range s.Default {
		next.Default[feature] = on
	}
	for profileID, features := range s.Profiles {
		own := map[Feature]bool{}
		for feature, on := range features {
			own[feature] = on
		}
		next.Profiles[profileID] = own
	}
	return next
}

// On is the feature's own switch for a user bound to profileID ("" for none),
// and whether the profile makes an exception of it.
func (s Settings) On(profileID string, feature Feature) (on, exception bool) {
	if profileID != "" {
		if on, ok := s.Profiles[profileID][feature]; ok {
			return on, true
		}
	}
	if on, ok := s.Default[feature]; ok {
		return on, false
	}
	return builtin[feature], false
}

// Allowed reports whether a user bound to profileID ("" for none) gets feature.
func (s Settings) Allowed(profileID string, feature Feature) bool {
	on, _ := s.On(profileID, feature)
	return on && s.BlockedBy(profileID, feature) == ""
}

// BlockedBy names the feature that keeps this one from the user by being off
// itself, or "" while nothing does.
func (s Settings) BlockedBy(profileID string, feature Feature) Feature {
	for required := requires[feature]; required != ""; required = requires[required] {
		if on, _ := s.On(profileID, required); !on {
			return required
		}
	}
	return ""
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
	if s.Allowed("", feature) {
		return true
	}
	for profileID := range s.Profiles {
		if s.Allowed(profileID, feature) {
			return true
		}
	}
	return false
}

// Exceptions is a copy of what the profile decides for itself.
func (s Settings) Exceptions(profileID string) map[Feature]bool {
	out := map[Feature]bool{}
	for feature, on := range s.Profiles[profileID] {
		out[feature] = on
	}
	return out
}

// Change is a partial update: what it does not mention stays as it is. A null
// for a profile's feature removes the exception, so the default applies again.
type Change struct {
	Default  map[Feature]bool             `json:"default"`
	Profiles map[string]map[Feature]*bool `json:"profiles"`
}

// SetExceptions makes the profile's exceptions exactly these.
func (c *Change) SetExceptions(profileID string, exceptions map[Feature]bool) {
	features := map[Feature]*bool{}
	for _, feature := range Features() {
		features[feature] = nil
	}
	for feature, on := range exceptions {
		features[feature] = &on
	}
	if c.Profiles == nil {
		c.Profiles = map[string]map[Feature]*bool{}
	}
	c.Profiles[profileID] = features
}

// UnknownFeatureError names a feature this version does not have.
type UnknownFeatureError struct{ Feature Feature }

func (e UnknownFeatureError) Error() string {
	return fmt.Sprintf("unknown portal feature %q", string(e.Feature))
}

// Apply returns s with the change made. Exceptions of profiles that keep does
// not know are dropped: a deleted profile's id could be used again.
func (s Settings) Apply(change Change, keep func(profileID string) bool) (Settings, error) {
	next := s.clone()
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
