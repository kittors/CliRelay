package portalaccess

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestSettingsStartWithTheUsersOwnThings(t *testing.T) {
	var none Settings
	for _, feature := range Features() {
		want := feature == ManageKeys || feature == PrivacyMasking || feature == Billing
		if none.Allowed("", feature) != want || none.Allowed("any", feature) != want {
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
	if s.Allowed("", ResetPeriods) || s.BlockedBy("", ResetPeriods) != AccountPools {
		t.Fatalf("without the pools: allowed %v, blocked by %q", s.Allowed("", ResetPeriods), s.BlockedBy("", ResetPeriods))
	}
	if on, exception := s.On("", ResetPeriods); !on || exception {
		t.Fatal("its own switch has to keep saying on")
	}
	if !s.Allowed("vip", ResetPeriods) || s.BlockedBy("vip", ResetPeriods) != "" {
		t.Fatal("vip has the pools, so it has the periods")
	}
	if s.Allowed("trial", AccountPools) || s.Allowed("trial", ResetPeriods) || s.BlockedBy("trial", ResetPeriods) != ServiceStatus {
		t.Fatalf("trial has no status to show them in: %q", s.BlockedBy("trial", ResetPeriods))
	}
	if !s.AllowsAnyone(ResetPeriods) {
		t.Fatal("vip gets it")
	}
	if got := s.For("vip"); !got[ServiceStatus] || !got[AccountPools] || !got[ResetPeriods] || got[QuotaResets] {
		t.Fatalf("vip gets %+v", got)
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
		if got := s.Allowed(test.profile, ServiceStatus); got != test.want {
			t.Errorf("%s: status %v, want %v", test.name, got, test.want)
		}
		if got := s.Allowed(test.profile, AccountPools); got != test.wantPools {
			t.Errorf("%s: pools %v, want %v", test.name, got, test.wantPools)
		}
		if again := s.Merged(!test.published, !test.pools); again.Allowed(test.profile, ServiceStatus) != test.want {
			t.Errorf("%s: merged twice", test.name)
		}
		if _, touched := before.Default[AccountPools]; touched {
			t.Errorf("%s: the settings it was called on have changed", test.name)
		}
	}
}

func TestSettingsApply(t *testing.T) {
	apply := func(s Settings, body string, keep func(string) bool) Settings {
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

	vip := apply(Settings{}, `{"profiles":{"vip":{"quota-resets":true},"trial":{"manage-keys":false}}}`, nil)
	if !vip.Allowed("vip", QuotaResets) || vip.Allowed("trial", QuotaResets) || vip.Allowed("", QuotaResets) || !vip.AllowsAnyone(QuotaResets) {
		t.Fatalf("only vip gets the news: %+v", vip)
	}
	if vip.Allowed("trial", ManageKeys) || !vip.Allowed("vip", ManageKeys) {
		t.Fatalf("only trial cannot manage keys: %+v", vip)
	}

	// Turning the default on does not touch the exceptions, and null removes one.
	next := apply(vip, `{"default":{"quota-resets":true,"manage-keys":false},"profiles":{"trial":{"manage-keys":null}}}`, nil)
	if !next.Allowed("trial", QuotaResets) || next.Allowed("trial", ManageKeys) {
		t.Fatalf("trial follows the default again: %+v", next)
	}
	if _, kept := next.Profiles["trial"]; kept {
		t.Fatalf("a profile without exceptions is not stored: %+v", next.Profiles)
	}
	if vip.Default[QuotaResets] || len(vip.Profiles) != 2 {
		t.Fatalf("the settings the change was applied to have changed: %+v", vip)
	}

	// A deleted profile's exceptions go with the next save.
	if gone := apply(vip, `{}`, func(id string) bool { return id == "vip" }); len(gone.Profiles) != 1 {
		t.Fatalf("exceptions of a deleted profile were kept: %+v", gone.Profiles)
	}

	// A profile's own list replaces what it had, and a profile the change does not
	// mention keeps its.
	var change Change
	change.SetExceptions("vip", map[Feature]bool{Billing: false})
	replaced, err := vip.Apply(change, nil)
	if err != nil || len(replaced.Exceptions("vip")) != 1 || replaced.Allowed("vip", Billing) || replaced.Allowed("trial", ManageKeys) {
		t.Fatalf("%+v %v", replaced.Profiles, err)
	}

	var unknown UnknownFeatureError
	if _, err := vip.Apply(Change{Default: map[Feature]bool{"root": true}}, nil); !errors.As(err, &unknown) || unknown.Feature != "root" {
		t.Fatalf("an unknown feature: %v", err)
	}
}
