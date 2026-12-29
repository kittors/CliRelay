// Package poolperiods tells a portal user how the account pools behind their
// requests renew: how much of the running allowance is gone, what each day took
// out of it, which day brings how much back, and what of it was theirs.
//
// It speaks per upstream family and in shares. The accounts, how many there are
// and what the whole pool cost are the tenant's business and stay out.
package poolperiods

import (
	"math"
	"slices"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/aiaccountstatus"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/servicestatus"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// aheadDays covers a weekly window; a longer one shows what falls into it.
const aheadDays = 7

// Answer is the body of the public route. Days and Ahead are local days; every
// per-day list has one entry per element of Days.
type Answer struct {
	Enabled bool `json:"enabled"`
	// Days ends with today, Ahead starts with tomorrow.
	Days  []string `json:"days,omitempty"`
	Ahead []string `json:"ahead,omitempty"`
	// TrackedSince is the first day shares are known for.
	TrackedSince string   `json:"tracked_since,omitempty"`
	Vendors      []Vendor `json:"vendors,omitempty"`
}

// Vendor is one upstream family's pool, seen through its main quota window.
type Vendor struct {
	Vendor        string `json:"vendor"`
	WindowSeconds int64  `json:"window_seconds"`
	// UsedPercent is how much of the running periods is gone, on average.
	UsedPercent *float64 `json:"used_percent,omitempty"`
	// Taken is the share of the allowance each day took, in percent; null where
	// no reading says.
	Taken []*float64 `json:"taken"`
	// Reset is the share of the pool that started over on each day, Early the
	// part of it that did so ahead of schedule.
	Reset []float64 `json:"reset"`
	Early []float64 `json:"early"`
	// Due are the resets to come, one per day.
	Due  []Due `json:"due"`
	Mine *Mine `json:"mine,omitempty"`
}

// Due is what the ordinary resets of one day bring.
type Due struct {
	Day string `json:"day"`
	// At is the first of them.
	At time.Time `json:"at"`
	// Share is how much of the pool starts over, Returns how much of its whole
	// allowance comes back with that, in percent.
	Share   float64 `json:"share"`
	Returns float64 `json:"returns"`
}

// Mine is what the caller sent through the pool per day.
type Mine struct {
	Requests []int64 `json:"requests"`
	Tokens   []int64 `json:"tokens"`
	// Cost has a day per entry as well, or none at all when it is withheld.
	Cost []float64 `json:"cost"`
}

// WithholdCosts leaves out what the caller's requests cost.
func (a *Answer) WithholdCosts() {
	for i := range a.Vendors {
		if mine := a.Vendors[i].Mine; mine != nil {
			mine.Cost = []float64{}
		}
	}
}

// Build sums the tenant's board up per family. now decides, in its own zone,
// which days lie ahead.
func Build(board aiaccountstatus.UsageBoard, mine []usage.ConsumerDay, now time.Time) Answer {
	answer := Answer{Enabled: true, Days: board.Days, TrackedSince: board.TrackedSince, Vendors: []Vendor{}}
	for i := 1; i <= aheadDays; i++ {
		answer.Ahead = append(answer.Ahead, now.AddDate(0, 0, i).Format(time.DateOnly))
	}
	pools := map[string][]member{}
	vendorOf := map[string]string{}
	var order []string
	for _, account := range board.Accounts {
		vendor, ok := servicestatus.VendorOfProvider(account.Provider)
		if !ok {
			continue
		}
		vendorOf[account.Subject] = vendor
		if account.Disabled || len(account.Windows) == 0 {
			continue
		}
		if _, seen := pools[vendor]; !seen {
			order = append(order, vendor)
		}
		// The first window is the main one.
		pools[vendor] = append(pools[vendor], member{account.Windows[0]})
	}
	for _, vendor := range order {
		view := summarize(sameWindow(pools[vendor]), board.Days, answer.Ahead, now)
		view.Vendor = vendor
		view.Mine = mineOf(vendor, vendorOf, mine, board.Days)
		answer.Vendors = append(answer.Vendors, view)
	}
	// The family the caller uses most is the one they came to see.
	slices.SortStableFunc(answer.Vendors, func(a, b Vendor) int { return int(b.Mine.total() - a.Mine.total()) })
	return answer
}

type member struct {
	aiaccountstatus.UsageBoardWindow
}

// sameWindow keeps the accounts whose main window lasts as long as most of
// them: a week and a month cannot be averaged. A tie goes to the longer one.
func sameWindow(members []member) []member {
	count := map[int64]int{}
	for _, m := range members {
		count[m.WindowSeconds]++
	}
	var main int64
	for seconds, n := range count {
		if n > count[main] || (n == count[main] && seconds > main) {
			main = seconds
		}
	}
	return slices.DeleteFunc(slices.Clone(members), func(m member) bool { return m.WindowSeconds != main })
}

func summarize(pool []member, days, ahead []string, now time.Time) Vendor {
	view := Vendor{
		WindowSeconds: pool[0].WindowSeconds, Due: []Due{},
		Taken: make([]*float64, len(days)), Reset: make([]float64, len(days)), Early: make([]float64, len(days)),
	}
	size := float64(len(pool))
	for i := range days {
		view.Taken[i] = average(pool, func(m member) *float64 { return m.Used[i] })
	}
	view.UsedPercent = average(pool, func(m member) *float64 {
		if running := m.running(now); running != nil {
			return running.UsedPercent
		}
		return nil
	})
	dayIndex := make(map[string]int, len(days))
	for i, day := range days {
		dayIndex[day] = i
	}
	due := map[string]*Due{}
	for _, m := range pool {
		for _, period := range m.Periods {
			if period.EndedAt == nil {
				continue
			}
			if i, ok := dayIndex[usage.LocalDayKeyAt(*period.EndedAt)]; ok {
				view.Reset[i] += 1 / size
				if period.Early {
					view.Early[i] += 1 / size
				}
			}
		}
		running := m.running(now)
		if running == nil {
			continue
		}
		day := usage.LocalDayKeyAt(running.DueAt)
		entry := due[day]
		if entry == nil {
			entry = &Due{Day: day, At: running.DueAt}
			due[day] = entry
		}
		if running.DueAt.Before(entry.At) {
			entry.At = running.DueAt
		}
		entry.Share += 1 / size
		if running.UsedPercent != nil {
			entry.Returns += *running.UsedPercent / size
		}
	}
	for i := range days {
		view.Reset[i], view.Early[i] = round(view.Reset[i], 3), round(view.Early[i], 3)
	}
	for _, entry := range due {
		if entry.Day > days[len(days)-1] && !slices.Contains(ahead, entry.Day) {
			continue
		}
		entry.Share, entry.Returns = round(entry.Share, 3), round(entry.Returns, 1)
		view.Due = append(view.Due, *entry)
	}
	slices.SortFunc(view.Due, func(a, b Due) int { return a.At.Compare(b.At) })
	return view
}

// running is the period that has not ended and is not overdue. An overdue one
// belongs to an account nobody has asked about since: where it stands now is
// not known.
func (m member) running(now time.Time) *aiaccountstatus.UsageBoardPeriod {
	if len(m.Periods) == 0 {
		return nil
	}
	last := &m.Periods[len(m.Periods)-1]
	if last.EndedAt != nil || !last.DueAt.After(now) {
		return nil
	}
	return last
}

func average(pool []member, value func(member) *float64) *float64 {
	var sum float64
	known := 0
	for _, m := range pool {
		if v := value(m); v != nil {
			sum += *v
			known++
		}
	}
	if known == 0 {
		return nil
	}
	mean := round(sum/float64(known), 1)
	return &mean
}

func mineOf(vendor string, vendorOf map[string]string, rows []usage.ConsumerDay, days []string) *Mine {
	n := len(days)
	mine := &Mine{Requests: make([]int64, n), Tokens: make([]int64, n), Cost: make([]float64, n)}
	for _, row := range rows {
		i := slices.Index(days, row.Day)
		if i < 0 || vendorOf[row.Subject] != vendor {
			continue
		}
		mine.Requests[i] += row.Requests
		mine.Tokens[i] += row.Tokens
		mine.Cost[i] += row.Cost
	}
	return mine
}

func (m *Mine) total() (requests int64) {
	for _, n := range m.Requests {
		requests += n
	}
	return requests
}

func round(value float64, digits int) float64 {
	scale := math.Pow10(digits)
	return math.Round(value*scale) / scale
}
