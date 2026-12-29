package announcement

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

var noon = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

func at(hours int) *time.Time {
	t := noon.Add(time.Duration(hours) * time.Hour)
	return &t
}

// Whether an announcement shows is read off the clock: before its start, while it
// runs, after its end, and without an end until somebody takes it down.
func TestStatusFollowsTheClock(t *testing.T) {
	for name, test := range map[string]struct {
		draft                 Draft
		now, inAnHour, inFive Status
	}{
		"at once":            {Draft{}, Live, Live, Live},
		"at once, two hours": {Draft{EndsAt: at(2)}, Live, Live, Over},
		"later":              {Draft{StartsAt: at(1)}, Scheduled, Live, Live},
		"later, two hours":   {Draft{StartsAt: at(1), EndsAt: at(3)}, Scheduled, Live, Over},
		"a start in the past": {
			Draft{StartsAt: at(-5)}, Live, Live, Live},
	} {
		test.draft.Body, test.draft.Audience = "text", Everyone
		item, err := test.draft.Create(noon)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if item.StartsAt.Before(noon) || !item.RevisedAt.Equal(item.StartsAt) {
			t.Errorf("%s: starts %s, revised %s", name, item.StartsAt, item.RevisedAt)
		}
		got := [...]Status{item.StatusAt(noon), item.StatusAt(*at(1)), item.StatusAt(*at(5))}
		if want := [...]Status{test.now, test.inAnHour, test.inFive}; got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
}

func TestEachAudienceReachesItsReaders(t *testing.T) {
	// Alice owns the laptop's key; nobody has an account for the script's.
	alice, bob := Reader{AccountID: "alice", OwnKeyIDs: []string{"laptop"}}, Reader{AccountID: "bob"}
	laptop, script := Reader{KeyID: "laptop"}, Reader{KeyID: "script"}
	for name, test := range map[string]struct {
		draft Draft
		want  []Reader
	}{
		"everyone":    {Draft{Audience: Everyone}, []Reader{alice, bob, laptop, script}},
		"all users":   {Draft{Audience: Accounts}, []Reader{alice, bob}},
		"all keys":    {Draft{Audience: Keys}, []Reader{laptop, script}},
		"one user":    {Draft{Audience: Selected, AccountIDs: []string{"alice"}}, []Reader{alice}},
		"one key":     {Draft{Audience: Selected, KeyIDs: []string{"script"}}, []Reader{script}},
		"one of each": {Draft{Audience: Selected, AccountIDs: []string{"bob"}, KeyIDs: []string{"laptop"}}, []Reader{alice, bob, laptop}},
		// An id of the other kind must not match.
		"ids swapped": {Draft{Audience: Selected, AccountIDs: []string{"laptop"}, KeyIDs: []string{"alice"}}, nil},
	} {
		test.draft.Body = "text"
		item, err := test.draft.Create(noon)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, reader := range []Reader{alice, bob, laptop, script, {}} {
			same := func(r Reader) bool { return r.AccountID == reader.AccountID && r.KeyID == reader.KeyID }
			want := slices.ContainsFunc(test.want, same) || (test.draft.Audience == Everyone && same(Reader{}))
			if got := item.For(reader); got != want {
				t.Errorf("%s: %+v reads it: %v, want %v", name, reader, got, want)
			}
		}
	}
	// Ids left over from another choice in the form are not kept.
	item, err := Draft{Body: "text", Audience: Keys, AccountIDs: []string{"alice"}, KeyIDs: []string{"laptop"}}.Create(noon)
	if err != nil || len(item.AccountIDs)+len(item.KeyIDs) != 0 {
		t.Fatalf("%+v %v", item, err)
	}
}

func TestDraftsThatSayNothingOrTooMuch(t *testing.T) {
	many := make([]string, MaxSelected+1)
	for i := range many {
		many[i] = strings.Repeat("x", i+1)
	}
	for name, test := range map[string]struct {
		draft Draft
		want  error
	}{
		"blank":            {Draft{Body: "  \n", Audience: Everyone}, ErrNoBody},
		"long title":       {Draft{Title: strings.Repeat("题", MaxTitleRunes+1), Body: "x", Audience: Everyone}, ErrTitleTooLong},
		"long body":        {Draft{Body: strings.Repeat("字", MaxBodyRunes+1), Audience: Everyone}, ErrBodyTooLong},
		"the longest":      {Draft{Title: strings.Repeat("题", MaxTitleRunes), Body: strings.Repeat("字", MaxBodyRunes), Audience: Everyone}, nil},
		"unknown level":    {Draft{Body: "x", Audience: Everyone, Level: "loud"}, ErrUnknownLevel},
		"no audience":      {Draft{Body: "x"}, ErrUnknownAudience},
		"nobody":           {Draft{Body: "x", Audience: Selected, AccountIDs: []string{" "}}, ErrNobodySelected},
		"too many":         {Draft{Body: "x", Audience: Selected, KeyIDs: many}, ErrTooManySelected},
		"over already":     {Draft{Body: "x", Audience: Everyone, EndsAt: at(-1)}, ErrEndsTooEarly},
		"ends as it shows": {Draft{Body: "x", Audience: Everyone, StartsAt: at(2), EndsAt: at(2)}, ErrEndsTooEarly},
	} {
		if _, err := test.draft.Create(noon); !errors.Is(err, test.want) {
			t.Errorf("%s: %v, want %v", name, err, test.want)
		}
	}
}

// Who has put an announcement away sees it again once its text has changed, and
// not for a corrected typo or a new end.
func TestAnEditShowsAgainUnlessItIsQuiet(t *testing.T) {
	first, err := Draft{Body: "maintenance tonite", Audience: Everyone}.Create(noon)
	if err != nil {
		t.Fatal(err)
	}
	first.ID = "a"
	edit := func(current Announcement, draft Draft, now time.Time) Announcement {
		t.Helper()
		draft.Audience = Everyone
		next, err := draft.Apply(current, now)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	quiet := edit(first, Draft{Body: "maintenance tonight", Quiet: true, StartsAt: at(9)}, *at(1))
	if !quiet.RevisedAt.Equal(noon) || !quiet.StartsAt.Equal(noon) || quiet.Body != "maintenance tonight" {
		t.Fatalf("a quiet edit of one that shows: %+v", quiet)
	}
	if longer := edit(first, Draft{Body: first.Body, EndsAt: at(8)}, *at(1)); !longer.RevisedAt.Equal(noon) || longer.EndsAt == nil {
		t.Fatalf("only a new end: %+v", longer)
	}
	if loud := edit(first, Draft{Body: "maintenance tomorrow"}, *at(1)); !loud.RevisedAt.Equal(*at(1)) {
		t.Fatalf("a new text: %+v", loud)
	}

	// One that has not started can still move, or start now.
	later := edit(Announcement{ID: "b", StartsAt: *at(3)}, Draft{Body: "x", StartsAt: at(5)}, noon)
	if later.StatusAt(noon) != Scheduled || !later.StartsAt.Equal(*at(5)) || !later.RevisedAt.Equal(*at(5)) {
		t.Fatalf("moved: %+v", later)
	}
	if now := edit(later, Draft{Body: "x"}, *at(1)); now.StatusAt(*at(1)) != Live || !now.StartsAt.Equal(*at(1)) {
		t.Fatalf("started early: %+v", now)
	}
	if _, err := (Draft{Body: "x", Audience: Everyone}).Apply(Announcement{ID: "c", StartsAt: *at(-3), EndsAt: at(-1)}, noon); !errors.Is(err, ErrOver) {
		t.Fatalf("one that is over: %v", err)
	}
}

func TestImportantOnesComeFirst(t *testing.T) {
	items := []Announcement{
		{ID: "old", Level: Normal, StartsAt: *at(-3)}, {ID: "new", Level: Normal, StartsAt: *at(-1)},
		{ID: "old important", Level: Important, StartsAt: *at(-9)}, {ID: "new important", Level: Important, StartsAt: *at(-2)},
	}
	Sort(items)
	var got []string
	for _, item := range items {
		got = append(got, item.ID)
	}
	if want := []string{"new important", "old important", "new", "old"}; !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}
