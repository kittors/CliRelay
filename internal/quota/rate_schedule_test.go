package quota

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSeriesAndTags(t *testing.T) {
	for model, want := range map[string]string{
		"claude-opus-5-6": "claude", "gpt-5.6-sol(high)": "gpt", "o3-mini": "gpt", "codex-mini": "gpt",
		"ollama/qwen3-coder": "qwen", "openrouter/moonshotai/kimi-k2": "kimi", "Tencent-Hunyuan-large": "hunyuan",
		"my-own-model": "",
	} {
		if got := SeriesOf(model); got != want {
			t.Errorf("SeriesOf(%q) = %q, want %q", model, got, want)
		}
	}
	if got := strings.Join(TagsOf([]string{"text", "Image", "audio"}, []string{"text"}), ","); got != "vision,audio" {
		t.Errorf("tags = %q", got)
	}
	if got := strings.Join(TagsOf([]string{"text"}, []string{"image", "video"}), ","); got != "image,video" {
		t.Errorf("tags = %q", got)
	}
}

// A name says more than a series, whichever was written first, and what one layer
// says about a whole series still comes before what the next says about a model.
func TestTheMoreSpecificRateApplies(t *testing.T) {
	rate := func(v float64) *float64 { return &v }
	key, err := NormalizePricing(Pricing{Rate: nil, ModelRates: []ModelRate{
		{Models: []string{"series:claude"}, Rate: 0.8},
		{Models: []string{"tag:image"}, Rate: 1.5},
		{Models: []string{"claude-opus-*"}, Rate: 1.2},
	}})
	if err != nil {
		t.Fatal(err)
	}
	template := Pricing{Rate: rate(0.6), ModelRates: []ModelRate{{ID: "t", Models: []string{"claude-sonnet-5-6"}, Rate: 0.1}}}
	merged := key.Over(template)
	for model, want := range map[string]float64{"claude-opus-5-6": 1.2, "claude-sonnet-5-6": 0.8, "gpt-6-astra": 0.6} {
		if got := merged.RateAt(BilledModel{Name: model}, time.Time{}); got != want {
			t.Errorf("%s: %v, want %v", model, got, want)
		}
	}
	if got := merged.RateAt(BilledModel{Name: "gpt-image-2", Tags: []string{TagImage}}, time.Time{}); got != 1.5 {
		t.Errorf("an image model: %v", got)
	}
	for _, unknown := range []string{"series:nobody", "tag:fast"} {
		if _, err := NormalizePricing(Pricing{ModelRates: []ModelRate{{Models: []string{unknown}, Rate: 1}}}); !errors.Is(err, ErrInvalidAccessPolicy) {
			t.Errorf("%s was taken: %v", unknown, err)
		}
	}
}

func TestRatesByTheClock(t *testing.T) {
	zone := time.FixedZone("CST", 8*3600)
	usual := 1.0
	pricing, err := NormalizePricing(Pricing{
		Rate: &usual,
		Schedule: []RateWindow{
			{Days: []int{5, 1, 2, 3, 4}, From: "09:00", To: "18:00", Rate: 1.5},
			{From: "22:00", To: "06:00", Rate: 0.5},
		},
		ModelRates: []ModelRate{{Models: []string{"series:claude"}, Rate: 0.8, Schedule: []RateWindow{{Days: []int{6}, From: "23:00", To: "01:00", Rate: 0}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// 2026-12-30 is a Wednesday, 2027-01-02 a Saturday.
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 12, day, hour, minute, 0, 0, zone) }
	any, claude := BilledModel{Name: "gpt-6-astra"}, BilledModel{Name: "claude-opus-5-6"}
	for _, test := range []struct {
		name  string
		model BilledModel
		at    time.Time
		want  float64
		next  float64
		when  time.Time
	}{
		{"before work", any, at(30, 8, 59), 1, 1.5, at(30, 9, 0)},
		{"at work", any, at(30, 9, 0), 1.5, 1, at(30, 18, 0)},
		{"after work", any, at(30, 18, 0), 1, 0.5, at(30, 22, 0)},
		{"past midnight", any, at(31, 5, 59), 0.5, 1, at(31, 6, 0)},
		{"on a Saturday noon", any, at(33, 12, 0), 1, 0.5, at(33, 22, 0)},
		{"a series has windows of its own", claude, at(30, 10, 0), 0.8, 0, at(33, 23, 0)},
		{"which belong to the day they begin on", claude, at(34, 0, 30), 0, 0.8, at(34, 1, 0)},
	} {
		if got := pricing.RateAt(test.model, test.at); got != test.want {
			t.Errorf("%s: %v, want %v", test.name, got, test.want)
		}
		if got := pricing.NextChange(test.model, test.at); got == nil || got.Rate != test.next || !got.At.Equal(test.when) {
			t.Errorf("%s: next %+v, want %v at %v", test.name, got, test.next, test.when)
		}
	}
	if (Pricing{Rate: &usual}).NextChange(any, at(30, 9, 0)) != nil {
		t.Error("a rate without windows does not change")
	}
	whole, err := NormalizePricing(Pricing{Rate: &usual, Schedule: []RateWindow{{From: "00:00", To: "24:00", Rate: 0.3}}})
	if err != nil || whole.NextChange(any, at(30, 9, 0)) != nil || whole.RateAt(any, at(30, 23, 59)) != 0.3 {
		t.Errorf("the same all day, every day: %v", err)
	}
	// What is stored reads the same again.
	decoded, err := DecodePricing(EncodePricing(pricing))
	if err != nil || decoded.RateAt(any, at(30, 10, 0)) != 1.5 || decoded.RateAt(claude, at(33, 23, 30)) != 0 {
		t.Errorf("stored: %+v %v", decoded, err)
	}
	// Merging takes the windows along with the rate they belong to.
	if got := (Pricing{ModelRates: []ModelRate{{ID: "x", Models: []string{"o3"}, Rate: 2}}}).Over(pricing).RateAt(any, at(30, 10, 0)); got != 1.5 {
		t.Errorf("under another layer: %v", got)
	}
}

func TestTimeWindowsThatMakeNoSense(t *testing.T) {
	usual := 1.0
	for name, test := range map[string]struct {
		windows []RateWindow
		rate    *float64
	}{
		"no usual rate":      {[]RateWindow{{From: "09:00", To: "18:00", Rate: 2}}, nil},
		"a time that is not": {[]RateWindow{{From: "9:00", To: "18:00", Rate: 2}}, &usual},
		"past the day":       {[]RateWindow{{From: "09:00", To: "25:00", Rate: 2}}, &usual},
		"no length":          {[]RateWindow{{From: "09:00", To: "09:00", Rate: 2}}, &usual},
		"no such day":        {[]RateWindow{{Days: []int{8}, From: "09:00", To: "10:00", Rate: 2}}, &usual},
		"a negative rate":    {[]RateWindow{{From: "09:00", To: "10:00", Rate: -1}}, &usual},
		"overlap":            {[]RateWindow{{From: "09:00", To: "12:00", Rate: 2}, {Days: []int{3}, From: "11:59", To: "13:00", Rate: 3}}, &usual},
		"overlap past midnight": {[]RateWindow{
			{Days: []int{7}, From: "22:00", To: "02:00", Rate: 2}, {Days: []int{1}, From: "01:00", To: "03:00", Rate: 3},
		}, &usual},
	} {
		if _, err := NormalizePricing(Pricing{Rate: test.rate, Schedule: test.windows}); !errors.Is(err, ErrInvalidAccessPolicy) {
			t.Errorf("%s was taken: %v", name, err)
		}
	}
	// One after the other is no overlap, and seven days are every day.
	good, err := NormalizePricing(Pricing{Rate: &usual, Schedule: []RateWindow{
		{Days: []int{1, 2, 3, 4, 5, 6, 7}, From: "09:00", To: "12:00", Rate: 2}, {From: "12:00", To: "24:00", Rate: 3},
	}})
	if err != nil || good.Schedule[0].Days != nil {
		t.Errorf("%+v %v", good.Schedule, err)
	}
}
