package billing

import (
	"context"
	"database/sql"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
)

// RaiseCreditTx adds usd to the total spending limit of an account that has one,
// and reports false for an account without.
//
// This is the difference to GrantQuota, which an administrator means: there the
// first amount becomes the limit. A reward must not do that. It would turn an
// account that may spend without end into one that stops at what it has used
// plus a few dollars.
func RaiseCreditTx(ctx context.Context, tx *sql.Tx, tenantID, userID string, usd float64, now time.Time) (bool, error) {
	if err := lockAccountTx(ctx, tx, tenantID, userID); err != nil {
		return false, err
	}
	row, err := lifetimeRowOf(ctx, tx, accountLifetimeSQL, tenantID, userID)
	if err != nil {
		return false, err
	}
	if row.limits().Cost.Lifetime <= 0 {
		return false, nil
	}
	// With a limit there, what was used so far does not enter into it.
	return true, addEndUserQuotaTx(ctx, tx, tenantID, userID, quota.Matrix{}, QuotaGrant{CostUSD: usd}, now)
}
