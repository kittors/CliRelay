package quota

import (
	"errors"
	"math"
	"testing"
	"time"
)

func rateOf(v float64) *float64 { return &v }

func TestPricingRateForPicksModelThenDefault(t *testing.T) {
	pricing := Pricing{
		Rate: rateOf(0.8),
		ModelRates: []ModelRate{
			{Models: []string{"gpt-6.3-astra"}, Rate: 0.6},
			{Models: []string{"gpt-*"}, Rate: 0.5},
			{Models: []string{"free-model"}, Rate: 0},
		},
	}
	for model, want := range map[string]float64{
		"gpt-6.3-astra":        0.6,
		"GPT-6.3-Astra(high)":  0.6,
		"openai/gpt-6.3-astra": 0.6,
		"gpt-6":                0.5,
		"free-model":           0,
		"claude-opus-5-6":      0.8,
		"":                     0.8,
	} {
		if got := pricing.RateAt(BilledModel{Name: model}, time.Time{}); got != want {
			t.Errorf("RateFor(%q) = %v, want %v", model, got, want)
		}
	}
	if got := (Pricing{}).RateAt(BilledModel{Name: "anything"}, time.Time{}); got != 1 {
		t.Errorf("unconfigured rate = %v, want 1", got)
	}
}

func TestNormalizePricing(t *testing.T) {
	out, err := NormalizePricing(Pricing{
		Rate:       rateOf(0.600049),
		ModelRates: []ModelRate{{Models: []string{" gpt-* ", "GPT-*"}, Rate: 0}},
	})
	if err != nil {
		t.Fatalf("NormalizePricing: %v", err)
	}
	if out.Rate == nil || *out.Rate != 0.6 {
		t.Fatalf("rate = %v, want 0.6", out.Rate)
	}
	if len(out.ModelRates) != 1 || len(out.ModelRates[0].Models) != 1 || out.ModelRates[0].ID == "" {
		t.Fatalf("model rates = %+v", out.ModelRates)
	}
	if out.ModelRates[0].Rate != 0 {
		t.Fatalf("a zero rate must survive, got %v", out.ModelRates[0].Rate)
	}

	// 显式的 1 要留下来：它让一个用户或一把 Key 不吃模板的折扣。
	one, err := NormalizePricing(Pricing{Rate: rateOf(1)})
	if err != nil || one.Rate == nil || *one.Rate != 1 {
		t.Fatalf("an explicit rate of 1 must survive, got %+v (%v)", one, err)
	}

	for name, tc := range map[string]struct {
		pricing Pricing
		field   string
	}{
		"negative":        {Pricing{Rate: rateOf(-0.1)}, "pricing.rate"},
		"not a number":    {Pricing{Rate: rateOf(math.NaN())}, "pricing.rate"},
		"too large":       {Pricing{Rate: rateOf(60000)}, "pricing.rate"},
		"no models":       {Pricing{ModelRates: []ModelRate{{Rate: 0.5}}}, "pricing.model-rates[0].models"},
		"bare star":       {Pricing{ModelRates: []ModelRate{{Models: []string{"*"}, Rate: 0.5}}}, "pricing.model-rates[0].models[0]"},
		"bad model rate":  {Pricing{ModelRates: []ModelRate{{Models: []string{"a"}, Rate: -1}}}, "pricing.model-rates[0].rate"},
		"duplicate model": {Pricing{ModelRates: []ModelRate{{Models: []string{"a"}, Rate: 0.5}, {Models: []string{"b", "A"}, Rate: 0.6}}}, "pricing.model-rates[1].models[1]"},
	} {
		_, err := NormalizePricing(tc.pricing)
		var policyErr *PolicyValidationError
		if !errors.As(err, &policyErr) {
			t.Errorf("%s: err = %v, want a policy error", name, err)
			continue
		}
		if policyErr.Field != tc.field {
			t.Errorf("%s: field = %q, want %q", name, policyErr.Field, tc.field)
		}
	}
}

func TestPricingRoundTrip(t *testing.T) {
	decoded, err := DecodePricing(EncodePricing(Pricing{Rate: rateOf(0.6)}))
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if got := decoded.RateAt(BilledModel{Name: "any"}, time.Time{}); got != 0.6 {
		t.Fatalf("rate after round trip = %v, want 0.6", got)
	}
	clone := decoded.Clone()
	*clone.Rate = 0.1
	if got := decoded.RateAt(BilledModel{Name: "any"}, time.Time{}); got != 0.6 {
		t.Fatalf("Clone shares the rate pointer: original now %v", got)
	}
	if raw := EncodePricing(Pricing{}); raw != "{}" {
		t.Fatalf("no rates encode as %q", raw)
	}
	for _, raw := range []string{"", "{}", "null"} {
		if got, err := DecodePricing(raw); err != nil || !got.IsZero() {
			t.Fatalf("DecodePricing(%q) = %+v, %v", raw, got, err)
		}
	}
	if _, err := DecodePricing("{broken"); err == nil {
		t.Fatal("a broken column must report an error")
	}
}

func TestPricingOverPrefersTheMoreSpecificLayer(t *testing.T) {
	template := Pricing{Rate: rateOf(0.8), ModelRates: []ModelRate{{ID: "t", Models: []string{"gpt-6.3-astra", "gpt-5"}, Rate: 0.6}}}
	user := Pricing{ModelRates: []ModelRate{{ID: "u", Models: []string{"GPT-6.3-astra"}, Rate: 0.5}}}
	fullPrice := Pricing{Rate: rateOf(1)}

	for name, tc := range map[string]struct {
		layers []Pricing
		rates  map[string]float64
	}{
		"nothing set anywhere": {nil, map[string]float64{"gpt-5": 1}},
		"template only":        {[]Pricing{template}, map[string]float64{"gpt-6.3-astra": 0.6, "claude": 0.8}},
		"user model rate wins, the rest falls through": {[]Pricing{user, template},
			map[string]float64{"gpt-6.3-astra": 0.5, "gpt-5": 0.6, "claude": 0.8}},
		"a key at full price ignores every discount below": {[]Pricing{fullPrice, user, template},
			map[string]float64{"gpt-6.3-astra": 1, "gpt-5": 1, "claude": 1}},
	} {
		merged := Pricing{}
		for i := len(tc.layers) - 1; i >= 0; i-- {
			merged = tc.layers[i].Over(merged)
		}
		for model, want := range tc.rates {
			if got := merged.RateAt(BilledModel{Name: model}, time.Time{}); got != want {
				t.Errorf("%s: RateFor(%q) = %v, want %v", name, model, got, want)
			}
		}
		if _, err := NormalizePricing(merged); err != nil {
			t.Errorf("%s: the merged layers must stay valid: %v", name, err)
		}
	}
	if len(template.ModelRates[0].Models) != 2 {
		t.Fatal("Over must not modify the layer below")
	}
}
