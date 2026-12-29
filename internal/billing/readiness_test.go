package billing

import (
	"context"
	"testing"
)

// The hint names the first thing to do, in the order an operator does them, and
// disappears exactly when a user has something to buy.
func TestPortalMissingNamesTheNextStep(t *testing.T) {
	t.Parallel()
	db := openBillingTestDB(t)
	const tenantID = "00000000-0000-0000-0000-000000000001"
	ctx := context.Background()
	svc := NewService(ServiceOptions{Store: NewStore(db)})
	aliceID, keyID := seedUserAndKey(t, db, tenantID, "alice", "Alice", 20, "Main Key", "sk-XXXXreadiness00000001")
	bobID, _ := seedUserAndKey(t, db, tenantID, "bob", "Bob", 20, "Main Key", "sk-XXXXreadiness00000002")
	expect := func(step, userID string, want MissingStep) {
		t.Helper()
		if got, err := svc.PortalMissing(ctx, tenantID, userID); err != nil || got != want {
			t.Fatalf("%s: %q %v, want %q", step, got, err, want)
		}
	}

	expect("nothing set up", "", MissingSwitch)
	settings, _, err := svc.Store().GetSettings(ctx, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	settings.Enabled = true
	if settings, err = svc.Store().UpsertSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	expect("switched on", "", MissingChannel)
	settings.XunhuWeChatEnabled, settings.XunhuWeChatAppID, settings.XunhuWeChatSecret = true, "wx-app", "wx-secret"
	if _, err = svc.Store().UpsertSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	expect("with a channel", "", MissingPlan)
	plan, err := svc.CreatePlan(ctx, tenantID, PlanInput{Name: "Monthly", Kind: PlanKindSubscription, PriceCents: 3000, DurationDays: 30, QuotaAmountUSD: 5})
	if err != nil {
		t.Fatal(err)
	}
	expect("with a plan", "", MissingBinding)
	if _, err := svc.UpsertBinding(ctx, tenantID, "", BindingInput{TargetKind: TargetKindAPIKey, TargetID: keyID, Enabled: true, PlanIDs: []string{plan.ID}}); err != nil {
		t.Fatal(err)
	}
	expect("with Alice's key assigned", "", "")
	expect("Alice", aliceID, "")
	expect("Bob", bobID, MissingBinding)
}
