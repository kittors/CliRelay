package enduser

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	sqlapikey "github.com/router-for-me/CLIProxyAPI/v6/internal/storage/sqlstore/apikey"
)

func TestKeyTemplates(t *testing.T) {
	db := openEndUserTestDB(t)
	exerciseKeyTemplates(t, db, policyTestTenant, policyTestActor(), func(name string) string {
		return insertPolicyTestUser(t, db, name)
	})
}

func TestPostgresKeyTemplates(t *testing.T) {
	db := openLegacyLockPostgresDB(t)
	actor := identity.Principal{EffectiveTenant: identity.Tenant{ID: identity.SystemTenantID}, Permissions: map[string]bool{"end_users.write": true}}
	exerciseKeyTemplates(t, db, identity.SystemTenantID, actor, func(name string) string {
		id := uuid.NewString()
		if _, err := db.ExecContext(context.Background(), `INSERT INTO end_users (id, tenant_id, username, username_normalized, display_name, password_hash)
			VALUES (?, ?, ?, ?, ?, 'x')`, id, identity.SystemTenantID, name, name, name); err != nil {
			t.Fatalf("insert account: %v", err)
		}
		return id
	})
}

func exerciseKeyTemplates(t *testing.T, db *sql.DB, tenantID string, actor identity.Principal, newUser func(string) string) {
	svc := NewService(db)
	ctx := context.Background()
	alice, bob := newUser("template_alice"), newUser("template_bob")
	keyOf := func(owner, name string) APIKey {
		t.Helper()
		keys, err := svc.ListKeys(ctx, tenantID, owner)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range keys {
			if key.Name == name {
				return key
			}
		}
		t.Fatalf("no key %s in %+v", name, keys)
		return APIKey{}
	}
	templateNow := func(id string) KeyTemplate {
		t.Helper()
		items, err := svc.ListKeyTemplates(ctx, tenantID, alice)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			if item.ID == id {
				return item
			}
		}
		t.Fatalf("no template %s in %+v", id, items)
		return KeyTemplate{}
	}
	if _, err := svc.UpdateUser(ctx, actor, tenantID, alice, nil, nil, nil, nil, &QuotaPatch{QuotaLimits: cell(quota.MetricCost, quota.PeriodDay, 50)}); err != nil {
		t.Fatal(err)
	}

	// A template stays within the account, and has a name of its own.
	if _, err := svc.CreateKeyTemplate(ctx, tenantID, alice, KeyTemplateInput{Name: "Big", QuotaLimits: cell(quota.MetricCost, quota.PeriodDay, 60)}); err == nil {
		t.Fatal("a template above the account's day was accepted")
	}
	rules := []quota.ModelRule{{Name: "Opus", Models: []string{"claude-opus-*"}, Limits: matrixOf(quota.MetricRequests, quota.PeriodDay, 5)}}
	limits := cell(quota.MetricCost, quota.PeriodDay, 10)
	limits.Set(quota.MetricTokens, quota.PeriodWeek, 9000)
	template, err := svc.CreateKeyTemplate(ctx, tenantID, alice, KeyTemplateInput{Name: " Interns ", QuotaLimits: limits, ModelRules: rules})
	if err != nil || template.Name != "Interns" || template.Version != 1 || template.QuotaLimits.Cost.Day != 10 || len(template.ModelRules) != 1 || len(template.KeyIDs) != 0 {
		t.Fatalf("template = %+v, %v", template, err)
	}
	if _, err := svc.CreateKeyTemplate(ctx, tenantID, alice, KeyTemplateInput{Name: "interns"}); !errors.Is(err, ErrDuplicateTemplateName) {
		t.Fatalf("same name = %v", err)
	}
	if _, err := svc.CreateKeyTemplate(ctx, tenantID, alice, KeyTemplateInput{Name: "  "}); !errors.Is(err, ErrValidation) {
		t.Fatalf("no name = %v", err)
	}
	if _, err := svc.CreateKeyTemplate(ctx, tenantID, bob, KeyTemplateInput{Name: "Interns"}); err != nil {
		t.Fatalf("another account may use the name: %v", err)
	}

	// A new key and an existing one follow it.
	name, other := "one", "two"
	created, err := svc.CreateKeyWithPatch(ctx, tenantID, alice, KeyPatch{Name: &name, TemplateID: &template.ID})
	if err != nil || created.APIKey.TemplateName != "Interns" || created.APIKey.QuotaLimits.Cost.Day != 10 || len(created.APIKey.ModelRules) != 1 {
		t.Fatalf("created = %+v, %v", created.APIKey, err)
	}
	second, err := svc.CreateKeyWithPatch(ctx, tenantID, alice, KeyPatch{Name: &other, QuotaLimits: cell(quota.MetricCost, quota.PeriodMonth, 40)})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.UpdateKeyWithPatch(ctx, tenantID, alice, second.APIKey.ID, KeyPatch{TemplateID: &template.ID}); err != nil {
		t.Fatal(err)
	}
	if two := keyOf(alice, "two"); two.TemplateID != template.ID || two.QuotaLimits.Cost.Month != 0 || two.QuotaLimits.Cost.Day != 10 || two.QuotaLimits.Tokens.Week != 9000 {
		t.Fatalf("what the key had on its own is replaced: %+v", two)
	}
	if got := templateNow(template.ID); len(got.KeyIDs) != 2 {
		t.Fatalf("keys of the template = %v", got.KeyIDs)
	}

	// Limits together with a template, and a template of somebody else, are refused.
	bobs, _ := svc.ListKeyTemplates(ctx, tenantID, bob)
	for step, patch := range map[string]KeyPatch{
		"both":            {TemplateID: &template.ID, QuotaLimits: cell(quota.MetricCost, quota.PeriodDay, 1)},
		"somebody else's": {TemplateID: &bobs[0].ID},
	} {
		if err := svc.UpdateKeyWithPatch(ctx, tenantID, alice, second.APIKey.ID, patch); !errors.Is(err, ErrValidation) {
			t.Fatalf("%s = %v", step, err)
		}
	}

	// Changing the template changes the keys that follow it, and no others.
	third := "three"
	if _, err := svc.CreateKeyWithPatch(ctx, tenantID, alice, KeyPatch{Name: &third, QuotaLimits: cell(quota.MetricCost, quota.PeriodDay, 7)}); err != nil {
		t.Fatal(err)
	}
	changed, err := svc.UpdateKeyTemplate(ctx, tenantID, alice, template.ID, 1, KeyTemplateInput{Name: "Interns", QuotaLimits: cell(quota.MetricCost, quota.PeriodDay, 20)})
	if err != nil || changed.Version != 2 || changed.QuotaLimits.Tokens.Week != 0 || len(changed.ModelRules) != 0 {
		t.Fatalf("changed = %+v, %v", changed, err)
	}
	if one, two, three := keyOf(alice, "one"), keyOf(alice, "two"), keyOf(alice, "three"); one.QuotaLimits != changed.QuotaLimits || two.QuotaLimits != changed.QuotaLimits || len(one.ModelRules) != 0 || three.QuotaLimits.Cost.Day != 7 {
		t.Fatalf("keys = %+v %+v %+v", one, two, three)
	}
	if _, err := svc.UpdateKeyTemplate(ctx, tenantID, alice, template.ID, 1, KeyTemplateInput{Name: "Interns"}); !errors.Is(err, ErrTemplateChanged) {
		t.Fatalf("stale version = %v", err)
	}
	if _, err := svc.UpdateKeyTemplate(ctx, tenantID, bob, template.ID, 2, KeyTemplateInput{Name: "Mine now"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("somebody else's template = %v", err)
	}

	// Renaming a key, or sending the same limits again, keeps it on the template;
	// other limits take it off.
	renamed := "one-renamed"
	if err := svc.UpdateKeyWithPatch(ctx, tenantID, alice, created.APIKey.ID, KeyPatch{Name: &renamed, QuotaLimits: cell(quota.MetricCost, quota.PeriodDay, 20)}); err != nil {
		t.Fatal(err)
	}
	if one := keyOf(alice, renamed); one.TemplateID != template.ID {
		t.Fatalf("one = %+v", one)
	}
	if err := svc.UpdateKeyWithPatch(ctx, tenantID, alice, created.APIKey.ID, KeyPatch{QuotaLimits: cell(quota.MetricCost, quota.PeriodDay, 3)}); err != nil {
		t.Fatal(err)
	}
	if one := keyOf(alice, renamed); one.TemplateID != "" || one.QuotaLimits.Cost.Day != 3 {
		t.Fatalf("one = %+v", one)
	}

	// Replacing the whole key list, as the panel does, keeps the binding.
	keys := sqlapikey.NewTenantStore(db, tenantID)
	if err := keys.ReplaceAll(keys.List()); err != nil {
		t.Fatal(err)
	}
	if two := keyOf(alice, "two"); two.TemplateID != template.ID {
		t.Fatalf("two = %+v", two)
	}

	// Lowering the account lowers the template with its keys, through the account
	// itself and through its permission profile.
	if _, err := svc.UpdateUser(ctx, actor, tenantID, alice, nil, nil, nil, nil, &QuotaPatch{QuotaLimits: cell(quota.MetricCost, quota.PeriodDay, 15)}); err != nil {
		t.Fatal(err)
	}
	if got, two := templateNow(template.ID), keyOf(alice, "two"); got.QuotaLimits.Cost.Day != 15 || got.Version != 3 || two.QuotaLimits.Cost.Day != 15 || two.TemplateID != template.ID {
		t.Fatalf("lowered = %+v %+v", got, two)
	}
	profile := sqlapikey.PermissionProfileRow{ID: "tpl", Name: "Tpl", DailySpendingLimit: 12, PeriodSpendingLimits: quota.PeriodSpendingLimits{Day: 12}}
	if err := keys.ReplaceAllPermissionProfiles([]sqlapikey.PermissionProfileRow{profile}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.BindPermissionProfile(ctx, actor, tenantID, []string{alice}, "tpl"); err != nil {
		t.Fatal(err)
	}
	if got := templateNow(template.ID); got.QuotaLimits.Cost.Day != 12 {
		t.Fatalf("bound = %+v", got)
	}
	profile.DailySpendingLimit, profile.PeriodSpendingLimits.Day = 8, 8
	if err := keys.ReplaceAllPermissionProfiles([]sqlapikey.PermissionProfileRow{profile}); err != nil {
		t.Fatal(err)
	}
	if got, two := templateNow(template.ID), keyOf(alice, "two"); got.QuotaLimits.Cost.Day != 8 || two.QuotaLimits.Cost.Day != 8 {
		t.Fatalf("lowered through the profile = %+v %+v", got, two)
	}

	// Leaving a template, and deleting it, keep the values.
	none := ""
	if err := svc.UpdateKeyWithPatch(ctx, tenantID, alice, second.APIKey.ID, KeyPatch{TemplateID: &none}); err != nil {
		t.Fatal(err)
	}
	if two := keyOf(alice, "two"); two.TemplateID != "" || two.QuotaLimits.Cost.Day != 8 {
		t.Fatalf("left = %+v", two)
	}
	if err := svc.UpdateKeyWithPatch(ctx, tenantID, alice, second.APIKey.ID, KeyPatch{TemplateID: &template.ID}); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteKeyTemplate(ctx, tenantID, bob, template.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("somebody else's template = %v", err)
	}
	if err := svc.DeleteKeyTemplate(ctx, tenantID, alice, template.ID); err != nil {
		t.Fatal(err)
	}
	if two := keyOf(alice, "two"); two.TemplateID != "" || two.QuotaLimits.Cost.Day != 8 {
		t.Fatalf("deleted = %+v", two)
	}

	// A deleted key no longer counts for its template.
	for i := range MaxKeyTemplates {
		template, err = svc.CreateKeyTemplate(ctx, tenantID, alice, KeyTemplateInput{Name: fmt.Sprintf("t%d", i)})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.CreateKeyTemplate(ctx, tenantID, alice, KeyTemplateInput{Name: "one more"}); !errors.Is(err, ErrTooManyTemplates) {
		t.Fatalf("one too many = %v", err)
	}
	if err := svc.UpdateKeyWithPatch(ctx, tenantID, alice, second.APIKey.ID, KeyPatch{TemplateID: &template.ID}); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteKey(ctx, tenantID, alice, second.APIKey.ID); err != nil {
		t.Fatal(err)
	}
	if got := templateNow(template.ID); len(got.KeyIDs) != 0 {
		t.Fatalf("keys of the template = %v", got.KeyIDs)
	}
}
