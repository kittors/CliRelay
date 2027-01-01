package signup

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"slices"
	"time"
)

// What an invite is worth is a list of rules, "who gets what, and when". Which
// moments and which rewards exist is this catalog: the panel draws its form from
// it and the settlement works from it, so a new kind is one entry here and its
// wording in the panel (features/invite-rules).

// Party is who a rule gives something to.
type Party string

const (
	Inviter Party = "inviter"
	Invitee Party = "invitee"
)

// Params are the numbers a moment or a reward is set to.
type Params map[string]float64

// Rule is one line of the terms of an invite.
type Rule struct {
	To         Party  `json:"to"`
	When       string `json:"when"`
	WhenParams Params `json:"when_params"`
	Give       string `json:"give"`
	GiveParams Params `json:"give_params"`
}

// Terms are what an invite promises. The caps are per inviter, over everybody
// they ever invited; 0 means none.
type Terms struct {
	Rules     []Rule  `json:"rules"`
	MaxPeople int     `json:"max_people"`
	MaxUSD    float64 `json:"max_usd"`
}

// of keeps the rules that give something to party.
func (t Terms) of(party Party) []Rule {
	out := make([]Rule, 0, len(t.Rules))
	for _, rule := range t.Rules {
		if rule.To == party {
			out = append(out, rule)
		}
	}
	return out
}

// FieldKind is how a number is written.
type FieldKind string

const (
	FieldUSD   FieldKind = "usd"
	FieldCount FieldKind = "count"
)

// Field is one number of a moment or a reward.
type Field struct {
	Name    string    `json:"name"`
	Kind    FieldKind `json:"kind"`
	Min     float64   `json:"min"`
	Max     float64   `json:"max"`
	Default float64   `json:"default"`
}

// NeedsPayments marks a kind that waits for payments, which the tenant may not
// take.
const NeedsPayments = "payments"

// Trigger is a moment a rule can wait for.
type Trigger struct {
	ID     string
	Fields []Field
	// Needs names the feature it depends on, "" for none.
	Needs string
	// Progress reports how far each of the new users has come. Nil for a moment
	// that is the sign-up itself. It is asked every minute for everybody who is
	// not there yet, so it has to answer for many at once.
	Progress func(ctx context.Context, tenantID string, userIDs []string) (map[string]float64, error)
	// Target is how far they have to come.
	Target func(Params) float64
}

// Reward is a thing a rule can give.
type Reward struct {
	ID     string
	Fields []Field
	// USD is what it counts for against the inviter's cap, 0 if it is not money.
	USD func(Params) float64
	// Grant gives it. applied is false when the account has nothing it could be
	// added to; nothing may have changed then.
	Grant func(ctx context.Context, tx *sql.Tx, tenantID, userID string, params Params, now time.Time) (applied bool, err error)
}

// Catalog is every kind of moment and reward there is, in the order the form
// offers them.
type Catalog struct {
	Triggers []Trigger
	Rewards  []Reward
}

func (c *Catalog) trigger(id string) *Trigger {
	if at := slices.IndexFunc(c.Triggers, func(t Trigger) bool { return t.ID == id }); at >= 0 {
		return &c.Triggers[at]
	}
	return nil
}

func (c *Catalog) reward(id string) *Reward {
	if at := slices.IndexFunc(c.Rewards, func(r Reward) bool { return r.ID == id }); at >= 0 {
		return &c.Rewards[at]
	}
	return nil
}

// usd is what a rule gives in dollars.
func (c *Catalog) usd(rule Rule) float64 {
	if reward := c.reward(rule.Give); reward != nil && reward.USD != nil {
		return reward.USD(rule.GiveParams)
	}
	return 0
}

const (
	maxRules     = 10
	maxCapPeople = 1000000
)

// Check returns the terms as they are stored: every kind known, every number
// there and within its bounds.
func (c *Catalog) Check(terms Terms) (Terms, error) {
	if len(terms.Rules) > maxRules {
		return Terms{}, invalid("rules", fmt.Sprintf("at most %d", maxRules))
	}
	if terms.MaxPeople < 0 || terms.MaxPeople > maxCapPeople {
		return Terms{}, invalid("max_people", fmt.Sprintf("0 to %d", maxCapPeople))
	}
	maxUSD, err := normalizeCredit("max_usd", terms.MaxUSD)
	if err != nil {
		return Terms{}, err
	}
	out := Terms{Rules: make([]Rule, 0, len(terms.Rules)), MaxPeople: terms.MaxPeople, MaxUSD: maxUSD}
	for i, rule := range terms.Rules {
		at := fmt.Sprintf("rules[%d]", i)
		if rule.To != Inviter && rule.To != Invitee {
			return Terms{}, invalid(at+".to", "invalid")
		}
		trigger, reward := c.trigger(rule.When), c.reward(rule.Give)
		if trigger == nil {
			return Terms{}, invalid(at+".when", "invalid")
		}
		if reward == nil {
			return Terms{}, invalid(at+".give", "invalid")
		}
		next := Rule{To: rule.To, When: trigger.ID, Give: reward.ID}
		if next.WhenParams, err = checkParams(at+".when_params", trigger.Fields, rule.WhenParams); err != nil {
			return Terms{}, err
		}
		if next.GiveParams, err = checkParams(at+".give_params", reward.Fields, rule.GiveParams); err != nil {
			return Terms{}, err
		}
		out.Rules = append(out.Rules, next)
	}
	return out, nil
}

func checkParams(path string, fields []Field, in Params) (Params, error) {
	out := Params{}
	for _, field := range fields {
		value, ok := in[field.Name]
		if !ok {
			value = field.Default
		}
		if field.Kind == FieldUSD {
			value = math.Round(value*100) / 100
		}
		if math.IsNaN(value) || value < field.Min || value > field.Max || (field.Kind == FieldCount && value != math.Trunc(value)) {
			return nil, invalid(path+"."+field.Name, fmt.Sprintf("%g to %g", field.Min, field.Max))
		}
		out[field.Name] = value
	}
	return out, nil
}
