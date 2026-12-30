package enduser

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	sqlapikey "github.com/router-for-me/CLIProxyAPI/v6/internal/storage/sqlstore/apikey"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

func rate(v float64) *float64 { return &v }

func totalProfile(id string, total float64, defaultRate *float64) sqlapikey.PermissionProfileRow {
	return sqlapikey.PermissionProfileRow{ID: id, Name: id,
		AccessPolicy: quota.AccessPolicy{Limits: matrixOf(quota.MetricCost, quota.PeriodLifetime, total)},
		Pricing:      quota.Pricing{Rate: defaultRate},
	}
}

func TestProfileTotalAddsToAccountTotal(t *testing.T) {
	db := openEndUserTestDB(t)
	exerciseProfileTotals(t, db, policyTestTenant, policyTestActor(), func(name string) string { return insertPolicyTestUser(t, db, name) })
}

// exerciseProfileTotals 走一遍「模板给总额度 + 账号另加」的全过程；SQLite 与 PostgreSQL 共用。
func exerciseProfileTotals(t *testing.T, db *sql.DB, tenantID string, actor identity.Principal, newUser func(name string) string) {
	t.Helper()
	ctx := context.Background()
	svc := NewService(db)
	store := sqlapikey.NewTenantStore(db, tenantID)
	userID := newUser("total-a")
	other := newUser("total-b")
	if err := store.ReplaceAllPermissionProfiles([]sqlapikey.PermissionProfileRow{totalProfile("starter", 100, rate(0.6))}); err != nil {
		t.Fatalf("seed profile: %v", err)
	}
	bind := "starter"
	for _, id := range []string{userID, other} {
		if _, err := svc.UpdateUser(ctx, actor, tenantID, id, nil, nil, nil, nil, &QuotaPatch{PermissionProfileID: &bind}); err != nil {
			t.Fatalf("bind: %v", err)
		}
	}
	// 绑定后账号还能单独加额度，生效的是两份之和。
	if _, err := svc.UpdateUser(ctx, actor, tenantID, userID, nil, nil, nil, nil,
		&QuotaPatch{QuotaLimits: cell(quota.MetricCost, quota.PeriodLifetime, 25)}); err != nil {
		t.Fatalf("top up: %v", err)
	}
	// 绑定模板的账号也能有自己的倍率：设到的模型用自己的，其余看模板。
	if _, err := svc.UpdateUser(ctx, actor, tenantID, userID, nil, nil, nil, nil, &QuotaPatch{Pricing: &quota.Pricing{
		ModelRates: []quota.ModelRate{{Models: []string{"gpt-6.3-astra"}, Rate: 0.3}},
	}}); err != nil {
		t.Fatalf("rate on a bound account: %v", err)
	}
	bound, err := svc.GetUser(ctx, tenantID, userID)
	if err != nil {
		t.Fatal(err)
	}
	if got := usage.EffectiveEndUserQuotaWithProfiles(bound.AccountQuota(), store.ListPermissionProfiles()).EffectivePricing(); got.RateAt(quota.BilledModel{Name: "gpt-6.3-astra"}, time.Time{}) != 0.3 || got.RateAt(quota.BilledModel{Name: "other"}, time.Time{}) != 0.6 {
		t.Fatalf("bound pricing = %+v", got)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	effective, err := effectiveAccountTx(ctx, tx, tenantID, userID, false)
	_ = tx.Rollback()
	if err != nil || effective.Matrix.Cost.Lifetime != 125 {
		t.Fatalf("effective total = %v (%v), want 125", effective.Matrix.Cost.Lifetime, err)
	}

	// Key 的总额度以两份之和为上限。
	name := "total-key"
	if _, err := svc.CreateKeyWithPatch(ctx, tenantID, userID, KeyPatch{Name: &name, QuotaLimits: cell(quota.MetricCost, quota.PeriodLifetime, 130)}); err == nil {
		t.Fatal("a key above template total + account total must be rejected")
	}
	created, err := svc.CreateKeyWithPatch(ctx, tenantID, userID, KeyPatch{Name: &name, QuotaLimits: cell(quota.MetricCost, quota.PeriodLifetime, 120)})
	if err != nil {
		t.Fatalf("create key: %v", err)
	}
	// 模板降额时按两份之和压低 Key，而不是只看模板那一份。
	result, err := store.ReplaceAllPermissionProfilesWithCaps([]sqlapikey.PermissionProfileRow{totalProfile("starter", 80, rate(0.6))}, true)
	if err != nil {
		t.Fatalf("lower profile: %v", err)
	}
	if len(result.CappedCells) != 1 || result.CappedCells[0].To != 105 {
		t.Fatalf("capped cells = %+v, want the key capped to 80 + 25", result.CappedCells)
	}
	if created.APIKey.ID != result.CappedCells[0].ID {
		t.Fatalf("capped key = %s, want %s", result.CappedCells[0].ID, created.APIKey.ID)
	}

	// 解绑：模板那一份并进账号，不会从「有上限」变成「不限」；模板的倍率也并进账号，不会突然变回原价。
	empty := ""
	if _, err := svc.UpdateUser(ctx, actor, tenantID, userID, nil, nil, nil, nil, &QuotaPatch{PermissionProfileID: &empty}); err != nil {
		t.Fatalf("unbind: %v", err)
	}
	row, err := svc.GetUser(ctx, tenantID, userID)
	if err != nil || row.SpendingLimit != 105 || row.QuotaLimits.Cost.Lifetime != 105 ||
		row.Pricing.RateAt(quota.BilledModel{Name: "gpt-6.3-astra"}, time.Time{}) != 0.3 || row.Pricing.RateAt(quota.BilledModel{Name: "other"}, time.Time{}) != 0.6 {
		t.Fatalf("after unbind: total %v, pricing %+v (%v)", row.SpendingLimit, row.Pricing, err)
	}

	// 删除模板：还绑着它的账号同样保住总额度与倍率。
	if err := store.ReplaceAllPermissionProfiles(nil); err != nil {
		t.Fatalf("delete profile: %v", err)
	}
	row, err = svc.GetUser(ctx, tenantID, other)
	if err != nil || row.SpendingLimit != 80 || row.Pricing.RateAt(quota.BilledModel{Name: "any"}, time.Time{}) != 0.6 {
		t.Fatalf("after deleting the profile: total %v, pricing %+v (%v), want 80 at 0.6", row.SpendingLimit, row.Pricing, err)
	}

	// 直接设自己的倍率；非法值报错并指出字段。
	if _, err := svc.UpdateUser(ctx, actor, tenantID, userID, nil, nil, nil, nil, &QuotaPatch{Pricing: &quota.Pricing{
		Rate: rate(0.8), ModelRates: []quota.ModelRate{{Models: []string{"gpt-6.3-astra"}, Rate: 0.6}},
	}}); err != nil {
		t.Fatalf("set rates: %v", err)
	}
	row, err = svc.GetUser(ctx, tenantID, userID)
	if err != nil || row.Pricing.RateAt(quota.BilledModel{Name: "gpt-6.3-astra"}, time.Time{}) != 0.6 || row.Pricing.RateAt(quota.BilledModel{Name: "other"}, time.Time{}) != 0.8 {
		t.Fatalf("stored pricing = %+v (%v)", row.Pricing, err)
	}
	var policyErr *quota.PolicyValidationError
	if _, err := svc.UpdateUser(ctx, actor, tenantID, userID, nil, nil, nil, nil, &QuotaPatch{Pricing: &quota.Pricing{Rate: rate(-1)}}); !errors.As(err, &policyErr) || policyErr.Field != "pricing.rate" {
		t.Fatalf("negative rate err = %v", err)
	}
}

func TestApplyEffectiveQuotaKeepsOwnTotalWritable(t *testing.T) {
	profiles := []usage.APIKeyPermissionProfileRow{totalProfile("starter", 100, rate(0.6))}
	user := User{ID: "u", PermissionProfileID: "starter", SpendingLimit: 25}
	// 列表与修改后的响应会重复叠加模板；重复调用不能把模板的额度加两遍。
	for range 2 {
		effective := usage.EffectiveEndUserQuotaWithProfiles(user.AccountQuota(), profiles)
		if effective.TotalSpendingLimit() != 125 || effective.QuotaMatrix().Cost.Lifetime != 125 {
			t.Fatalf("effective total = %v", effective.TotalSpendingLimit())
		}
		ApplyEffectiveQuota(&user, effective)
		if user.SpendingLimit != 25 || user.ProfileSpendingLimit != 100 || user.QuotaLimits.Cost.Lifetime != 25 {
			t.Fatalf("user totals = own %v, profile %v, matrix %v", user.SpendingLimit, user.ProfileSpendingLimit, user.QuotaLimits.Cost.Lifetime)
		}
		if !user.Pricing.IsZero() || user.ProfilePricing.RateAt(quota.BilledModel{Name: "any"}, time.Time{}) != 0.6 {
			t.Fatalf("pricing = own %+v, profile %+v", user.Pricing, user.ProfilePricing)
		}
	}
}
