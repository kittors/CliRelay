package portalaccess

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestSettingsStartWithWhatThePortalAlreadyHad(t *testing.T) {
	var none Settings
	for _, feature := range Features() {
		if want := feature != QuotaResets && feature != ResetPeriods; none.Allowed("", feature) != want || none.Allowed("any", feature) != want {
			t.Errorf("%s: %v before the tenant decides, want %v", feature, !want, want)
		}
	}
	if none.AllowsAnyone(QuotaResets) {
		t.Error("nobody has the news from outside until the tenant gives it to someone")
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

	var unknown UnknownFeatureError
	if _, err := vip.Apply(Change{Default: map[Feature]bool{"root": true}}, nil); !errors.As(err, &unknown) || unknown.Feature != "root" {
		t.Fatalf("an unknown feature: %v", err)
	}
}
