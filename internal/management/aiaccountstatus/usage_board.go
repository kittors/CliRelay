package aiaccountstatus

import (
	"slices"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// The usage board answers what the account list cannot: what each reset period
// came to, not only the running one, and what each day took out of it.

// UsageBoardAccount names an account to report on. Several credentials may stand
// for one physical account; the caller lists it once.
type UsageBoardAccount struct {
	Subject  string
	Name     string
	Provider string
	Disabled bool
}

// UsageBoard is the body of GET /ai-accounts/usage-board. Every per-day list has
// one entry per element of Days.
type UsageBoard struct {
	GeneratedAt time.Time `json:"generated_at"`
	Days        []string  `json:"days"`
	// TrackedSince is the first day shares are known for; costs and requests go
	// back further.
	TrackedSince string                  `json:"tracked_since,omitempty"`
	Accounts     []UsageBoardAccountView `json:"accounts"`
}

// UsageBoardAccountView is one account's row.
type UsageBoardAccountView struct {
	Subject  string             `json:"subject"`
	Name     string             `json:"name"`
	Provider string             `json:"provider"`
	Plan     string             `json:"plan,omitempty"`
	Disabled bool               `json:"disabled,omitempty"`
	Daily    UsageBoardDaily    `json:"daily"`
	Windows  []UsageBoardWindow `json:"windows"`
}

// UsageBoardDaily is what the account used per day, from every tenant that may
// use it, like the figures on its card.
type UsageBoardDaily struct {
	Requests []int64   `json:"requests"`
	Failures []int64   `json:"failures"`
	Tokens   []int64   `json:"tokens"`
	Cost     []float64 `json:"cost"`
}

// UsageBoardWindow is one of the account's quota windows, the main one first.
type UsageBoardWindow struct {
	Key           string `json:"key"`
	Label         string `json:"label,omitempty"`
	WindowSeconds int64  `json:"window_seconds"`
	// Used is the share of the window's allowance each day took; null where no
	// reading says. A day can pass 100 when the window was refilled during it.
	Used    []*float64         `json:"used"`
	Periods []UsageBoardPeriod `json:"periods"`
}

// UsageBoardPeriod is one reset period, oldest first in its list.
type UsageBoardPeriod struct {
	StartedAt time.Time `json:"started_at"`
	DueAt     time.Time `json:"due_at"`
	// EndedAt is missing while the period runs.
	EndedAt *time.Time `json:"ended_at,omitempty"`
	Early   bool       `json:"early,omitempty"`
	// UsedPercent is missing for periods from before the history.
	UsedPercent *float64 `json:"used_percent,omitempty"`
	// UsedByDay splits UsedPercent by local day, for windows that last longer
	// than one. The days the account was not watched on are missing.
	UsedByDay map[string]float64 `json:"used_by_day,omitempty"`
	// Usage is missing for windows whose requests cannot be told apart.
	Usage *UsageBoardTotals `json:"usage,omitempty"`
}

// UsageBoardTotals is what the requests of a period came to.
type UsageBoardTotals struct {
	Requests int64   `json:"requests"`
	Failures int64   `json:"failures"`
	Tokens   int64   `json:"tokens"`
	Cost     float64 `json:"cost"`
}

func boardTotals(totals usage.UsageTotals) *UsageBoardTotals {
	return &UsageBoardTotals{Requests: totals.Requests, Failures: totals.Failures, Tokens: totals.Tokens, Cost: totals.Cost}
}

// UsageBoardOptions says how much of the board is wanted.
type UsageBoardOptions struct {
	Days int
	// Overview leaves out the periods of windows shorter than a day. A five-hour
	// window goes through some four hundred of them in ninety days: with hundreds
	// of accounts they are nearly all of the answer, and the list of accounts
	// draws none of them.
	Overview bool
}

// BuildUsageBoard reports on the accounts over the last local days, today
// included. Disabled accounts that used nothing in that time are left out.
func BuildUsageBoard(accounts []UsageBoardAccount, options UsageBoardOptions, now time.Time) (UsageBoard, error) {
	board := UsageBoard{GeneratedAt: now.UTC(), Days: usage.LocalDayKeys(options.Days), Accounts: []UsageBoardAccountView{}}
	if len(accounts) == 0 || len(board.Days) == 0 {
		return board, nil
	}
	subjects := make([]string, len(accounts))
	for i, account := range accounts {
		subjects[i] = account.Subject
	}
	status := make(map[string]usage.AIAccountSubjectStatusRecord, len(accounts))
	rows, err := usage.ListAIAccountSubjectStatus(subjects)
	if err != nil {
		return board, err
	}
	for _, row := range rows {
		status[row.AuthSubjectID] = row
	}
	if board.TrackedSince, err = usage.QuotaHistorySince(); err != nil {
		return board, err
	}
	daily, err := usage.QueryAIAccountDailyTotals(subjects, board.Days[0])
	if err != nil {
		return board, err
	}
	// Whole days back from now: a period that ended in the first hours of the
	// first day is worth showing, one from the day before is not.
	since := now.AddDate(0, 0, -len(board.Days))
	periods, err := usage.QueryAIAccountQuotaPeriods(subjects, since, now)
	if err != nil {
		return board, err
	}
	cycles, err := usage.QueryAIAccountCycleTotals(subjects, since)
	if err != nil {
		return board, err
	}

	pending := make([]pendingPeriodUsage, 0)
	for _, account := range accounts {
		view := UsageBoardAccountView{
			Subject: account.Subject, Name: account.Name, Provider: account.Provider, Disabled: account.Disabled,
			Plan: status[account.Subject].PlanType, Windows: []UsageBoardWindow{},
		}
		used := fillDaily(&view.Daily, board.Days, daily[account.Subject])
		if account.Disabled && !used {
			continue
		}
		windows := boardWindows(account.Provider, status[account.Subject].Quotas)
		for _, window := range windows {
			var own []usage.AIAccountQuotaPeriod
			for _, period := range periods[account.Subject] {
				if period.QuotaKey == window.Key {
					own = append(own, period)
				}
			}
			covers, countable := windowSpendCovers(window.Key)
			var counted map[int64]usage.UsageTotals
			if isPrimaryWeeklyWindow(account.Provider, window.Key) && countable && covers == nil {
				own, counted = usage.AttachCycleTotals(window.Key, own, cycles[account.Subject], now)
			}
			window.Used = dailyShares(board.Days, own)
			if options.Overview && window.WindowSeconds < daySeconds {
				own = overviewPeriods(windows, own)
			}
			window.Periods = make([]UsageBoardPeriod, len(own))
			for i, period := range own {
				window.Periods[i] = boardPeriod(period)
				if totals, ok := counted[period.StartedAt.UnixNano()]; ok {
					window.Periods[i].Usage = boardTotals(totals)
				} else if countable {
					end := period.EndedAt
					if end.IsZero() {
						end = now
					}
					pending = append(pending, pendingPeriodUsage{
						target: &window.Periods[i],
						span:   usage.AIAccountUsageSpan{SubjectID: account.Subject, Start: period.StartedAt, End: end, Covers: covers},
					})
				}
			}
			view.Windows = append(view.Windows, window)
		}
		board.Accounts = append(board.Accounts, view)
	}
	return board, fillPeriodUsage(pending, now)
}

const daySeconds = int64(24 * time.Hour / time.Second)

// overviewPeriods is what the overview keeps of a window shorter than a day:
// nothing next to a longer one, the latest period when it is all the account has.
func overviewPeriods(windows []UsageBoardWindow, own []usage.AIAccountQuotaPeriod) []usage.AIAccountQuotaPeriod {
	longer := slices.ContainsFunc(windows, func(window UsageBoardWindow) bool { return window.WindowSeconds >= daySeconds })
	if longer || len(own) == 0 {
		return nil
	}
	return own[len(own)-1:]
}

// pendingPeriodUsage is a period whose requests still have to be added up; they
// are asked for together so each account's buckets are read once.
type pendingPeriodUsage struct {
	target *UsageBoardPeriod
	span   usage.AIAccountUsageSpan
}

func fillPeriodUsage(pending []pendingPeriodUsage, now time.Time) error {
	spans := make([]usage.AIAccountUsageSpan, len(pending))
	for i := range pending {
		spans[i] = pending[i].span
	}
	totals, err := usage.QueryAIAccountUsageInSpans(spans, now)
	if err != nil {
		return err
	}
	for i := range pending {
		pending[i].target.Usage = boardTotals(totals[i])
	}
	return nil
}

func fillDaily(daily *UsageBoardDaily, days []string, totals map[string]usage.UsageTotals) (used bool) {
	n := len(days)
	daily.Requests, daily.Failures, daily.Tokens, daily.Cost = make([]int64, n), make([]int64, n), make([]int64, n), make([]float64, n)
	for i, day := range days {
		total := totals[day]
		daily.Requests[i], daily.Failures[i], daily.Tokens[i], daily.Cost[i] = total.Requests, total.Failures, total.Tokens, total.Cost
		used = used || total.Requests > 0
	}
	return used
}

func isPrimaryWeeklyWindow(provider, key string) bool {
	return slices.Contains(usage.PrimaryWeeklyQuotaKeys(provider), key)
}

// boardWindows picks the windows worth a history: the ones that renew, the main
// one first and then the longer before the shorter.
//
// xAI reports the weekly pool and, next to it, how much of that same pool each
// product took. Those shares carry the pool's period (see parseXAIWeeklyBilling)
// but are not allowances of their own: listed here, an account whose traffic is
// all Grok Build would show the same week twice.
func boardWindows(provider string, quotas []usage.QuotaWindowDTO) []UsageBoardWindow {
	out := make([]UsageBoardWindow, 0, len(quotas))
	for _, quota := range quotas {
		if usage.TracksQuotaHistory(quota) && !isProductShare(quota.QuotaKey) {
			out = append(out, UsageBoardWindow{Key: quota.QuotaKey, Label: quota.QuotaLabel, WindowSeconds: quota.WindowSeconds})
		}
	}
	slices.SortStableFunc(out, func(a, b UsageBoardWindow) int {
		if first, second := isPrimaryWeeklyWindow(provider, a.Key), isPrimaryWeeklyWindow(provider, b.Key); first != second {
			if first {
				return -1
			}
			return 1
		}
		return int(b.WindowSeconds - a.WindowSeconds)
	})
	return out
}

func boardPeriod(period usage.AIAccountQuotaPeriod) UsageBoardPeriod {
	view := UsageBoardPeriod{
		StartedAt: period.StartedAt.UTC(), DueAt: period.DueAt.UTC(), Early: period.Early(), UsedPercent: period.UsedPercent,
	}
	if period.WindowSeconds > daySeconds {
		view.UsedByDay = period.UsedByDay
	}
	if !period.EndedAt.IsZero() {
		ended := period.EndedAt.UTC()
		view.EndedAt = &ended
	}
	return view
}

// dailyShares adds up what the periods took on each day: a refill in the middle
// of a day means two of them drew on it.
func dailyShares(days []string, periods []usage.AIAccountQuotaPeriod) []*float64 {
	out := make([]*float64, len(days))
	for i, day := range days {
		var sum float64
		known := false
		for _, period := range periods {
			if share, ok := period.UsedByDay[day]; ok {
				sum += share
				known = true
			}
		}
		if known {
			out[i] = &sum
		}
	}
	return out
}
