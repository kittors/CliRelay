// Package tutorial keeps the pages that explain to a tenant's users how to use
// the gateway from their own computer.
//
// The panel ships some of its own, with pictures and in every language it speaks.
// They are named here by an id only (Builtin). A tenant can write others, usually
// starting from a copy of one of those, and chooses which ones the portal shows
// and which ones the page that looks an API key up.
package tutorial

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxTitleRunes   = 60
	MaxSummaryRunes = 200
	MaxBodyRunes    = 60_000
	// MaxPerTenant bounds what a tenant writes, MaxSelected what one page shows.
	MaxPerTenant = 50
	MaxSelected  = 10
	// MaxImageBytes bounds one picture; the panel makes them smaller before it
	// sends them. MaxImages is how many a tenant keeps.
	MaxImageBytes = 3 << 20
	MaxImages     = 300
)

var (
	ErrNoTitle        = errors.New("the tutorial has no title")
	ErrTitleTooLong   = errors.New("the title of the tutorial is too long")
	ErrSummaryTooLong = errors.New("the summary of the tutorial is too long")
	ErrNoBody         = errors.New("the tutorial has no text")
	ErrBodyTooLong    = errors.New("the tutorial is too long")
	ErrTooMany        = errors.New("the tenant has as many tutorials as it can keep")
	ErrNotAnImage     = errors.New("not a PNG, JPEG, GIF or WebP picture")
	ErrImageTooLarge  = errors.New("the picture is too large")
	ErrTooManyImages  = errors.New("the tenant has as many pictures as it can keep")
	// ErrUnknownTutorial is a choice of a tutorial that does not exist.
	ErrUnknownTutorial = errors.New("unknown tutorial")
	ErrTooManySelected = errors.New("too many tutorials for one page")
)

// Tutorial is one a tenant wrote. Body is Markdown; what it may contain beyond
// that, such as the reader's own key, is the panel's business.
type Tutorial struct {
	ID       string `json:"id"`
	TenantID string `json:"-"`
	Title    string `json:"title"`
	Summary  string `json:"summary"`
	Body     string `json:"body"`
	// BasedOn is the built-in one it was copied from, or empty.
	BasedOn string `json:"based_on,omitempty"`

	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedBy string    `json:"updated_by"`
	UpdatedAt time.Time `json:"updated_at"`
	Version   int64     `json:"version"`
}

// Draft is what somebody writes.
type Draft struct {
	Title   string `json:"title"`
	Summary string `json:"summary"`
	Body    string `json:"body"`
	BasedOn string `json:"based_on"`
	// Version is the one the editor started from, 0 for a new tutorial.
	Version int64 `json:"version"`
}

func (d Draft) checked() (Draft, error) {
	d.Title, d.Summary, d.Body = strings.TrimSpace(d.Title), strings.TrimSpace(d.Summary), strings.TrimSpace(d.Body)
	if !Builtin(d.BasedOn) {
		d.BasedOn = ""
	}
	switch {
	case d.Title == "":
		return d, ErrNoTitle
	case utf8.RuneCountInString(d.Title) > MaxTitleRunes:
		return d, ErrTitleTooLong
	case utf8.RuneCountInString(d.Summary) > MaxSummaryRunes:
		return d, ErrSummaryTooLong
	case d.Body == "":
		return d, ErrNoBody
	case utf8.RuneCountInString(d.Body) > MaxBodyRunes:
		return d, ErrBodyTooLong
	}
	return d, nil
}

var builtinID = regexp.MustCompile(`^builtin:[a-z0-9-]{1,40}$`)

// Builtin reports whether id names one of the panel's own. Which ones there are
// depends on the panel, so one it does not have is skipped there.
func Builtin(id string) bool { return builtinID.MatchString(id) }

// SettingKey is the tenant's runtime_settings row for Selection.
const SettingKey = "portal-tutorials"

// Selection is which tutorials each page shows, in this order. A page nobody has
// chosen for shows the built-in ones.
type Selection struct {
	Account []string `json:"account"`
	Key     []string `json:"key"`
}

// Defaults is what a page shows until somebody chooses.
func Defaults() []string { return []string{"builtin:magpie", "builtin:codex"} }

// Normalized fills in the defaults. An empty list is a choice: none.
func (s Selection) Normalized() Selection {
	if s.Account == nil {
		s.Account = Defaults()
	}
	if s.Key == nil {
		s.Key = Defaults()
	}
	return s
}

// SelectionChange changes the pages it mentions.
type SelectionChange struct {
	Account *[]string `json:"account"`
	Key     *[]string `json:"key"`
}

// Apply makes the change. exists tells which of the tenant's own there are: a new
// choice has to name one, while one that was deleted since is dropped quietly.
func (s Selection) Apply(change SelectionChange, exists func(id string) bool) (Selection, error) {
	known := func(id string) bool { return Builtin(id) || exists(id) }
	next := s.Normalized()
	for _, page := range []struct {
		stored *[]string
		chosen *[]string
	}{{&next.Account, change.Account}, {&next.Key, change.Key}} {
		if page.chosen == nil {
			*page.stored = slices.DeleteFunc(slices.Clone(*page.stored), func(id string) bool { return !known(id) })
			continue
		}
		ids := []string{}
		for _, id := range *page.chosen {
			id = strings.TrimSpace(id)
			if !known(id) {
				return Selection{}, ErrUnknownTutorial
			}
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		if len(ids) > MaxSelected {
			return Selection{}, ErrTooManySelected
		}
		*page.stored = ids
	}
	return next, nil
}
