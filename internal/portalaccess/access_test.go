package portalaccess

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

func TestSettingsStartWithTheUsersOwnThings(t *testing.T) {
	var none Settings
	for _, feature := range Features() {
		want := !slices.Contains([]Feature{ServiceStatus, AccountPools, ResetPeriods, QuotaResets, KeyTemplates}, feature)
		if none.Allowed(Scope{}, feature) != want || none.Allowed(Scope{ProfileID: "any"}, feature) != want {
			t.Errorf("%s: %v before the tenant decides, want %v", feature, !want, want)
		}
	}
	if none.AllowsAnyone(QuotaResets) {
		t.Error("nobody has the news from outside until the tenant gives it to someone")
	}
}

// What a pool has left can be read off the days it renews on, so turning the
// first off turns the second off with it, and keeps what its own switch said.
func TestAFeatureNeedsTheOneItIsAPartOf(t *testing.T) {
	s := Settings{
		Default:  map[Feature]bool{ServiceStatus: true, AccountPools: false, ResetPeriods: true},
		Profiles: map[string]map[Feature]bool{"vip": {AccountPools: true}, "trial": {ServiceStatus: false, AccountPools: true}},
	}
	if s.Allowed(Scope{}, ResetPeriods) || s.BlockedBy(Scope{}, ResetPeriods) != AccountPools {
		t.Fatalf("without the pools: allowed %v, blocked by %q", s.Allowed(Scope{}, ResetPeriods), s.BlockedBy(Scope{}, ResetPeriods))
	}
	if on, source := s.On(Scope{}, ResetPeriods); !on || source != FromTenant {
		t.Fatal("its own switch has to keep saying on")
	}
	if !s.Allowed(Scope{ProfileID: "vip"}, ResetPeriods) || s.BlockedBy(Scope{ProfileID: "vip"}, ResetPeriods) != "" {
		t.Fatal("vip has the pools, so it has the periods")
	}
	if s.Allowed(Scope{ProfileID: "trial"}, AccountPools) || s.Allowed(Scope{ProfileID: "trial"}, ResetPeriods) || s.BlockedBy(Scope{ProfileID: "trial"}, ResetPeriods) != ServiceStatus {
		t.Fatalf("trial has no status to show them in: %q", s.BlockedBy(Scope{ProfileID: "trial"}, ResetPeriods))
	}
	if !s.AllowsAnyone(ResetPeriods) {
		t.Fatal("vip gets it")
	}
	if got := s.For(Scope{ProfileID: "vip"}); !got[ServiceStatus] || !got[AccountPools] || !got[ResetPeriods] || got[QuotaResets] {
		t.Fatalf("vip gets %+v", got)
	}

	// Templates hold limits, and limits are a part of managing the keys.
	keys := Settings{
		Default:  map[Feature]bool{KeyTemplates: true},
		Accounts: map[string]map[Feature]bool{"ann": {KeyLimits: false}, "bo": {ManageKeys: false}},
	}
	for account, by := range map[string]Feature{"ann": KeyLimits, "bo": ManageKeys, "cy": ""} {
		if got := keys.BlockedBy(Scope{AccountID: account}, KeyTemplates); got != by {
			t.Fatalf("%s: templates blocked by %q, want %q", account, got, by)
		}
	}
	if keys.Allowed(Scope{AccountID: "bo"}, KeyLimits) || !keys.Allowed(Scope{AccountID: "ann"}, ManageKeys) {
		t.Fatal("limits need the keys, and the keys do not need the limits")
	}
}

// The status used to be published by two switches of its own, next to the one
// here. Taking them over must not show anybody more than before, or less.
func TestMergedTakesOverTheOldStatusSwitches(t *testing.T) {
	old := func(status *bool, exceptions map[string]map[Feature]bool) Settings {
		s := Settings{Default: map[Feature]bool{ResetPeriods: true}, Profiles: exceptions}
		if status != nil {
			s.Default[ServiceStatus] = *status
		}
		return s
	}
	yes, no := true, false
	for _, test := range []struct {
		name             string
		published, pools bool
		status           *bool
		exceptions       map[string]map[Feature]bool
		profile          string
		want, wantPools  bool
	}{
		{name: "published", published: true, pools: true, want: true, wantPools: true},
		{name: "published without the pools", published: true, want: true},
		{name: "not published", pools: true},
		{name: "not published, whatever an exception said", exceptions: map[string]map[Feature]bool{"p": {ServiceStatus: true}}, profile: "p"},
		{name: "published, withheld from everyone", published: true, pools: true, status: &no},
		{name: "published, withheld but for one profile", published: true, pools: true, status: &no, exceptions: map[string]map[Feature]bool{"p": {ServiceStatus: true}}, profile: "p", want: true, wantPools: true},
		{name: "published, withheld from one profile", published: true, pools: true, status: &yes, exceptions: map[string]map[Feature]bool{"p": {ServiceStatus: false}}, profile: "p"},
	} {
		before := old(test.status, test.exceptions)
		s := before.Merged(test.published, test.pools)
		if got := s.Allowed(Scope{ProfileID: test.profile}, ServiceStatus); got != test.want {
			t.Errorf("%s: status %v, want %v", test.name, got, test.want)
		}
		if got := s.Allowed(Scope{ProfileID: test.profile}, AccountPools); got != test.wantPools {
			t.Errorf("%s: pools %v, want %v", test.name, got, test.wantPools)
		}
		if again := s.Merged(!test.published, !test.pools); again.Allowed(Scope{ProfileID: test.profile}, ServiceStatus) != test.want {
			t.Errorf("%s: merged twice", test.name)
		}
		if _, touched := before.Default[AccountPools]; touched {
			t.Errorf("%s: the settings it was called on have changed", test.name)
		}
	}
}

func TestSettingsApply(t *testing.T) {
	apply := func(s Settings, body string, keep Keep) Settings {
		t.Helper()
		var change Change
		if err := json.Unmarshal([]byte(body), &change); err != nil {
			t.Fatal(err)
		}
		next, err := s.Apply(change, keep)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}

	vip := apply(Settings{}, `{"profiles":{"vip":{"quota-resets":true},"trial":{"manage-keys":false}}}`, Keep{})
	if !vip.Allowed(Scope{ProfileID: "vip"}, QuotaResets) || vip.Allowed(Scope{ProfileID: "trial"}, QuotaResets) || vip.Allowed(Scope{}, QuotaResets) || !vip.AllowsAnyone(QuotaResets) {
		t.Fatalf("only vip gets the news: %+v", vip)
	}
	if vip.Allowed(Scope{ProfileID: "trial"}, ManageKeys) || !vip.Allowed(Scope{ProfileID: "vip"}, ManageKeys) {
		t.Fatalf("only trial cannot manage keys: %+v", vip)
	}

	// Turning the default on does not touch the exceptions, and null removes one.
	next := apply(vip, `{"default":{"quota-resets":true,"manage-keys":false},"profiles":{"trial":{"manage-keys":null}}}`, Keep{})
	if !next.Allowed(Scope{ProfileID: "trial"}, QuotaResets) || next.Allowed(Scope{ProfileID: "trial"}, ManageKeys) {
		t.Fatalf("trial follows the default again: %+v", next)
	}
	if _, kept := next.Profiles["trial"]; kept {
		t.Fatalf("a profile without exceptions is not stored: %+v", next.Profiles)
	}
	if vip.Default[QuotaResets] || len(vip.Profiles) != 2 {
		t.Fatalf("the settings the change was applied to have changed: %+v", vip)
	}

	// A deleted profile's exceptions go with the next save.
	if gone := apply(vip, `{}`, Keep{Profile: func(id string) bool { return id == "vip" }}); len(gone.Profiles) != 1 {
		t.Fatalf("exceptions of a deleted profile were kept: %+v", gone.Profiles)
	}

	// A profile's own list replaces what it had, and a profile the change does not
	// mention keeps its.
	var change Change
	change.SetExceptions("vip", map[Feature]bool{Billing: false})
	replaced, err := vip.Apply(change, Keep{})
	if err != nil || len(replaced.Exceptions("vip")) != 1 || replaced.Allowed(Scope{ProfileID: "vip"}, Billing) || replaced.Allowed(Scope{ProfileID: "trial"}, ManageKeys) {
		t.Fatalf("%+v %v", replaced.Profiles, err)
	}

	var unknown UnknownFeatureError
	if _, err := vip.Apply(Change{Default: map[Feature]bool{"root": true}}, Keep{}); !errors.As(err, &unknown) || unknown.Feature != "root" {
		t.Fatalf("an unknown feature: %v", err)
	}
}
