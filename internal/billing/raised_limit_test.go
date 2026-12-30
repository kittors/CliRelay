package billing

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
)

const raisedLimitTenant = "00000000-0000-0000-0000-000000000001"

// boughtPack buys a pack of $50, 100 requests and 1000 tokens for a target that
// has used $120.55, 40 requests and 9000 tokens.
func boughtPack(t *testing.T, db *sql.DB, kind TargetKind, targetID string) {
	t.Helper()
	svc := NewService(ServiceOptions{
		Store: NewStore(db),
		LifetimeUsage: func(tenantID string, gotKind TargetKind, gotID string) (quota.Matrix, error) {
			if tenantID != raisedLimitTenant || gotKind != kind || gotID != targetID {
				return quota.Matrix{}, fmt.Errorf("asked for %s %s %s", tenantID, gotKind, gotID)
			}
			var used quota.Matrix
			used.Cost.Lifetime, used.Requests.Lifetime, used.Tokens.Lifetime = 120.55, 40, 9000
			return used, nil
		},
	})
	ctx := context.Background()
	plan, err := svc.CreatePlan(ctx, raisedLimitTenant, PlanInput{
		Name: "pack", Kind: PlanKindQuotaPack, PriceCents: 100, QuotaAmountUSD: 50, QuotaRequests: 100, QuotaTokens: 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	order, err := svc.CreateManualOrder(ctx, raisedLimitTenant, "admin", ManualOrderInput{TargetKind: kind, TargetID: targetID, PlanID: plan.ID})
	if err != nil {
		t.Fatal(err)
	}
	if order.Status != OrderStatusFulfilled {
		t.Fatalf("order is %s: %s", order.Status, order.FulfillmentError)
	}
}

// storedTotals reads the lifetime limits as an account and a key without one keep
// them: money and requests in their columns, tokens in the policy.
func storedTotals(t *testing.T, db *sql.DB, table, id string) string {
	t.Helper()
	var spend float64
	var requests int64
	var raw string
	if err := db.QueryRow(`SELECT COALESCE(spending_limit, 0), COALESCE(total_quota, 0), COALESCE(access_policy, '{}') FROM `+table+` WHERE id = ?`, id).Scan(&spend, &requests, &raw); err != nil {
		t.Fatal(err)
	}
	policy, _ := quota.DecodeAccessPolicy(raw)
	return fmt.Sprintf("$%g %d requests %g tokens", spend, requests, policy.Limits.Tokens.Lifetime)
}

// A lifetime limit counts everything ever used. Buying more therefore raises a
// limit that is there, and starts a new one from what was used before: a limit of
// just the $50 bought would cut off somebody who had used $120.
func TestBuyingQuotaCountsWhatWasUsedBefore(t *testing.T) {
	const fromUsage = "$170.55 140 requests 10000 tokens"

	t.Run("an account without a limit", func(t *testing.T) {
		db := openBillingTestDB(t)
		userID, _ := seedUserAndKey(t, db, raisedLimitTenant, "alice", "Alice", 0, "laptop", "sk-1")
		boughtPack(t, db, TargetKindEndUser, userID)
		if got := storedTotals(t, db, "end_users", userID); got != fromUsage {
			t.Fatalf("limits are %s, want %s", got, fromUsage)
		}
	})

	t.Run("an account with a limit", func(t *testing.T) {
		db := openBillingTestDB(t)
		userID, _ := seedUserAndKey(t, db, raisedLimitTenant, "alice", "Alice", 200, "laptop", "sk-1")
		boughtPack(t, db, TargetKindEndUser, userID)
		if got, want := storedTotals(t, db, "end_users", userID), "$250 140 requests 10000 tokens"; got != want {
			t.Fatalf("limits are %s, want %s", got, want)
		}
	})

	t.Run("an account whose template has a limit", func(t *testing.T) {
		db := openBillingTestDB(t)
		userID, _ := seedUserAndKey(t, db, raisedLimitTenant, "alice", "Alice", 0, "laptop", "sk-1")
		bindTemplate(t, db, "end_users", userID)
		boughtPack(t, db, TargetKindEndUser, userID)
		// $125 of the template plus the $50 bought.
		if got, want := storedTotals(t, db, "end_users", userID), "$50 140 requests 10000 tokens"; got != want {
			t.Fatalf("limits are %s, want %s", got, want)
		}
	})

	t.Run("a key without an account", func(t *testing.T) {
		for template, want := range map[bool]string{false: fromUsage, true: "$50 140 requests 10000 tokens"} {
			db := openBillingTestDB(t)
			_, keyID := seedUserAndKey(t, db, raisedLimitTenant, "alice", "Alice", 0, "laptop", "sk-1")
			if _, err := db.Exec(`UPDATE api_keys SET end_user_id = NULL WHERE id = ?`, keyID); err != nil {
				t.Fatal(err)
			}
			if template {
				bindTemplate(t, db, "api_keys", keyID)
			}
			boughtPack(t, db, TargetKindAPIKey, keyID)
			if got := storedTotals(t, db, "api_keys", keyID); got != want {
				t.Fatalf("with a template %v the limits are %s, want %s", template, got, want)
			}
			_ = db.Close()
		}
	})

	t.Run("a key of an account", func(t *testing.T) {
		db := openBillingTestDB(t)
		userID, keyID := seedUserAndKey(t, db, raisedLimitTenant, "alice", "Alice", 200, "laptop", "sk-1")
		boughtPack(t, db, TargetKindAPIKey, keyID)
		var raw string
		if err := db.QueryRow(`SELECT access_policy FROM api_keys WHERE id = ?`, keyID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		policy, _ := quota.DecodeAccessPolicy(raw)
		if got := fmt.Sprintf("$%g %g requests %g tokens", policy.Limits.Cost.Lifetime, policy.Limits.Requests.Lifetime, policy.Limits.Tokens.Lifetime); got != fromUsage {
			t.Fatalf("limits are %s, want %s", got, fromUsage)
		}
		// The account's own limit makes room for what was bought.
		if got, want := storedTotals(t, db, "end_users", userID), "$250 0 requests 0 tokens"; got != want {
			t.Fatalf("the account's limits are %s, want %s", got, want)
		}
	})
}

// bindTemplate binds the target to a template with $125 in all.
func bindTemplate(t *testing.T, db *sql.DB, table, id string) {
	t.Helper()
	var policy quota.AccessPolicy
	policy.Limits.Cost.Lifetime = 125
	if _, err := db.Exec(`INSERT INTO api_key_permission_profiles (id, tenant_id, name, access_policy) VALUES ('gold', ?, 'Gold', ?)`, raisedLimitTenant, quota.EncodeAccessPolicy(policy)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE `+table+` SET permission_profile_id = 'gold' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
}
