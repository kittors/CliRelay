package servicestatus

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/alerting"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

var testNow = time.Date(2026, 12, 27, 14, 20, 30, 0, time.FixedZone("CST", 8*3600))

func minute(ago int, model, consumer string, success, failed int64) usage.ServiceHealthRow {
	return usage.ServiceHealthRow{
		At:    testNow.Truncate(time.Minute).Add(-time.Duration(ago) * time.Minute),
		Model: model, Consumer: consumer, Success: success, Failed: failed,
		FirstTokenSumMs: success * 800, FirstTokenCount: success,
	}
}

func hour(ago int, model, consumer string, success, failed int64) usage.ServiceHealthRow {
	return usage.ServiceHealthRow{
		At:    currentHour(testNow).Add(-time.Duration(ago) * time.Hour),
		Model: model, Consumer: consumer, Success: success, Failed: failed,
	}
}

func vendorOf(t *testing.T, s Status, id string) Vendor {
	t.Helper()
	for _, v := range s.Vendors {
		if v.ID == id {
			return v
		}
	}
	t.Fatalf("no vendor %q in %+v", id, s.Vendors)
	return Vendor{}
}

func TestVendorOfModel(t *testing.T) {
	for model, want := range map[string]string{
		"gpt-6.3-astra": VendorOpenAI, "o3-mini": VendorOpenAI, "team/o4": VendorOpenAI, "gpt-image-2": VendorOpenAI,
		"claude-opus-5-6": VendorClaude, "anthropic/Claude-Sonnet-5-6": VendorClaude,
		"gemini-3.5-flash-lite": VendorGemini, "grok-4.7": VendorGrok, "glm-5": VendorGLM,
		"acme-internal": VendorOther, "olympus": VendorOther, "": VendorOther,
	} {
		if got := VendorOfModel(model); got != want {
			t.Errorf("VendorOfModel(%q) = %q, want %q", model, got, want)
		}
	}
}

func TestBuildJudgesAnOutageThatJustBegan(t *testing.T) {
	s := Build(Input{Now: testNow, Minutes: []usage.ServiceHealthRow{
		minute(50, "gpt-6.3-astra", "a", 200, 0),
		minute(9, "gpt-6.3-astra", "a", 1, 10),
		minute(4, "gpt-6.3-astra", "b", 0, 9),
	}})
	v := vendorOf(t, s, VendorOpenAI)
	if v.State != StateDown || s.State != StateDown {
		t.Fatalf("vendor %s, overall %s, want down: fifty good minutes must not hide the last ten", v.State, s.State)
	}
	if v.WindowMinutes != 15 || v.SuccessRate == nil || *v.SuccessRate > 10 {
		t.Fatalf("window %d, rate %v, want the figure of the window it was judged on", v.WindowMinutes, v.SuccessRate)
	}
	if v.Since == nil || !v.Since.Equal(testNow.Truncate(time.Minute).Add(-9*time.Minute)) {
		t.Fatalf("since = %v, want the first failure", v.Since)
	}
}

func TestBuildRecoveryShowsWithoutWaitingAnHour(t *testing.T) {
	s := Build(Input{Now: testNow, Minutes: []usage.ServiceHealthRow{
		minute(40, "grok-4.7", "a", 0, 80), minute(40, "grok-4.7", "b", 0, 30),
		minute(6, "grok-4.7", "a", 12, 0),
	}})
	if v := vendorOf(t, s, VendorGrok); v.State != StateOperational || v.Since != nil {
		t.Fatalf("state %s since %v, want operational again", v.State, v.Since)
	}
}

func TestBuildIgnoresOneKeyThatCannotSucceed(t *testing.T) {
	rows := []usage.ServiceHealthRow{
		minute(8, "claude-opus-5-6", "healthy", 40, 1),
		minute(7, "claude-opus-5-6", "broken-loop", 0, 300),
	}
	if v := vendorOf(t, Build(Input{Now: testNow, Minutes: rows}), VendorClaude); v.State != StateOperational {
		t.Fatalf("state = %s, want operational: one key failing on its own is not an outage", v.State)
	}
	rows = append(rows, minute(6, "claude-opus-5-6", "another", 0, 30))
	if v := vendorOf(t, Build(Input{Now: testNow, Minutes: rows}), VendorClaude); v.State != StateDown {
		t.Fatalf("state = %s, want down: two keys failing at once is one", v.State)
	}
	// Nobody got through, so there is nothing that says it is the key's fault.
	only := []usage.ServiceHealthRow{minute(5, "claude-opus-5-6", "a", 0, 12)}
	if v := vendorOf(t, Build(Input{Now: testNow, Minutes: only}), VendorClaude); v.State != StateDown {
		t.Fatalf("state = %s, want down", v.State)
	}
}

func TestBuildDoesNotJudgeAHandfulOfRequests(t *testing.T) {
	s := Build(Input{Now: testNow, Minutes: []usage.ServiceHealthRow{minute(5, "gpt-6", "a", 1, 3)}})
	v := vendorOf(t, s, VendorOpenAI)
	if v.State != StateIdle || v.SuccessRate != nil || v.FirstTokenMs != nil || s.State != StateIdle {
		t.Fatalf("%+v overall %s, want idle without figures", v, s.State)
	}
	if empty := Build(Input{Now: testNow}); empty.State != StateIdle || empty.Vendors == nil || empty.LoadPercent != nil {
		t.Fatalf("%+v, want an idle status with an empty list", empty)
	}
}

func TestBuildOverallIsDegradedWhileSomethingWorks(t *testing.T) {
	s := Build(Input{Now: testNow, Minutes: []usage.ServiceHealthRow{
		minute(5, "gpt-6", "a", 50, 0), minute(5, "grok-4.7", "a", 0, 20), minute(5, "grok-4.7", "b", 0, 20),
	}})
	if s.State != StateDegraded {
		t.Fatalf("overall = %s, want degraded: OpenAI still answers", s.State)
	}
}

func TestBuildHoursAndSince(t *testing.T) {
	s := Build(Input{Now: testNow,
		Minutes: []usage.ServiceHealthRow{minute(5, "gpt-6", "a", 8, 4)},
		ByHour: []usage.ServiceHealthRow{
			hour(23, "gpt-6", "a", 100, 0), hour(3, "gpt-6", "a", 50, 0),
			hour(2, "gpt-6", "a", 10, 10), hour(1, "gpt-6", "a", 10, 10), hour(0, "gpt-6", "a", 8, 4),
			hour(24, "gpt-6", "a", 9999, 0), // before the window
		},
	})
	v := vendorOf(t, s, VendorOpenAI)
	if len(v.Hours) != Hours || v.Hours[0].Activity != 1 || v.Hours[20].Activity != 0.5 {
		t.Fatalf("hours = %+v, want 24 with activity against the busiest hour of the window", v.Hours)
	}
	if v.Hours[1].State != StateIdle || v.Hours[1].SuccessRate != nil {
		t.Fatalf("an hour without traffic = %+v, want idle", v.Hours[1])
	}
	want := currentHour(testNow).Add(-2 * time.Hour)
	if v.State != StateDown || v.Since == nil || !v.Since.Equal(want) {
		t.Fatalf("state %s since %v, want trouble since %v", v.State, v.Since, want)
	}
}

func TestBuildLoadComparesWithTheBusiestStretch(t *testing.T) {
	per := map[time.Time]int64{}
	end := testNow.UTC().Truncate(time.Minute)
	for i := 1; i <= 10; i++ {
		per[end.Add(-time.Duration(i)*time.Minute)] = 3
		per[end.Add(-time.Duration(300+i)*time.Minute)] = 10
	}
	s := Build(Input{Now: testNow, PerMinute: per})
	if s.LoadPercent == nil || *s.LoadPercent != 30 {
		t.Fatalf("load = %v, want 30", s.LoadPercent)
	}
}

func TestBuildAddsPoolsAcrossProvidersOfOneFamily(t *testing.T) {
	reset := testNow.Add(2 * time.Hour)
	account := func(id, provider string, used float64) alerting.AccountSample {
		return alerting.AccountSample{ID: id, Subject: id, Provider: provider, Name: "ops@example.com", Windows: []alerting.WindowSample{{
			Key: "five_hour", Span: 5 * time.Hour, UsedPercent: used, ResetAt: reset, ObservedAt: testNow, AccountWide: true,
		}}}
	}
	broken := account("c", "gemini-cli", 100)
	broken.Failure = alerting.FailureSample{HTTPStatus: 401}
	s := Build(Input{Now: testNow, Accounts: []alerting.AccountSample{
		account("a", "gemini-cli", 20), account("b", "antigravity", 60), broken, account("d", "acme-relay", 5),
	}})
	if len(s.Vendors) != 1 {
		t.Fatalf("vendors = %+v, want only the family that has a name", s.Vendors)
	}
	v := vendorOf(t, s, VendorGemini)
	if v.AvailablePercent == nil || *v.AvailablePercent != 66 {
		t.Fatalf("available = %v, want 66", v.AvailablePercent)
	}
	if len(v.Pools) != 1 || v.Pools[0].RemainingPercent != 40 || v.Pools[0].WindowSeconds != 18000 {
		t.Fatalf("pools = %+v, want one five-hour pool at the mean of 80, 40 and 0", v.Pools)
	}
}

func TestSettingsApply(t *testing.T) {
	// What the row said about publishing the status is still read from it, so a
	// save has to keep it (portalaccess.Settings.Merged).
	text := "  tonight 23:00  "
	s, err := Settings{Enabled: true, ShowPools: true}.Apply(Change{Notice: &text}, testNow)
	if err != nil || !s.Enabled || !s.ShowPools || s.Notice != "tonight 23:00" || s.NoticeAt == nil {
		t.Fatalf("%+v %v", s, err)
	}
	// Saving the same words again keeps the notice's own time.
	at := *s.NoticeAt
	s, _ = s.Apply(Change{Notice: &text}, testNow.Add(time.Hour))
	if !s.NoticeAt.Equal(at) {
		t.Fatalf("%+v, want the notice left alone", s)
	}
	none := " "
	if s, _ = s.Apply(Change{Notice: &none}, testNow); s.Notice != "" || s.NoticeAt != nil {
		t.Fatalf("%+v, want the notice gone", s)
	}
	long := strings.Repeat("长", MaxNoticeRunes+1)
	if _, err = s.Apply(Change{Notice: &long}, testNow); !errors.Is(err, ErrNoticeTooLong) {
		t.Fatalf("err = %v, want ErrNoticeTooLong", err)
	}
}

func TestNoticeEditsNeitherOverwriteNorRepeat(t *testing.T) {
	first, second, typo, none := "maintenance tonite", "new model tomorrow", "maintenance tonight", ""
	later := testNow.Add(time.Hour)
	s, err := Settings{}.Apply(Change{Notice: &first, NoticeBase: &none}, testNow)
	if err != nil {
		t.Fatal(err)
	}
	at := *s.NoticeAt

	// Somebody who still sees an empty field does not replace what is up now.
	if _, err = s.Apply(Change{Notice: &second, NoticeBase: &none}, later); !errors.Is(err, ErrNoticeChanged) {
		t.Fatalf("err = %v, want ErrNoticeChanged", err)
	}
	// Two people writing the same is no conflict, and neither is an older panel
	// that does not say what it started from.
	if same, err := s.Apply(Change{Notice: &first, NoticeBase: &none}, later); err != nil || !same.NoticeAt.Equal(at) {
		t.Fatalf("%+v %v, want the notice left alone", same, err)
	}
	if other, err := s.Apply(Change{Notice: &second}, later); err != nil || other.Notice != second || !other.NoticeAt.Equal(later.UTC().Truncate(time.Second)) {
		t.Fatalf("%+v %v, want a new notice", other, err)
	}

	quiet, err := s.Apply(Change{Notice: &typo, NoticeBase: &first, NoticeQuiet: true}, later)
	if err != nil || quiet.Notice != typo || !quiet.NoticeAt.Equal(at) {
		t.Fatalf("%+v %v, want the correction under the old time", quiet, err)
	}
	// Nothing was up, so there is nobody to spare: it is a new notice.
	gone, _ := quiet.Apply(Change{Notice: &none, NoticeQuiet: true}, later)
	if gone.Notice != "" || gone.NoticeAt != nil {
		t.Fatalf("%+v, want the notice gone", gone)
	}
	if again, err := gone.Apply(Change{Notice: &typo, NoticeQuiet: true}, later); err != nil || !again.NoticeAt.After(at) {
		t.Fatalf("%+v %v, want a new time", again, err)
	}
}
