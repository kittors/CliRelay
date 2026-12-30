// Package portalaccess decides which parts of the portal a user gets.
//
// There are two portals, each with switches of its own. A portal user signs in
// to an account: the tenant sets one switch per feature for all of them, a
// permission profile can make an exception for the users bound to it, and a
// single account one from its profile. The closest one that says anything about
// a feature decides: the account, the profile, the tenant.
//
// Whoever holds an API key can look it up without an account. What that page
// shows is the tenant's decision for all keys, or the one made for this key. The
// account a key belongs to has no say in it, nor has a profile.
//
// A user's own sensitive words are not listed here: they have a permission of
// their own, per account, that the gateway checks on every request (package
// contentmoderation).
package portalaccess

import (
	"fmt"
	"maps"
	"slices"
)

// SettingKey is the tenant's runtime_settings row.
const SettingKey = "portal-access"

// Feature is one part of the portal that can be given or withheld.
type Feature string

const (
	// TodayUsage is what was used today: requests, tokens and money.
	TodayUsage Feature = "today-usage"
	// RequestsLeft is how many requests and tokens are left of the limits on them.
	RequestsLeft Feature = "requests-left"
	// Balance is how much money is left of the budgets.
	Balance Feature = "balance"
	// RequestCosts is what requests cost: in the charts, by model, and in the
	// request log.
	RequestCosts Feature = "request-costs"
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
	// KeyLimits is deciding what one's own keys may use of the account: their
	// limits and their rules per model. Without it only the administrator sets
	// them; the keys are still the user's to create, rename and delete.
	KeyLimits Feature = "key-limits"
	// KeyTemplates is keeping such limits as templates that several of one's own
	// keys follow (enduser.KeyTemplate).
	KeyTemplates Feature = "key-templates"
	// PrivacyMasking is the records of what was masked in one's own requests.
	PrivacyMasking Feature = "privacy-masking"
	// Billing is buying a plan. The tenant also has to offer one.
	Billing Feature = "billing"
	// Models is the page with the models one may call and what they cost. It is
	// about the page: GET /v1/models answers any key, as clients rely on it.
	Models Feature = "models"
	// SetupGuide is the page on how to use all this from one's own computer.
	SetupGuide Feature = "setup-guide"
)

// builtin is what applies until a tenant decides. What a user does with their
// own keys, requests and orders starts on, and so do their own figures. What
// tells them about the tenant's upstreams and accounts starts off, and so does
// the news from outside, because it makes the server read somebody else's page.
// Templates start off as well: they are for users with many keys, and one page
// more for everybody else.
var builtin = map[Feature]bool{
	TodayUsage:     true,
	RequestsLeft:   true,
	Balance:        true,
	RequestCosts:   true,
	ServiceStatus:  false,
	AccountPools:   false,
	ResetPeriods:   false,
	QuotaResets:    false,
	ManageKeys:     true,
	KeyLimits:      true,
	KeyTemplates:   false,
	PrivacyMasking: true,
	Billing:        true,
	Models:         true,
	SetupGuide:     true,
}

// requires names the feature another one is a part of. A user without the first
// does not get the second either, whatever its own switch says: a tenant that
// keeps to itself what its pools have left must not give it away through the
// days they renew on.
var requires = map[Feature]Feature{
	AccountPools: ServiceStatus,
	ResetPeriods: AccountPools,
	KeyLimits:    ManageKeys,
	KeyTemplates: KeyLimits,
}

// Features lists every feature in the order the panel shows them.
func Features() []Feature {
	return append(KeyFeatures(), ManageKeys, KeyLimits, KeyTemplates, PrivacyMasking, Billing)
}

// KeyFeatures lists the ones the lookup of a single API key shows; the others
// need the account's own session.
func KeyFeatures() []Feature {
	return []Feature{Models, SetupGuide, TodayUsage, RequestsLeft, Balance, RequestCosts, ServiceStatus, AccountPools, ResetPeriods, QuotaResets}
}

// Scope is who is asking. The empty scope is every portal user the tenant has
// made no exception for.
type Scope struct {
	// ByKey is set for whoever looks an API key up instead of signing in, and
	// KeyID is that key. Without one it is every key.
	ByKey bool
	KeyID string
	// AccountID is the portal account.
	AccountID string
	// ProfileID is the permission profile of that account.
	ProfileID string
}

// KeyScope is whoever looks this API key up; "" is every key.
func KeyScope(id string) Scope { return Scope{ByKey: true, KeyID: id} }

// Source says which setting decides.
type Source string

const (
	FromTenant  Source = "tenant"
	FromProfile Source = "profile"
	FromAccount Source = "account"
	// FromKeys is the tenant's decision for all keys, FromKey the one for this one.
	FromKeys Source = "keys"
	FromKey  Source = "key"
)

// Requires returns the feature that has to be on for this one, or "".
func Requires(feature Feature) Feature { return requires[feature] }

// Settings is what a tenant has decided. The zero value is the built-in default.
type Settings struct {
	// Default is for the portal users.
	Default map[Feature]bool `json:"default,omitempty"`
	// KeyDefault is for whoever looks an API key up. It is nil in a row from
	// before 2026-12-31, when a key showed what its account did; see SplitKeys.
	KeyDefault map[Feature]bool `json:"key_default"`
	// Profiles holds the exceptions by permission profile id. A feature a profile
	// does not mention follows the default.
	Profiles map[string]map[Feature]bool `json:"profiles,omitempty"`
	// Accounts and Keys hold the ones made for a single portal account, by its id,
	// and for a single API key, by its id.
	Accounts map[string]map[Feature]bool `json:"accounts,omitempty"`
	Keys     map[string]map[Feature]bool `json:"keys,omitempty"`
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

// KeyOwner is an API key and what used to decide about it: the account it
// belongs to and the profile that applies to it.
type KeyOwner struct{ KeyID, AccountID, ProfileID string }

// SplitKeys gives the lookup of API keys the switches it has had to itself since
// 2026-12-31. Nobody sees anything else for it: they start as copies of the
// portal users' ones, and a key that an account or a profile made an exception
// for gets that exception as its own. keys is only asked where there are any.
func (s Settings) SplitKeys(keys func() []KeyOwner) Settings {
	if s.KeyDefault != nil {
		return s
	}
	next := s.clone()
	next.KeyDefault = map[Feature]bool{}
	for _, feature := range KeyFeatures() {
		if on, decided := s.Default[feature]; decided {
			next.KeyDefault[feature] = on
		}
	}
	if len(s.Accounts) == 0 && len(s.Profiles) == 0 {
		return next
	}
	for _, key := range keys() {
		for _, feature := range KeyFeatures() {
			on, source := s.On(Scope{AccountID: key.AccountID, ProfileID: key.ProfileID}, feature)
			if _, own := next.Keys[key.KeyID][feature]; own || source == FromTenant {
				continue
			}
			if next.Keys[key.KeyID] == nil {
				next.Keys[key.KeyID] = map[Feature]bool{}
			}
			next.Keys[key.KeyID][feature] = on
		}
	}
	return next
}

func (s Settings) clone() Settings {
	next := Settings{
		Default:  map[Feature]bool{},
		Profiles: cloneExceptions(s.Profiles),
		Accounts: cloneExceptions(s.Accounts),
		Keys:     cloneExceptions(s.Keys),
	}
	maps.Copy(next.Default, s.Default)
	next.KeyDefault = maps.Clone(s.KeyDefault)
	return next
}

func cloneExceptions(from map[string]map[Feature]bool) map[string]map[Feature]bool {
	out := make(map[string]map[Feature]bool, len(from))
	for id, features := range from {
		own := make(map[Feature]bool, len(features))
		maps.Copy(own, features)
		out[id] = own
	}
	return out
}

type level struct {
	id     string
	by     map[string]map[Feature]bool
	source Source
}

// On is the feature's own switch for scope, and which setting it comes from.
func (s Settings) On(scope Scope, feature Feature) (bool, Source) {
	levels := []level{{scope.AccountID, s.Accounts, FromAccount}, {scope.ProfileID, s.Profiles, FromProfile}}
	defaults, source := s.Default, FromTenant
	if scope.ByKey {
		levels, source = []level{{scope.KeyID, s.Keys, FromKey}}, FromKeys
		if s.KeyDefault != nil {
			defaults = s.KeyDefault
		}
	}
	for _, level := range levels {
		if level.id == "" {
			continue
		}
		if on, ok := level.by[level.id][feature]; ok {
			return on, level.source
		}
	}
	if on, ok := defaults[feature]; ok {
		return on, source
	}
	return builtin[feature], source
}

// Allowed reports whether scope gets feature.
func (s Settings) Allowed(scope Scope, feature Feature) bool {
	on, _ := s.On(scope, feature)
	return on && s.BlockedBy(scope, feature) == ""
}

// BlockedBy is the feature this one is a part of, when that one is off, or "".
func (s Settings) BlockedBy(scope Scope, feature Feature) Feature {
	for required := requires[feature]; required != ""; required = requires[required] {
		if on, _ := s.On(scope, required); !on {
			return required
		}
	}
	return ""
}

// For is every feature's answer for one user.
func (s Settings) For(scope Scope) map[Feature]bool {
	out := make(map[Feature]bool, len(builtin))
	for _, feature := range Features() {
		out[feature] = s.Allowed(scope, feature)
	}
	return out
}

// AllowsAnyone reports whether at least one user could get feature. It does not
// know which profiles, accounts and keys are in use, or who belongs to whom, so
// it can say yes for an unused one.
func (s Settings) AllowsAnyone(feature Feature) bool {
	if s.Allowed(Scope{}, feature) || s.Allowed(KeyScope(""), feature) {
		return true
	}
	for id := range s.Profiles {
		if s.Allowed(Scope{ProfileID: id}, feature) {
			return true
		}
	}
	for id := range s.Accounts {
		if s.Allowed(Scope{AccountID: id}, feature) {
			return true
		}
	}
	for id := range s.Keys {
		if s.Allowed(KeyScope(id), feature) {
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
// for a feature of a profile, an account or a key removes the exception, so what
// is above it applies again.
type Change struct {
	Default    map[Feature]bool             `json:"default"`
	KeyDefault map[Feature]bool             `json:"key_default"`
	Profiles   map[string]map[Feature]*bool `json:"profiles"`
	// Accounts and Keys are saved through the account and the key they are about,
	// by whoever may edit those.
	Accounts map[string]map[Feature]*bool `json:"-"`
	Keys     map[string]map[Feature]*bool `json:"-"`
}

// Keep tells which ids still exist. A nil one keeps everything.
type Keep struct {
	Profile, Account, Key func(id string) bool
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

// Apply returns s with the change made. Exceptions of what keep does not know are
// dropped: a deleted profile's id could be used again.
func (s Settings) Apply(change Change, keep Keep) (Settings, error) {
	next := s.clone()
	if next.KeyDefault == nil && len(change.KeyDefault) > 0 {
		next.KeyDefault = map[Feature]bool{}
	}
	for _, defaults := range []struct {
		stored, change map[Feature]bool
		offered        []Feature
	}{
		{next.Default, change.Default, Features()},
		{next.KeyDefault, change.KeyDefault, KeyFeatures()},
	} {
		for feature, allowed := range defaults.change {
			if !slices.Contains(defaults.offered, feature) {
				return Settings{}, UnknownFeatureError{feature}
			}
			defaults.stored[feature] = allowed
		}
	}
	for _, level := range []struct {
		stored  map[string]map[Feature]bool
		change  map[string]map[Feature]*bool
		offered []Feature
		keep    func(string) bool
	}{
		{next.Profiles, change.Profiles, Features(), keep.Profile},
		{next.Accounts, change.Accounts, Features(), keep.Account},
		{next.Keys, change.Keys, KeyFeatures(), keep.Key},
	} {
		if err := applyExceptions(level.stored, level.change, level.offered); err != nil {
			return Settings{}, err
		}
		for id, features := range level.stored {
			if len(features) == 0 || id == "" || (level.keep != nil && !level.keep(id)) {
				delete(level.stored, id)
			}
		}
	}
	return next, nil
}

func applyExceptions(stored map[string]map[Feature]bool, change map[string]map[Feature]*bool, offered []Feature) error {
	for id, features := range change {
		if stored[id] == nil {
			stored[id] = map[Feature]bool{}
		}
		for feature, allowed := range features {
			switch {
			case !slices.Contains(offered, feature):
				return UnknownFeatureError{feature}
			case allowed == nil:
				delete(stored[id], feature)
			default:
				stored[id][feature] = *allowed
			}
		}
	}
	return nil
}
