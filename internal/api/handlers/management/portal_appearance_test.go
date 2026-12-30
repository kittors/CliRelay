package management

import (
	"net/http"
	"testing"
)

// The tenant's look reaches a portal account through /auth/me and everyone the
// page answers through the usage summary, a key nobody has excepted.
func TestPortalAppearanceReachesThePortal(t *testing.T) {
	p := newPortalPages(t)
	const defaults = `{"keys_view":"cards","density":"comfortable","text_size":"standard","width":"standard"}`
	if got := p.call(http.MethodGet, "/portal-appearance", "", http.StatusOK); got != defaults {
		t.Fatalf("before anybody chose: %s", got)
	}
	// One question at a time: the other answers stay.
	p.call(http.MethodPut, "/portal-appearance", `{"keys_view":"table"}`, http.StatusOK)
	const chosen = `{"keys_view":"table","density":"compact","text_size":"large","width":"standard"}`
	if got := p.call(http.MethodPut, "/portal-appearance", `{"density":"compact","text_size":"large"}`, http.StatusOK); got != chosen {
		t.Fatalf("saved %s, want %s", got, chosen)
	}
	p.call(http.MethodPut, "/portal-appearance", `{"width":"wide","text_size":"huge"}`, http.StatusBadRequest)
	if got := p.call(http.MethodGet, "/portal-appearance", "", http.StatusOK); got != chosen {
		t.Fatalf("a refused change was saved in part: %s", got)
	}

	me := p.page(http.MethodGet, "/portal/me", alicePortal, "")
	for where, look := range map[string]any{
		"the account":         at(me, "portal_appearance"),
		"its usage":           at(p.summary(alicePortal, ""), "appearance"),
		"a key without owner": at(p.summary("", p.loose.Key), "appearance"),
		"a key looked up":     at(p.summary("", p.owned.Key), "appearance"),
	} {
		if at(look, "keys_view") != "table" || at(look, "text_size") != "large" || at(look, "width") != "standard" {
			t.Errorf("%s gets %v", where, look)
		}
	}
	if look := at(p.summary("", "sk-not-a-key"), "appearance"); look != nil {
		t.Errorf("a key nobody has gets %v", look)
	}
}
