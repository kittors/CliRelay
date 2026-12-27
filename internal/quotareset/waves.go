package quotareset

import (
	"sort"
	"time"
)

// Refill is one account's allowance going back up between two readings.
type Refill struct {
	Subject string
	// At is the reading that first showed it.
	At time.Time
	// DueAt is when the allowance was going to come back anyway.
	DueAt time.Time
}

// earlySlack is how close to its due time a refill still counts as the ordinary
// one: readings are minutes apart and upstream rounds its reset times.
const earlySlack = 10 * time.Minute

func (r Refill) early() bool { return r.At.Before(r.DueAt.Add(-earlySlack)) }

// waveGap separates two waves. Upstream refills accounts over an hour or two,
// and has announced resets as close as a day apart.
const waveGap = 6 * time.Hour

// Wave is a reset upstream handed out early, as the tenant's accounts saw it.
type Wave struct {
	// StartedAt and EndedAt are the first and the last account to get it.
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	// Accounts got it, out of the Total being watched.
	Accounts int `json:"accounts"`
	Total    int `json:"total"`
}

// Share is the part of the accounts that got it, between 0 and 1.
func (w Wave) Share() float64 {
	if w.Total <= 0 {
		return 0
	}
	return float64(min(w.Accounts, w.Total)) / float64(w.Total)
}

// Waves groups the early refills of total watched accounts, newest first.
//
// One account on its own is not a wave unless it is the only one: an owner who
// changes plan, or spends a reset card they had kept, refills that one account
// and nobody else's.
func Waves(refills []Refill, total int) []Wave {
	early := make([]Refill, 0, len(refills))
	for _, refill := range refills {
		if refill.early() {
			early = append(early, refill)
		}
	}
	sort.Slice(early, func(i, j int) bool { return early[i].At.Before(early[j].At) })
	var waves []Wave
	seen := map[string]bool{}
	flush := func(group []Refill) {
		if len(group) == 0 || (len(seen) < 2 && total > 1) {
			return
		}
		waves = append(waves, Wave{StartedAt: group[0].At, EndedAt: group[len(group)-1].At, Accounts: len(seen), Total: max(total, len(seen))})
	}
	start := 0
	for i, refill := range early {
		if i > start && (refill.At.Sub(early[i-1].At) > waveGap || seen[refill.Subject]) {
			flush(early[start:i])
			start, seen = i, map[string]bool{}
		}
		seen[refill.Subject] = true
	}
	flush(early[start:])
	sort.Slice(waves, func(i, j int) bool { return waves[i].StartedAt.After(waves[j].StartedAt) })
	return waves
}
