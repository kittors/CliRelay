// Package quotareset answers whether Codex has handed out its quota again
// before it was due, which upstream does without telling anyone's client.
//
// There are two witnesses and they know different things:
//
//   - The tenant's own accounts. The gateway keeps reading how much quota each
//     one has left, so an allowance that jumps back up ahead of schedule is a
//     reset that really arrived, with the minute it arrived (see waves.go).
//   - A public page that follows the announcements (see page.go). It knows what
//     is promised and what was confirmed, but not when an account got it.
//
// A portal user is told shares, never how many accounts there are.
package quotareset

import "time"

// Text is one piece of wording in the languages the page publishes.
type Text struct {
	ZH string `json:"zh"`
	EN string `json:"en"`
}

func (t Text) empty() bool { return t.ZH == "" && t.EN == "" }

const (
	// KindDirect puts the allowance itself back to full.
	KindDirect = "direct"
	// KindCard is a reset the account holder keeps and spends when they like.
	KindCard = "card"
	// ConfirmedOfficial and ConfirmedOwner say who vouches for an event: a post
	// from upstream, or the people who run the page.
	ConfirmedOfficial = "official"
	ConfirmedOwner    = "owner"
)

// Event is one reset the page has recorded as finished.
type Event struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Confirmed string `json:"confirmed"`
	// Date is the day it was confirmed, in Beijing, as 2006-01-02. The page says
	// itself that it is not the day the quota arrived.
	Date   string `json:"date"`
	Title  Text   `json:"title"`
	Detail Text   `json:"detail"`
	URL    string `json:"url,omitempty"`
}

// Upcoming is a reset that has been announced and not confirmed yet.
type Upcoming struct {
	ID       string     `json:"id"`
	Detail   Text       `json:"detail"`
	Deadline *time.Time `json:"deadline,omitempty"`
	URL      string     `json:"url,omitempty"`
}

// Page is what one reading of the public page says.
type Page struct {
	// UpdatedAt is when its editors last touched it.
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
	Upcoming  *Upcoming  `json:"upcoming,omitempty"`
	Events    []Event    `json:"events"`
}

// Feed is the last good reading, and how the readings are going.
type Feed struct {
	Page
	// CheckedAt is the last time the page was read successfully.
	CheckedAt time.Time `json:"checked_at"`
	// FailedAt and Error describe the readings since then, if they failed.
	FailedAt *time.Time `json:"failed_at,omitempty"`
	Error    string     `json:"error,omitempty"`
}
