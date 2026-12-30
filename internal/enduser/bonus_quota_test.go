package enduser

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/billing"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	sqlapikey "github.com/router-for-me/CLIProxyAPI/v6/internal/storage/sqlstore/apikey"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

func TestAddedQuotaOutlivesTemplates(t *testing.T) {
	db := openEndUserTestDB(t)
	exerciseAddedQuota(t, db, policyTestTenant, policyTestActor(), func(name string) string { return insertPolicyTestUser(t, db, name) })
}

func requestsAndTokensProfile(id string, requests int, tokens float64) sqlapikey.PermissionProfileRow {
	return sqlapikey.PermissionProfileRow{ID: id, Name: id, TotalQuota: requests,
		AccessPolicy: quota.AccessPolicy{Limits: matrixOf(quota.MetricTokens, quota.PeriodLifetime, tokens)}}
}

// exerciseAddedQuota 走一遍「买了加油包之后，模板怎么改、换、解绑」；SQLite 与 PostgreSQL 共用。
func exerciseAddedQuota(t *testing.T, db *sql.DB, tenantID string, actor identity.Principal, newUser func(name string) string) {
	t.Helper()
	ctx := context.Background()
	svc := NewService(db)
	store := sqlapikey.NewTenantStore(db, tenantID)
	grants := billing.NewService(billing.ServiceOptions{Store: billing.NewStore(db)})
	profiles := func(list ...sqlapikey.PermissionProfileRow) {
		t.Helper()
		if _, err := store.ReplaceAllPermissionProfilesWithCaps(list, true); err != nil {
			t.Fatalf("save profiles: %v", err)
		}
	}
	patch := func(userID string, change QuotaPatch) {
		t.Helper()
		if _, err := svc.UpdateUser(ctx, actor, tenantID, userID, nil, nil, nil, nil, &change); err != nil {
			t.Fatalf("change %+v: %v", change, err)
		}
	}
	bindTo := func(userID, profileID string) { patch(userID, QuotaPatch{PermissionProfileID: &profileID}) }
	grant := func(userID string, requests, tokens int64) {
		t.Helper()
		if err := grants.GrantQuota(ctx, tenantID, billing.TargetKindEndUser, userID, billing.QuotaGrant{Requests: requests, Tokens: tokens}); err != nil {
			t.Fatalf("grant: %v", err)
		}
	}
	// 面板看到的和 Key 的天花板必须是同一个数。
	want := func(when, userID string, requests, tokens float64) {
		t.Helper()
		user, err := svc.GetUser(ctx, tenantID, userID)
		if err != nil {
			t.Fatal(err)
		}
		effective := usage.EffectiveEndUserQuotaWithProfiles(user.AccountQuota(), store.ListPermissionProfiles())
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		ceiling, err := effectiveAccountTx(ctx, tx, tenantID, userID, false)
		_ = tx.Rollback()
		if err != nil {
			t.Fatal(err)
		}
		for who, got := range map[string]quota.Matrix{"in force": effective.QuotaMatrix(), "ceiling of the keys": ceiling.Matrix} {
			if got.Requests.Lifetime != requests || got.Tokens.Lifetime != tokens {
				t.Fatalf("%s, %s: %v requests, %v tokens; want %v, %v", when, who, got.Requests.Lifetime, got.Tokens.Lifetime, requests, tokens)
			}
		}
	}

	profiles(requestsAndTokensProfile("small", 1000, 50_000), requestsAndTokensProfile("big", 9000, 90_000))
	userID := newUser("bonus-a")
	// 还没绑模板时买的，绑上模板之后也还在。
	patch(userID, QuotaPatch{QuotaLimits: cell(quota.MetricRequests, quota.PeriodLifetime, 10)})
	grant(userID, 100, 2000)
	want("before a template", userID, 110, 2000)
	bindTo(userID, "small")
	want("bound", userID, 1100, 52_000)
	grant(userID, 50, 0)
	want("bought while bound", userID, 1150, 52_000)
	profiles(requestsAndTokensProfile("small", 2000, 60_000), requestsAndTokensProfile("big", 9000, 90_000))
	want("after the template changed", userID, 2150, 62_000)
	bindTo(userID, "big")
	want("after switching templates", userID, 9150, 92_000)

	// 名下 Key 的子额度可以用到加过的那部分，模板降额时也按两份之和压低。
	name := "bonus-key"
	created, err := svc.CreateKeyWithPatch(ctx, tenantID, userID, KeyPatch{Name: &name, QuotaLimits: cell(quota.MetricRequests, quota.PeriodLifetime, 9150)})
	if err != nil {
		t.Fatalf("a key may use all of it: %v", err)
	}
	result, err := store.ReplaceAllPermissionProfilesWithCaps([]sqlapikey.PermissionProfileRow{requestsAndTokensProfile("big", 5000, 90_000)}, true)
	if err != nil || len(result.CappedCells) != 1 || result.CappedCells[0].ID != created.APIKey.ID || result.CappedCells[0].To != 5150 {
		t.Fatalf("capped cells = %+v (%v), want the key capped to 5000 + 150", result.CappedCells, err)
	}

	// 绑着模板时，管理员能单独改加过的那份。
	fewer := 20.0
	patch(userID, QuotaPatch{Bonus: &quota.BonusPatch{Requests: &fewer}})
	want("corrected by hand", userID, 5020, 92_000)

	// 解绑后保住总数；再绑回来不会加两遍。
	bindTo(userID, "")
	want("unbound", userID, 5020, 92_000)
	bindTo(userID, "big")
	want("bound again", userID, 5020, 92_000)
	bindTo(userID, "")

	// 没绑模板时直接改总数：改成多少就是多少。
	patch(userID, QuotaPatch{QuotaLimits: cell(quota.MetricRequests, quota.PeriodLifetime, 300)})
	want("set by hand", userID, 300, 92_000)
	if _, err := svc.UpdateUser(ctx, actor, tenantID, userID, nil, nil, nil, nil, &QuotaPatch{Bonus: &quota.BonusPatch{Requests: &fewer}}); !errors.Is(err, ErrValidation) {
		t.Fatalf("changing only the added part without a template: %v", err)
	}

	// 删掉模板的账号同样保住加过的。
	other := newUser("bonus-b")
	bindTo(other, "big")
	grant(other, 7, 8)
	profiles()
	want("after deleting the template", other, 5007, 90_008)
}
