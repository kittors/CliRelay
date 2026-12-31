package enduser

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	sqlapikey "github.com/router-for-me/CLIProxyAPI/v6/internal/storage/sqlstore/apikey"
)

func TestOwnerRatesOfKeysAndTemplates(t *testing.T) {
	db := openEndUserTestDB(t)
	exerciseOwnerRates(t, db, policyTestTenant, func(name string) string { return insertPolicyTestUser(t, db, name) })
}

func TestPostgresOwnerRatesOfKeysAndTemplates(t *testing.T) {
	db := openLegacyLockPostgresDB(t)
	exerciseOwnerRates(t, db, identity.SystemTenantID, func(name string) string {
		id := uuid.NewString()
		if _, err := db.ExecContext(context.Background(), `INSERT INTO end_users (id, tenant_id, username, username_normalized, display_name, password_hash)
			VALUES (?, ?, ?, ?, ?, 'x')`, id, identity.SystemTenantID, name, name, name); err != nil {
			t.Fatalf("insert account: %v", err)
		}
		return id
	})
}

func exerciseOwnerRates(t *testing.T, db *sql.DB, tenantID string, newUser func(string) string) {
	svc := NewService(db)
	ctx := t.Context()
	alice := newUser("rate_alice")
	rate := func(v float64) *quota.Pricing { return &quota.Pricing{Rate: &v} }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	keyOf := func(id string) APIKey {
		t.Helper()
		keys, err := svc.ListKeys(ctx, tenantID, alice)
		must(err)
		for _, key := range keys {
			if key.ID == id {
				return key
			}
		}
		t.Fatalf("no key %s", id)
		return APIKey{}
	}
	expect := func(step, id string, want quota.Pricing, templateID string) {
		t.Helper()
		key := keyOf(id)
		if quota.EncodePricing(key.OwnerPricing) != quota.EncodePricing(want) || key.TemplateID != templateID {
			t.Fatalf("%s: rate %s on template %q, want %s on %q", step, quota.EncodePricing(key.OwnerPricing), key.TemplateID, quota.EncodePricing(want), templateID)
		}
		// What the administrator set is another thing and stays out of it.
		if !key.Pricing.IsZero() {
			t.Fatalf("%s: the administrator's rate is %+v", step, key.Pricing)
		}
	}

	// Naming only some models leaves the others at the cost, whatever the account pays.
	one, two := "one", "two"
	created, err := svc.CreateKeyWithPatch(ctx, tenantID, alice, KeyPatch{Name: &one, OwnerPricing: &quota.Pricing{ModelRates: []quota.ModelRate{{ID: "r1", Models: []string{"claude-*"}, Rate: 1.5}}}})
	must(err)
	first := created.APIKey.ID
	full := quota.Pricing{Rate: rate(1).Rate, ModelRates: []quota.ModelRate{{ID: "r1", Models: []string{"claude-*"}, Rate: 1.5}}}
	if quota.EncodePricing(created.APIKey.OwnerPricing) != quota.EncodePricing(full) {
		t.Fatalf("created = %+v", created.APIKey.OwnerPricing)
	}
	expect("created", first, full, "")
	bad := -1.0
	if err := svc.UpdateKeyWithPatch(ctx, tenantID, alice, first, KeyPatch{OwnerPricing: &quota.Pricing{Rate: &bad}}); !errors.Is(err, quota.ErrInvalidAccessPolicy) {
		t.Fatalf("a bad rate = %v", err)
	}
	must(svc.UpdateKeyWithPatch(ctx, tenantID, alice, first, KeyPatch{OwnerPricing: rate(0.8)}))
	expect("changed", first, *rate(0.8), "")
	renamed := "one-renamed"
	must(svc.UpdateKeyWithPatch(ctx, tenantID, alice, first, KeyPatch{Name: &renamed, QuotaLimits: cell(quota.MetricCost, quota.PeriodDay, 3)}))
	expect("something else changed", first, *rate(0.8), "")
	keys := sqlapikey.NewTenantStore(db, tenantID)
	must(keys.ReplaceAll(keys.List()))
	expect("the panel saved the whole list", first, *rate(0.8), "")
	must(svc.UpdateKeyWithPatch(ctx, tenantID, alice, first, KeyPatch{OwnerPricing: &quota.Pricing{}}))
	expect("back to the account's", first, quota.Pricing{}, "")

	// A template carries a rate like it carries limits.
	template, err := svc.CreateKeyTemplate(ctx, tenantID, alice, KeyTemplateInput{Name: "Friends", Pricing: rate(0.9)})
	must(err)
	if quota.EncodePricing(template.Pricing) != quota.EncodePricing(*rate(0.9)) {
		t.Fatalf("template = %+v", template)
	}
	created, err = svc.CreateKeyWithPatch(ctx, tenantID, alice, KeyPatch{Name: &two, TemplateID: &template.ID})
	must(err)
	second := created.APIKey.ID
	expect("new on the template", second, *rate(0.9), template.ID)
	must(svc.UpdateKeyWithPatch(ctx, tenantID, alice, first, KeyPatch{TemplateID: &template.ID}))
	expect("moved to the template", first, *rate(0.9), template.ID)
	if err := svc.UpdateKeyWithPatch(ctx, tenantID, alice, first, KeyPatch{TemplateID: &template.ID, OwnerPricing: rate(1)}); !errors.Is(err, ErrValidation) {
		t.Fatalf("a rate next to a template = %v", err)
	}
	template, err = svc.UpdateKeyTemplate(ctx, tenantID, alice, template.ID, template.Version, KeyTemplateInput{Name: "Friends"})
	must(err)
	expect("saved by a panel that knows no rates", first, *rate(0.9), template.ID)
	template, err = svc.UpdateKeyTemplate(ctx, tenantID, alice, template.ID, template.Version, KeyTemplateInput{Name: "Friends", Pricing: rate(0.7)})
	must(err)
	expect("the template changed", first, *rate(0.7), template.ID)
	expect("the template changed", second, *rate(0.7), template.ID)
	must(svc.UpdateKeyWithPatch(ctx, tenantID, alice, first, KeyPatch{OwnerPricing: rate(0.7)}))
	expect("the same rate again", first, *rate(0.7), template.ID)
	must(svc.UpdateKeyWithPatch(ctx, tenantID, alice, first, KeyPatch{OwnerPricing: rate(0.6)}))
	expect("a rate of its own", first, *rate(0.6), "")
	template, err = svc.UpdateKeyTemplate(ctx, tenantID, alice, template.ID, template.Version, KeyTemplateInput{Name: "Friends", Pricing: &quota.Pricing{}})
	must(err)
	expect("the template without a rate", second, quota.Pricing{}, template.ID)
	expect("a key that left it", first, *rate(0.6), "")

	// Leaving and deleting a template keep the rate, as they keep the limits.
	template, err = svc.UpdateKeyTemplate(ctx, tenantID, alice, template.ID, template.Version, KeyTemplateInput{Name: "Friends", Pricing: rate(2)})
	must(err)
	must(svc.DeleteKeyTemplate(ctx, tenantID, alice, template.ID))
	expect("the template is gone", second, *rate(2), "")
}
