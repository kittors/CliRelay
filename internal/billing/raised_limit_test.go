package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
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

// totalsInForce is what the gateway checks: the row's own limits or its
// template's, and what was added.
func totalsInForce(t *testing.T, db *sql.DB, table, id string) string {
	t.Helper()
	query := map[string]string{"end_users": accountLifetimeSQL, "api_keys": keyLifetimeSQL}[table]
	row, err := lifetimeRowOf(context.Background(), db, query, raisedLimitTenant, id)
	if err != nil {
		t.Fatal(err)
	}
	limits := row.limits()
	return fmt.Sprintf("$%g %g requests %g tokens", limits.Cost.Lifetime, limits.Requests.Lifetime, limits.Tokens.Lifetime)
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
		if got := totalsInForce(t, db, "end_users", userID); got != fromUsage {
			t.Fatalf("limits are %s, want %s", got, fromUsage)
		}
	})

	t.Run("an account with a limit", func(t *testing.T) {
		db := openBillingTestDB(t)
		userID, _ := seedUserAndKey(t, db, raisedLimitTenant, "alice", "Alice", 200, "laptop", "sk-1")
		boughtPack(t, db, TargetKindEndUser, userID)
		if got, want := totalsInForce(t, db, "end_users", userID), "$250 140 requests 10000 tokens"; got != want {
			t.Fatalf("limits are %s, want %s", got, want)
		}
	})

	t.Run("an account whose template has a limit", func(t *testing.T) {
		db := openBillingTestDB(t)
		userID, _ := seedUserAndKey(t, db, raisedLimitTenant, "alice", "Alice", 0, "laptop", "sk-1")
		bindTemplate(t, db, "end_users", userID)
		boughtPack(t, db, TargetKindEndUser, userID)
		// The template's $125, 5000 requests and 20000 tokens, plus what was bought.
		if got, want := totalsInForce(t, db, "end_users", userID), "$175 5100 requests 21000 tokens"; got != want {
			t.Fatalf("limits are %s, want %s", got, want)
		}
	})

	t.Run("a key without an account", func(t *testing.T) {
		for template, want := range map[bool]string{false: fromUsage, true: "$175 5100 requests 21000 tokens"} {
			db := openBillingTestDB(t)
			_, keyID := seedUserAndKey(t, db, raisedLimitTenant, "alice", "Alice", 0, "laptop", "sk-1")
			if _, err := db.Exec(`UPDATE api_keys SET end_user_id = NULL WHERE id = ?`, keyID); err != nil {
				t.Fatal(err)
			}
			if template {
				bindTemplate(t, db, "api_keys", keyID)
			}
			boughtPack(t, db, TargetKindAPIKey, keyID)
			if got := totalsInForce(t, db, "api_keys", keyID); got != want {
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
		if got, want := totalsInForce(t, db, "end_users", userID), "$250 0 requests 0 tokens"; got != want {
			t.Fatalf("the account's limits are %s, want %s", got, want)
		}
	})

	// The limits of the template hold for the account and so for the key.
	t.Run("a key of an account with a template", func(t *testing.T) {
		db := openBillingTestDB(t)
		userID, keyID := seedUserAndKey(t, db, raisedLimitTenant, "alice", "Alice", 0, "laptop", "sk-1")
		bindTemplate(t, db, "end_users", userID)
		boughtPack(t, db, TargetKindAPIKey, keyID)
		if got, want := totalsInForce(t, db, "end_users", userID), "$175 5100 requests 21000 tokens"; got != want {
			t.Fatalf("the account's limits are %s, want %s", got, want)
		}
	})

	t.Run("a template without limits", func(t *testing.T) {
		for table, kind := range map[string]TargetKind{"end_users": TargetKindEndUser, "api_keys": TargetKindAPIKey} {
			db := openBillingTestDB(t)
			userID, keyID := seedUserAndKey(t, db, raisedLimitTenant, "alice", "Alice", 0, "laptop", "sk-1")
			if _, err := db.Exec(`UPDATE api_keys SET end_user_id = NULL WHERE id = ?`, keyID); err != nil {
				t.Fatal(err)
			}
			id := map[string]string{"end_users": userID, "api_keys": keyID}[table]
			bindTemplate(t, db, table, id)
			if _, err := db.Exec(`UPDATE api_key_permission_profiles SET total_quota = 0, access_policy = '{}'`); err != nil {
				t.Fatal(err)
			}
			boughtPack(t, db, kind, id)
			if got := totalsInForce(t, db, table, id); got != fromUsage {
				t.Fatalf("%s: limits are %s, want %s", table, got, fromUsage)
			}
			_ = db.Close()
		}
	})
}

// Every grant adds to the last one, and a refused one changes nothing.
func TestGrantsAddUp(t *testing.T) {
	db := openBillingTestDB(t)
	userID, _ := seedUserAndKey(t, db, raisedLimitTenant, "alice", "Alice", 0, "laptop", "sk-1")
	bindTemplate(t, db, "end_users", userID)
	svc := NewService(ServiceOptions{Store: NewStore(db)})
	for range 3 {
		if err := svc.GrantQuota(t.Context(), raisedLimitTenant, TargetKindEndUser, userID, QuotaGrant{CostUSD: 12.5, Requests: 10, Tokens: 7}); err != nil {
			t.Fatal(err)
		}
	}
	const want = "$162.5 5030 requests 20021 tokens"
	if got := totalsInForce(t, db, "end_users", userID); got != want {
		t.Fatalf("limits are %s, want %s", got, want)
	}
	for _, bad := range []QuotaGrant{{}, {CostUSD: -1}, {Requests: -1}, {Tokens: -1}, {CostUSD: MaxGrantUSD + 1}, {CostUSD: math.NaN()}} {
		var invalid *FieldError
		if err := svc.GrantQuota(t.Context(), raisedLimitTenant, TargetKindEndUser, userID, bad); !errors.As(err, &invalid) {
			t.Fatalf("%+v: got %v", bad, err)
		}
	}
	if err := svc.GrantQuota(t.Context(), raisedLimitTenant, TargetKindEndUser, "nobody", QuotaGrant{CostUSD: 1}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an account that does not exist: got %v", err)
	}
	if got := totalsInForce(t, db, "end_users", userID); got != want {
		t.Fatalf("a refused grant left %s, want %s", got, want)
	}
}

// bindTemplate binds the target to a template with $125, 5000 requests and 20000
// tokens in all.
func bindTemplate(t *testing.T, db *sql.DB, table, id string) {
	t.Helper()
	var policy quota.AccessPolicy
	policy.Limits.Cost.Lifetime, policy.Limits.Tokens.Lifetime = 125, 20000
	if _, err := db.Exec(`INSERT INTO api_key_permission_profiles (id, tenant_id, name, total_quota, access_policy) VALUES ('gold', ?, 'Gold', 5000, ?)`, raisedLimitTenant, quota.EncodeAccessPolicy(policy)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE `+table+` SET permission_profile_id = 'gold' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
}
