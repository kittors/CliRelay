package servicestatus

import (
	"math"
	"sort"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/alerting"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// State is the verdict on an upstream family or on one hour of it.
type State string

const (
	// StateIdle: too few requests to tell.
	StateIdle        State = "idle"
	StateOperational State = "operational"
	StateDegraded    State = "degraded"
	StateDown        State = "down"
)

const (
	// RecentWindow is how far back the current verdict may look, and Hours how
	// many hours of history go with it.
	RecentWindow = time.Hour
	Hours        = 24

	// freshWindow is what the verdict is based on when it holds freshRequests or
	// more: an outage that began ten minutes ago must not be averaged away by the
	// fifty good minutes before it, and a recovery must show just as fast.
	freshWindow   = 15 * time.Minute
	freshRequests = 10

	// minRequests is the fewest requests a verdict is given on.
	minRequests = 5

	operationalRate = 95.0
	degradedRate    = 75.0

	// loadWindow is the stretch the load is measured over, and loadFloor the
	// busiest stretch below which "at 80% of the peak" would describe a handful
	// of requests.
	loadWindow = 10
	loadFloor  = 20
)

// Status is what a portal user reads.
type Status struct {
	GeneratedAt time.Time `json:"generated_at"`
	State       State     `json:"state"`
	// LoadPercent is the traffic of the last ten minutes as a share of the
	// busiest ten minutes of the last day; absent when there is too little
	// traffic to compare.
	LoadPercent *int     `json:"load_percent,omitempty"`
	Vendors     []Vendor `json:"vendors"`
}

// Vendor is how one upstream family is doing.
type Vendor struct {
	ID    string `json:"id"`
	State State  `json:"state"`
	// SuccessRate and FirstTokenMs describe the last WindowMinutes; absent when
	// there was too little to measure.
	WindowMinutes int      `json:"window_minutes"`
	SuccessRate   *float64 `json:"success_rate,omitempty"`
	FirstTokenMs  *int64   `json:"first_token_ms,omitempty"`
	// Since is about when the current trouble began; absent when there is none.
	Since *time.Time `json:"since,omitempty"`
	Hours []Hour     `json:"hours"`
	// AvailablePercent is the share of the switched-on accounts that work, and
	// Pools what is left of their quota windows. Both only when the operator
	// publishes the pools.
	AvailablePercent *int   `json:"available_percent,omitempty"`
	Pools            []Pool `json:"pools,omitempty"`
}

// Hour is one hour of a family's history.
type Hour struct {
	Start       time.Time `json:"start"`
	State       State     `json:"state"`
	SuccessRate *float64  `json:"success_rate,omitempty"`
	// Activity is the hour's traffic against the family's busiest hour, 0 to 1.
	Activity float64 `json:"activity"`
}

// Pool is what is left of one quota window across a family's accounts.
type Pool struct {
	WindowKey             string     `json:"window_key"`
	WindowSeconds         int64      `json:"window_seconds"`
	RemainingPercent      float64    `json:"remaining_percent"`
	EarliestResetAt       *time.Time `json:"earliest_reset_at,omitempty"`
	ProjectedExhaustionAt *time.Time `json:"projected_exhaustion_at,omitempty"`
	ObservedAt            *time.Time `json:"observed_at,omitempty"`
}

// Input is what a status is computed from.
type Input struct {
	Now time.Time
	// Minutes covers the last RecentWindow, ByHour the last Hours hours up to and
	// including the current one, PerMinute the last day.
	Minutes   []usage.ServiceHealthRow
	ByHour    []usage.ServiceHealthRow
	PerMinute map[time.Time]int64
	// Accounts and History are left empty when the pools are not published.
	Accounts []alerting.AccountSample
	History  alerting.PoolHistory
}

// FirstHour is the start of the oldest hour of a status computed at now.
func FirstHour(now time.Time) time.Time {
	return currentHour(now).Add(-(Hours - 1) * time.Hour)
}

func currentHour(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, now.Location())
}

type outcome struct{ success, failed int64 }

func (o outcome) total() int64 { return o.success + o.failed }

// tally keeps the outcomes of each consumer apart.
type tally map[string]outcome

func (t tally) add(row usage.ServiceHealthRow) {
	o := t[row.Consumer]
	o.success += row.Success
	o.failed += row.Failed
	t[row.Consumer] = o
}

// judged sums the consumers, leaving out one that never got through while others
// did: a key that asks for something it cannot have (a bad parameter in a loop, a
// model it may not use) fails every time and says nothing about the upstream. Two
// such consumers at once are taken for what they look like, an outage.
func (t tally) judged() outcome {
	var all outcome
	var lone outcome
	onlyFailing := 0
	for _, o := range t {
		all.success += o.success
		all.failed += o.failed
		if o.success == 0 && o.failed > 0 {
			onlyFailing++
			lone = o
		}
	}
	if onlyFailing == 1 && all.success > 0 {
		all.failed -= lone.failed
	}
	return all
}

// verdict is the state of an outcome and its success rate, nil when there is
// too little of it.
func verdict(o outcome) (State, *float64) {
	if o.total() < minRequests {
		return StateIdle, nil
	}
	rate := math.Floor(float64(o.success)/float64(o.total())*1000) / 10
	switch {
	case rate >= operationalRate:
		return StateOperational, &rate
	case rate >= degradedRate:
		return StateDegraded, &rate
	default:
		return StateDown, &rate
	}
}

func troubled(s State) bool { return s == StateDegraded || s == StateDown }

type vendorData struct {
	fresh, recent       tally
	firstFailure        time.Time
	freshFirst          outcomeMs
	recentFirst         outcomeMs
	hours               [Hours]tally
	requests            int64
	accounts, available int
}

type outcomeMs struct{ sum, count int64 }

// Build computes the status.
func Build(in Input) Status {
	now := in.Now
	data := map[string]*vendorData{}
	of := func(vendor string) *vendorData {
		d := data[vendor]
		if d == nil {
			d = &vendorData{fresh: tally{}, recent: tally{}}
			for i := range d.hours {
				d.hours[i] = tally{}
			}
			data[vendor] = d
		}
		return d
	}

	first := FirstHour(now)
	for _, row := range in.ByHour {
		index := int(row.At.Sub(first) / time.Hour)
		if row.At.Before(first) || index >= Hours {
			continue
		}
		d := of(VendorOfModel(row.Model))
		d.hours[index].add(row)
		d.requests += row.Success + row.Failed
	}
	for _, row := range in.Minutes {
		// The bucket is named after the minute it starts, so it ends a minute later.
		age := now.Sub(row.At)
		if age > RecentWindow {
			continue
		}
		d := of(VendorOfModel(row.Model))
		d.recent.add(row)
		d.recentFirst.sum += row.FirstTokenSumMs
		d.recentFirst.count += row.FirstTokenCount
		if age <= freshWindow {
			d.fresh.add(row)
			d.freshFirst.sum += row.FirstTokenSumMs
			d.freshFirst.count += row.FirstTokenCount
		}
		if row.Failed > 0 && (d.firstFailure.IsZero() || row.At.Before(d.firstFailure)) {
			d.firstFailure = row.At
		}
	}

	pools := map[string][]Pool{}
	for i := range in.Accounts {
		vendor, ok := vendorOfProvider(in.Accounts[i].Provider)
		if !ok {
			continue
		}
		d := of(vendor)
		d.accounts++
		if in.Accounts[i].Failure == (alerting.FailureSample{}) {
			d.available++
		}
	}
	for _, p := range alerting.BuildPools(accountsByVendor(in.Accounts), in.History, now) {
		if p.AccountsWithData == 0 {
			continue
		}
		pools[p.Provider] = append(pools[p.Provider], Pool{
			WindowKey: p.WindowKey, WindowSeconds: p.WindowSeconds, RemainingPercent: p.RemainingPercent,
			EarliestResetAt: timeOrNil(p.EarliestResetAt), ProjectedExhaustionAt: timeOrNil(p.ProjectedExhaustionAt),
			ObservedAt: timeOrNil(p.ObservedAt),
		})
	}

	status := Status{GeneratedAt: now.UTC(), Vendors: make([]Vendor, 0, len(data)), LoadPercent: load(in.PerMinute, now)}
	for id, d := range data {
		v := d.vendor(id, first, now)
		v.Pools = pools[id]
		sort.SliceStable(v.Pools, func(i, j int) bool { return v.Pools[i].WindowSeconds < v.Pools[j].WindowSeconds })
		if d.accounts > 0 {
			percent := d.available * 100 / d.accounts
			v.AvailablePercent = &percent
		}
		status.Vendors = append(status.Vendors, v)
	}
	// The families people use come first; the unnamed rest is last.
	sort.Slice(status.Vendors, func(i, j int) bool {
		a, b := status.Vendors[i].ID, status.Vendors[j].ID
		if (a == VendorOther) != (b == VendorOther) {
			return b == VendorOther
		}
		if data[a].requests != data[b].requests {
			return data[a].requests > data[b].requests
		}
		return a < b
	})
	status.State = overall(status.Vendors)
	return status
}

func (d *vendorData) vendor(id string, first, now time.Time) Vendor {
	v := Vendor{ID: id, WindowMinutes: int(RecentWindow / time.Minute), Hours: make([]Hour, Hours)}
	sample, ttft := d.recent.judged(), d.recentFirst
	if fresh := d.fresh.judged(); fresh.total() >= freshRequests {
		sample, ttft = fresh, d.freshFirst
		v.WindowMinutes = int(freshWindow / time.Minute)
	}
	v.State, v.SuccessRate = verdict(sample)
	if ttft.count > 0 && v.State != StateIdle {
		ms := ttft.sum / ttft.count
		v.FirstTokenMs = &ms
	}

	var busiest int64
	totals := [Hours]int64{}
	for i := range d.hours {
		o := d.hours[i].judged()
		totals[i] = o.total()
		busiest = max(busiest, totals[i])
		v.Hours[i].Start = first.Add(time.Duration(i) * time.Hour).UTC()
		v.Hours[i].State, v.Hours[i].SuccessRate = verdict(o)
	}
	for i := range v.Hours {
		if busiest > 0 {
			v.Hours[i].Activity = math.Round(float64(totals[i])/float64(busiest)*100) / 100
		}
	}

	if troubled(v.State) {
		since := d.firstFailure
		// Trouble that filled the hours before this one began with the first of them.
		for i := Hours - 2; i >= 0 && troubled(v.Hours[i].State); i-- {
			since = v.Hours[i].Start
		}
		if !since.IsZero() {
			v.Since = timeOrNil(since)
		}
	}
	return v
}

// overall is down only when nothing that can be judged works.
func overall(vendors []Vendor) State {
	judged, down, trouble := 0, 0, 0
	for _, v := range vendors {
		if v.State == StateIdle {
			continue
		}
		judged++
		if v.State == StateDown {
			down++
		}
		if troubled(v.State) {
			trouble++
		}
	}
	switch {
	case judged == 0:
		return StateIdle
	case down == judged:
		return StateDown
	case trouble > 0:
		return StateDegraded
	default:
		return StateOperational
	}
}

// accountsByVendor files the accounts under their family, so that pools of the
// same window add up across the providers that serve it.
func accountsByVendor(accounts []alerting.AccountSample) []alerting.AccountSample {
	out := make([]alerting.AccountSample, 0, len(accounts))
	for _, account := range accounts {
		vendor, ok := vendorOfProvider(account.Provider)
		if !ok {
			continue
		}
		account.Provider = vendor
		out = append(out, account)
	}
	return out
}

// load compares the last ten complete minutes with the busiest ten in a row.
func load(perMinute map[time.Time]int64, now time.Time) *int {
	end := now.UTC().Truncate(time.Minute)
	const minutes = 24 * 60
	var window, busiest, current int64
	for i := minutes; i >= 1; i-- {
		window += perMinute[end.Add(-time.Duration(i)*time.Minute)]
		if i+loadWindow <= minutes {
			window -= perMinute[end.Add(-time.Duration(i+loadWindow)*time.Minute)]
		}
		busiest = max(busiest, window)
		current = window
	}
	if busiest < loadFloor {
		return nil
	}
	percent := int(math.Round(float64(current) / float64(busiest) * 100))
	return &percent
}

func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	utc := t.UTC()
	return &utc
}
