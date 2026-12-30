package management

import (
	"net/http"
	"testing"
)

// The tenant's look reaches a portal account through /auth/me and everyone the
// page answers through the usage summary, a key nobody has excepted. Whoever
// looks a key up gets the one for that.
func TestPortalAppearanceReachesThePortal(t *testing.T) {
	p := newPortalPages(t)
	const key = `,"key":{"density":"comfortable","text_size":"standard","width":"standard"}}`
	const defaults = `{"keys_view":"cards","density":"comfortable","text_size":"standard","width":"standard"` + key
	if got := p.call(http.MethodGet, "/portal-appearance", "", http.StatusOK); got != defaults {
		t.Fatalf("before anybody chose: %s", got)
	}
	// One question at a time: the other answers stay.
	p.call(http.MethodPut, "/portal-appearance", `{"keys_view":"table"}`, http.StatusOK)
	const chosen = `{"keys_view":"table","density":"compact","text_size":"large","width":"standard"` + key
	if got := p.call(http.MethodPut, "/portal-appearance", `{"density":"compact","text_size":"large"}`, http.StatusOK); got != chosen {
		t.Fatalf("saved %s, want %s", got, chosen)
	}
	p.call(http.MethodPut, "/portal-appearance", `{"width":"wide","text_size":"huge"}`, http.StatusBadRequest)
	if got := p.call(http.MethodGet, "/portal-appearance", "", http.StatusOK); got != chosen {
		t.Fatalf("a refused change was saved in part: %s", got)
	}

	p.call(http.MethodPut, "/portal-appearance", `{"key":{"width":"full"}}`, http.StatusOK)
	me := p.page(http.MethodGet, "/portal/me", alicePortal, "")
	for where, got := range map[string]struct {
		look        any
		text, width string
	}{
		"the account":         {at(me, "portal_appearance"), "large", "standard"},
		"its usage":           {at(p.summary(alicePortal, ""), "appearance"), "large", "standard"},
		"a key without owner": {at(p.summary("", p.loose.Key), "appearance"), "standard", "full"},
		"a key looked up":     {at(p.summary("", p.owned.Key), "appearance"), "standard", "full"},
	} {
		if at(got.look, "text_size") != got.text || at(got.look, "width") != got.width || at(got.look, "key") != nil {
			t.Errorf("%s gets %v", where, got.look)
		}
	}
	if look := at(p.summary("", "sk-not-a-key"), "appearance"); look != nil {
		t.Errorf("a key nobody has gets %v", look)
	}
}
