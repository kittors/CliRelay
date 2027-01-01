package signup

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/billing"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// The kinds that come with the gateway.
const (
	WhenSignup = "signup"
	WhenSpend  = "spend"
	WhenPaid   = "paid"

	GiveCredit = "credit"

	paramUSD = "usd"
)

// StandardCatalog is the catalog every tenant chooses from.
func StandardCatalog(db *sql.DB) *Catalog {
	usd := func(preset float64) []Field {
		return []Field{{Name: paramUSD, Kind: FieldUSD, Min: 0.01, Max: maxCreditUSD, Default: preset}}
	}
	return &Catalog{
		Triggers: []Trigger{
			{ID: WhenSignup},
			{
				ID: WhenSpend, Fields: usd(1), Progress: spentByUsers,
				Target: func(p Params) float64 { return p[paramUSD] },
			},
			{
				ID: WhenPaid, Needs: NeedsPayments,
				Progress: func(ctx context.Context, tenantID string, userIDs []string) (map[string]float64, error) {
					return paymentsOfUsers(ctx, db, tenantID, userIDs)
				},
				Target: func(Params) float64 { return 1 },
			},
		},
		Rewards: []Reward{{
			ID: GiveCredit, Fields: usd(5),
			USD: func(p Params) float64 { return p[paramUSD] },
			Grant: func(ctx context.Context, tx *sql.Tx, tenantID, userID string, p Params, now time.Time) (bool, error) {
				return billing.RaiseCreditTx(ctx, tx, tenantID, userID, p[paramUSD], now)
			},
		}},
	}
}

// spentByUsers reads what the total limit counts, billing rates included: the
// figure the new user sees in the portal, and the one the rule is about.
func spentByUsers(_ context.Context, tenantID string, userIDs []string) (map[string]float64, error) {
	snapshots, err := usage.QueryEndUserQuotaUsageSnapshotsAt(tenantID, userIDs, time.Now())
	if err != nil {
		return nil, err
	}
	out := make(map[string]float64, len(snapshots))
	for id, snapshot := range snapshots {
		out[id] = snapshot.Total.Value(quota.MetricCost, quota.PeriodLifetime)
	}
	return out, nil
}

// paymentsOfUsers counts the orders they paid money for, whatever became of the
// order after that; one an administrator booked by hand was paid as well.
func paymentsOfUsers(ctx context.Context, db *sql.DB, tenantID string, userIDs []string) (map[string]float64, error) {
	if len(userIDs) == 0 {
		return map[string]float64{}, nil
	}
	args := []any{tenantID}
	for _, id := range userIDs {
		args = append(args, id)
	}
	rows, err := db.QueryContext(ctx, `SELECT end_user_id, COUNT(*) FROM billing_orders
		WHERE tenant_id = ? AND end_user_id IN (`+marks(len(userIDs))+`) AND paid_at IS NOT NULL AND amount_cents > 0
		GROUP BY end_user_id`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]float64)
	for rows.Next() {
		var id string
		var n float64
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

func marks(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

// DefaultTemplate is what a tenant that never chose one uses.
const DefaultTemplate = "spend_first"

// builtinTemplates come ready to use. The amounts are a start: a tenant changes
// them, and can always go back to these.
func builtinTemplates() []Template {
	welcome := Rule{To: Invitee, When: WhenSignup, WhenParams: Params{}, Give: GiveCredit, GiveParams: Params{paramUSD: 5}}
	thanks := func(when string, params Params) Rule {
		return Rule{To: Inviter, When: when, WhenParams: params, Give: GiveCredit, GiveParams: Params{paramUSD: 5}}
	}
	return []Template{
		{ID: DefaultTemplate, Terms: Terms{Rules: []Rule{welcome, thanks(WhenSpend, Params{paramUSD: 1})}}},
		{ID: "both", Terms: Terms{Rules: []Rule{welcome, thanks(WhenSignup, Params{})}}},
		{ID: "newcomer", Terms: Terms{Rules: []Rule{welcome}}},
		{ID: "paid", Terms: Terms{Rules: []Rule{welcome, thanks(WhenPaid, Params{})}}},
		{ID: "record", Terms: Terms{Rules: []Rule{}}},
	}
}
