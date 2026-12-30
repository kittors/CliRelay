package tutorial

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestSelection(t *testing.T) {
	const mine, gone = "3f0c1a52-6a7a-4a53-9a0b-0d9c5a1f7a11", "3f0c1a52-6a7a-4a53-9a0b-0d9c5a1f7a22"
	exists := func(id string) bool { return id == mine }
	ids := func(list ...string) *[]string { return &list }

	fresh := Selection{}.Normalized()
	if !slices.Equal(fresh.Account, Defaults()) || !slices.Equal(fresh.Key, Defaults()) {
		t.Fatalf("before anybody chose: %+v", fresh)
	}
	next, err := fresh.Apply(SelectionChange{Key: ids(mine, "builtin:codex", mine)}, exists)
	if err != nil || !slices.Equal(next.Key, []string{mine, "builtin:codex"}) || !slices.Equal(next.Account, Defaults()) {
		t.Fatalf("one page, in the order chosen: %+v %v", next, err)
	}
	// Showing none is a choice, and stays one when it is stored.
	none, err := next.Apply(SelectionChange{Account: ids()}, exists)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(none)
	if err != nil {
		t.Fatal(err)
	}
	var stored Selection
	if err := json.Unmarshal(raw, &stored); err != nil || len(stored.Normalized().Account) != 0 {
		t.Fatalf("stored %s", raw)
	}
	// One that was deleted since goes with the next change.
	stale := Selection{Account: []string{gone, mine}, Key: []string{gone}}
	if next, err = stale.Apply(SelectionChange{Key: ids("builtin:magpie")}, exists); err != nil || !slices.Equal(next.Account, []string{mine}) {
		t.Fatalf("%+v %v", next, err)
	}
	for name, change := range map[string]SelectionChange{"a deleted one": {Account: ids(gone)}, "no id at all": {Key: ids("builtin:")}} {
		if _, err := fresh.Apply(change, exists); !errors.Is(err, ErrUnknownTutorial) {
			t.Errorf("%s was taken: %v", name, err)
		}
	}
	many := []string{}
	for i := range MaxSelected + 1 {
		many = append(many, "builtin:n"+string(rune('a'+i)))
	}
	if _, err := fresh.Apply(SelectionChange{Account: &many}, exists); !errors.Is(err, ErrTooManySelected) {
		t.Errorf("%d for one page: %v", len(many), err)
	}
}

func TestDraft(t *testing.T) {
	good := Draft{Title: " Setup ", Body: "text\n", BasedOn: "builtin:magpie"}
	if got, err := good.checked(); err != nil || got.Title != "Setup" || got.Body != "text" || got.BasedOn != "builtin:magpie" {
		t.Fatalf("%+v %v", got, err)
	}
	for _, test := range []struct {
		draft Draft
		want  error
	}{
		{Draft{Body: "x"}, ErrNoTitle},
		{Draft{Title: strings.Repeat("字", MaxTitleRunes+1), Body: "x"}, ErrTitleTooLong},
		{Draft{Title: "t", Summary: strings.Repeat("字", MaxSummaryRunes+1), Body: "x"}, ErrSummaryTooLong},
		{Draft{Title: "t", Body: " \n"}, ErrNoBody},
		{Draft{Title: "t", Body: strings.Repeat("字", MaxBodyRunes+1)}, ErrBodyTooLong},
	} {
		if _, err := test.draft.checked(); !errors.Is(err, test.want) {
			t.Errorf("%v, want %v", err, test.want)
		}
	}
	if got, _ := (Draft{Title: "t", Body: "x", BasedOn: "<script>"}).checked(); got.BasedOn != "" {
		t.Errorf("based on %q", got.BasedOn)
	}
}
