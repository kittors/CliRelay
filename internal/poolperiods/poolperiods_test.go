package poolperiods

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/aiaccountstatus"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

const week = int64(7 * 24 * 3600)

func number(v float64) *float64 { return &v }

func TestBuild(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.Local)
	days := []string{"2026-12-26", "2026-12-27", "2026-12-28"}
	at := func(day, hour int) time.Time { return time.Date(2026, 12, day, hour, 0, 0, 0, time.Local) }
	ended := func(t time.Time) *time.Time { return &t }
	account := func(subject, provider string, seconds int64, used []*float64, periods ...aiaccountstatus.UsageBoardPeriod) aiaccountstatus.UsageBoardAccountView {
		return aiaccountstatus.UsageBoardAccountView{
			Subject: subject, Name: "name of " + subject, Provider: provider, Plan: "pro",
			Windows: []aiaccountstatus.UsageBoardWindow{{Key: "week", WindowSeconds: seconds, Used: used, Periods: periods}},
		}
	}
	off := account("off", "codex", week, []*float64{number(90), number(90), number(90)}, aiaccountstatus.UsageBoardPeriod{StartedAt: at(20, 0), DueAt: at(30, 0), UsedPercent: number(100)})
	off.Disabled = true
	board := aiaccountstatus.UsageBoard{Days: days, TrackedSince: "2026-11-01", Accounts: []aiaccountstatus.UsageBoardAccountView{
		account("a", "codex", week, []*float64{number(10), nil, number(20)},
			aiaccountstatus.UsageBoardPeriod{StartedAt: at(20, 9), DueAt: at(29, 9), EndedAt: ended(at(27, 9)), Early: true, UsedPercent: number(70)},
			aiaccountstatus.UsageBoardPeriod{StartedAt: at(27, 9), DueAt: at(31, 9), UsedPercent: number(20)}),
		account("b", "codex", week, []*float64{number(30), nil, number(0)},
			aiaccountstatus.UsageBoardPeriod{StartedAt: at(24, 8), DueAt: at(31, 8), UsedPercent: number(60)}),
		// Nobody has asked about this one since its week ran out.
		account("c", "codex", week, []*float64{nil, nil, nil},
			aiaccountstatus.UsageBoardPeriod{StartedAt: at(18, 8), DueAt: at(25, 8), UsedPercent: number(95)}),
		// Another kind of window cannot be averaged with the others.
		account("d", "codex", 5*3600, []*float64{number(99), number(99), number(99)}),
		off,
		account("x", "xai", week, []*float64{nil, nil, number(5)},
			aiaccountstatus.UsageBoardPeriod{StartedAt: at(28, 1), DueAt: at(28, 1).AddDate(0, 0, 9), UsedPercent: number(5)}),
		// A pool that serves many families, under a name the operator chose.
		account("n", "team-proxy", week, []*float64{nil, nil, nil}),
	}}
	row := func(day, subject string, requests int64) usage.ConsumerDay {
		return usage.ConsumerDay{Day: day, Subject: subject, UsageTotals: usage.UsageTotals{Requests: requests, Tokens: requests * 100, Cost: float64(requests) / 10}}
	}
	answer := Build(board, []usage.ConsumerDay{
		row("2026-12-26", "a", 1), row("2026-12-26", "off", 2), row("2026-12-28", "x", 40), row("2026-12-28", "gone", 7), row("2026-11-01", "a", 9),
	}, now)

	if len(answer.Vendors) != 2 || answer.Vendors[0].Vendor != "grok" || answer.Vendors[1].Vendor != "openai" {
		t.Fatalf("vendors = %+v, want the one the caller uses most first", answer.Vendors)
	}
	if want := []string{"2026-12-29", "2026-12-30", "2026-12-31", "2027-01-01", "2027-01-02", "2027-01-03", "2027-01-04"}; !reflect.DeepEqual(answer.Ahead, want) {
		t.Fatalf("ahead = %v", answer.Ahead)
	}
	if due := answer.Vendors[0].Due; len(due) != 0 {
		t.Errorf("a reset past the days shown is listed: %+v", due)
	}
	pool := answer.Vendors[1]
	if pool.UsedPercent == nil || *pool.UsedPercent != 40 || pool.WindowSeconds != week {
		t.Errorf("used = %v of %d s, want 40 of a week", pool.UsedPercent, pool.WindowSeconds)
	}
	if pool.Taken[1] != nil || *pool.Taken[0] != 20 || *pool.Taken[2] != 10 {
		t.Errorf("taken = %v, want the average of the accounts that say", pool.Taken)
	}
	if !reflect.DeepEqual(pool.Reset, []float64{0, 0.333, 0}) || !reflect.DeepEqual(pool.Early, []float64{0, 0.333, 0}) {
		t.Errorf("resets = %v, early %v", pool.Reset, pool.Early)
	}
	if len(pool.Due) != 1 || pool.Due[0].Day != "2026-12-31" || !pool.Due[0].At.Equal(at(31, 8)) || pool.Due[0].Share != 0.667 || pool.Due[0].Returns != 26.7 {
		t.Errorf("due = %+v, want two thirds of the pool on the 31st from 8:00", pool.Due)
	}
	if want := []int64{3, 0, 0}; !reflect.DeepEqual(pool.Mine.Requests, want) {
		t.Errorf("mine = %v, want %v: a switched-off account still counts", pool.Mine.Requests, want)
	}

	payload, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"name of", `"off"`, "codex", "team-proxy", "pro\"", "subject"} {
		if strings.Contains(string(payload), secret) {
			t.Errorf("%s reached the portal: %s", secret, payload)
		}
	}
}

func TestBuildWithoutAccounts(t *testing.T) {
	answer := Build(aiaccountstatus.UsageBoard{Days: []string{"2026-12-28"}}, nil, time.Now())
	if !answer.Enabled || answer.Vendors == nil || len(answer.Vendors) != 0 {
		t.Fatalf("answer = %+v, want an enabled, empty one", answer)
	}
}
