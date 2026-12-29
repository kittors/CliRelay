// Package announcement keeps what an operator tells the people who use the
// gateway: the users of the portal and whoever looks an API key up.
//
// An announcement has an audience, a moment it starts to show and, if the
// operator wants, one it stops at. Nothing runs at those moments: whether it
// shows is read off the clock whenever somebody opens the page, so it is on time
// on every node and after a restart. What is over stays in the operator's list.
package announcement

import (
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Audience says who an announcement is for.
type Audience string

const (
	// Everyone is every portal account and whoever looks an API key up.
	Everyone Audience = "everyone"
	// Accounts is every portal account.
	Accounts Audience = "accounts"
	// Keys is whoever looks an API key up, of a portal account or without one.
	Keys Audience = "keys"
	// Selected is the accounts and the keys the announcement lists.
	Selected Audience = "selected"
)

// Level is how loud an announcement is.
type Level string

const (
	Normal    Level = "normal"
	Important Level = "important"
)

const (
	MaxTitleRunes = 60
	MaxBodyRunes  = 2000
	// MaxSelected bounds the accounts and the keys one announcement lists.
	MaxSelected = 500
)

var (
	ErrNoBody          = errors.New("the announcement has no text")
	ErrTitleTooLong    = errors.New("the title of the announcement is too long")
	ErrBodyTooLong     = errors.New("the announcement is too long")
	ErrUnknownLevel    = errors.New("unknown announcement level")
	ErrUnknownAudience = errors.New("unknown announcement audience")
	ErrNobodySelected  = errors.New("the announcement is for nobody")
	ErrTooManySelected = errors.New("the announcement lists too many accounts or keys")
	ErrEndsTooEarly    = errors.New("the announcement would be over before it shows")
	// ErrOver is returned for a change of an announcement that is over: what the
	// users were told stays on record, and saying it again is a new one.
	ErrOver = errors.New("the announcement is over")
)

// Status is where an announcement stands at a moment.
type Status string

const (
	Scheduled Status = "scheduled"
	Live      Status = "live"
	Over      Status = "over"
)

// Announcement is one message.
type Announcement struct {
	ID       string `json:"id"`
	TenantID string `json:"-"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	Level    Level  `json:"level"`

	Audience Audience `json:"audience"`
	// AccountIDs and KeyIDs are who a Selected one is for, empty for the others.
	AccountIDs []string `json:"account_ids"`
	KeyIDs     []string `json:"key_ids"`

	StartsAt time.Time `json:"starts_at"`
	// EndsAt is nil for one that shows until it is taken down. Taking it down
	// sets it.
	EndsAt *time.Time `json:"ends_at,omitempty"`
	// RevisedAt is what a page remembers once a user has put the announcement
	// away: it shows again when this moves, which a quiet edit does not do.
	RevisedAt time.Time `json:"revised_at"`

	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedBy string    `json:"updated_by"`
	UpdatedAt time.Time `json:"updated_at"`
	Version   int64     `json:"version"`
}

// StatusAt is where the announcement stands at now.
func (a Announcement) StatusAt(now time.Time) Status {
	switch {
	case a.EndsAt != nil && !a.EndsAt.After(now):
		return Over
	case a.StartsAt.After(now):
		return Scheduled
	default:
		return Live
	}
}

// Reader is who opens a page: a portal account, or the holder of a key. One of
// the two is set.
type Reader struct {
	AccountID string
	KeyID     string
	// OwnKeyIDs are the keys of AccountID. An announcement for one of them reaches
	// the account too: whoever has a portal account opens the portal, and not the
	// page that looks a key up.
	OwnKeyIDs []string
}

// For reports whether the announcement is addressed to reader.
func (a Announcement) For(reader Reader) bool {
	switch a.Audience {
	case Everyone:
		return true
	case Accounts:
		return reader.AccountID != ""
	case Keys:
		return reader.KeyID != ""
	case Selected:
		return (reader.AccountID != "" && slices.Contains(a.AccountIDs, reader.AccountID)) ||
			(reader.KeyID != "" && slices.Contains(a.KeyIDs, reader.KeyID)) ||
			slices.ContainsFunc(reader.OwnKeyIDs, func(id string) bool { return slices.Contains(a.KeyIDs, id) })
	default:
		return false
	}
}

// Draft is what the operator writes.
type Draft struct {
	Title      string   `json:"title"`
	Body       string   `json:"body"`
	Level      Level    `json:"level"`
	Audience   Audience `json:"audience"`
	AccountIDs []string `json:"account_ids"`
	KeyIDs     []string `json:"key_ids"`
	// StartsAt is nil, or in the past, for an announcement that shows at once.
	StartsAt *time.Time `json:"starts_at"`
	EndsAt   *time.Time `json:"ends_at"`
	// Quiet is for a corrected typo: who has put the announcement away is not
	// shown it again.
	Quiet bool `json:"quiet"`
	// Version is the one the editor started from. Two people may change an
	// announcement at the same time, and the second must not replace the first
	// unseen.
	Version int64 `json:"version"`
}

// Create is a new announcement of the draft.
func (d Draft) Create(now time.Time) (Announcement, error) {
	return d.Apply(Announcement{}, now)
}

// Apply returns current with the draft applied at now. A zero current is a new
// announcement.
func (d Draft) Apply(current Announcement, now time.Time) (Announcement, error) {
	now = now.UTC().Truncate(time.Second)
	isNew := current.ID == ""
	status := Scheduled
	if !isNew {
		status = current.StatusAt(now)
	}
	if status == Over {
		return Announcement{}, ErrOver
	}
	next := current
	next.Title, next.Body = strings.TrimSpace(d.Title), strings.TrimSpace(d.Body)
	next.Level, next.Audience = d.Level, d.Audience
	if next.Level == "" {
		next.Level = Normal
	}
	next.AccountIDs, next.KeyIDs = []string{}, []string{}
	if d.Audience == Selected {
		next.AccountIDs, next.KeyIDs = uniqueIDs(d.AccountIDs), uniqueIDs(d.KeyIDs)
	}

	// One that already shows has started when it did.
	if status == Scheduled {
		next.StartsAt = now
		if d.StartsAt != nil && d.StartsAt.After(now) {
			next.StartsAt = d.StartsAt.UTC().Truncate(time.Second)
		}
	}
	next.EndsAt = nil
	if d.EndsAt != nil {
		at := d.EndsAt.UTC().Truncate(time.Second)
		next.EndsAt = &at
	}
	switch {
	case status == Scheduled:
		next.RevisedAt = next.StartsAt
	case !d.Quiet && (next.Title != current.Title || next.Body != current.Body):
		next.RevisedAt = now
	}
	return next, next.validate(now)
}

func (a Announcement) validate(now time.Time) error {
	switch {
	case a.Body == "":
		return ErrNoBody
	case utf8.RuneCountInString(a.Title) > MaxTitleRunes:
		return ErrTitleTooLong
	case utf8.RuneCountInString(a.Body) > MaxBodyRunes:
		return ErrBodyTooLong
	case a.Level != Normal && a.Level != Important:
		return ErrUnknownLevel
	case !slices.Contains([]Audience{Everyone, Accounts, Keys, Selected}, a.Audience):
		return ErrUnknownAudience
	case a.Audience == Selected && len(a.AccountIDs)+len(a.KeyIDs) == 0:
		return ErrNobodySelected
	case len(a.AccountIDs) > MaxSelected || len(a.KeyIDs) > MaxSelected:
		return ErrTooManySelected
	case a.EndsAt != nil && (!a.EndsAt.After(a.StartsAt) || !a.EndsAt.After(now)):
		return ErrEndsTooEarly
	default:
		return nil
	}
}

func uniqueIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// Sort puts what a reader should see first in front: the important ones, then
// the latest.
func Sort(items []Announcement) {
	slices.SortStableFunc(items, func(a, b Announcement) int {
		if a.Level != b.Level {
			if a.Level == Important {
				return -1
			}
			return 1
		}
		return b.StartsAt.Compare(a.StartsAt)
	})
}
