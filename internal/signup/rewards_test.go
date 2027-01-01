package signup

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	sqlapikey "github.com/router-for-me/CLIProxyAPI/v6/internal/storage/sqlstore/apikey"
)

// rule gives usd to somebody at a moment; params are the moment's.
func rule(to Party, when string, params Params, usd float64) Rule {
	return Rule{To: to, When: when, WhenParams: params, Give: GiveCredit, GiveParams: Params{paramUSD: usd}}
}

// offer makes terms what users' own codes promise from now on.
func (f *fixture) offer(terms Terms) {
	f.t.Helper()
	id, err := f.svc.SaveTemplate(context.Background(), f.tenant, "", "test", terms)
	if err != nil {
		f.t.Fatalf("SaveTemplate: %v", err)
	}
	f.configure(f.tenant, Change{InviteTemplate: &id})
}

// member signs somebody up and returns their account and their own code.
func (f *fixture) member(name, invite string) (userID, code string) {
	f.t.Helper()
	result, err := f.register(address(name), invite)
	if err != nil {
		f.t.Fatalf("register %s: %v", name, err)
	}
	return result.Session.User.ID, f.ownCode(result.Session.User.ID)
}

func (f *fixture) ownCode(userID string) string {
	f.t.Helper()
	own, err := f.svc.OwnInvite(context.Background(), f.tenant, userID)
	if err != nil {
		f.t.Fatalf("OwnInvite: %v", err)
	}
	return own.Code
}

func (f *fixture) limit(userID string) float64 {
	f.t.Helper()
	var usd float64
	if err := f.db.QueryRow(`SELECT spending_limit FROM end_users WHERE id = ?`, userID).Scan(&usd); err != nil {
		f.t.Fatal(err)
	}
	return usd
}

func (f *fixture) setStatus(userID, status string) {
	f.t.Helper()
	if _, err := f.db.Exec(`UPDATE end_users SET status = ? WHERE id = ?`, status, userID); err != nil {
		f.t.Fatal(err)
	}
}

// spend books usage the way the request log does, as one more day of it.
func (f *fixture) spend(userID string, usd float64) {
	f.t.Helper()
	if _, err := f.db.Exec(`INSERT INTO usage_rollup_buckets (tenant_id, bucket_kind, bucket_start, end_user_id, model, cost_total, request_count, total_tokens, updated_at)
		VALUES (?, 'lifetime', '1970-01-01', ?, ?, ?, 1, 1, ?)`, f.tenant, userID, "model-"+uuid.NewString()[:8], usd, f.now); err != nil {
		f.t.Fatal(err)
	}
}

// pay books an order that was paid; cents 0 is one an administrator gave away.
func (f *fixture) pay(userID string, cents int) {
	f.t.Helper()
	id := uuid.NewString()
	if _, err := f.db.Exec(`INSERT INTO billing_orders (id, order_no, tenant_id, target_kind, target_id, end_user_id, amount_cents, status, expires_at, paid_at, created_at, updated_at)
		VALUES (?, ?, ?, 'end_user', ?, ?, ?, 'fulfilled', ?, ?, ?, ?)`, id, id, f.tenant, userID, userID, cents, f.now, f.now, f.now, f.now); err != nil {
		f.t.Fatal(err)
	}
}

// settle runs a round and wants it to give that many. Tenants of other tests on
// the shared database have their own rewards, all settled or never due.
func (f *fixture) settle(want int) {
	f.t.Helper()
	got, err := f.svc.SettleDue(context.Background())
	if err != nil || got != want {
		f.t.Fatalf("SettleDue = %d, %v, want %d", got, err, want)
	}
}

// rewards reads what the sign-up of a user promised, in the order of the rules.
func (f *fixture) rewards(inviteeID string) []RewardView {
	f.t.Helper()
	records, _, err := f.svc.Records(context.Background(), f.tenant, RecordFilter{})
	if err != nil {
		f.t.Fatal(err)
	}
	for _, record := range records {
		if record.EndUserID == inviteeID {
			return record.Rewards
		}
	}
	f.t.Fatalf("no record of %s", inviteeID)
	return nil
}

func (f *fixture) expectReward(inviteeID string, at int, status RewardStatus, reason RewardReason) RewardView {
	f.t.Helper()
	got := f.rewards(inviteeID)[at]
	if got.Status != status || got.Reason != reason {
		f.t.Fatalf("reward %d = %s %q, want %s %q", at, got.Status, got.Reason, status, reason)
	}
	return got
}

// Every moment pays once, when it comes, and not before.
func TestRewardsComeAtTheirMoment(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		ctx := context.Background()
		f.offer(Terms{Rules: []Rule{
			rule(Invitee, WhenSignup, nil, 2), rule(Inviter, WhenSignup, nil, 1),
			rule(Inviter, WhenSpend, Params{paramUSD: 1}, 4), rule(Inviter, WhenPaid, nil, 8),
			rule(Invitee, WhenSpend, Params{paramUSD: 3}, 16),
		}})
		ann, code := f.member("ann", "")
		preview, err := f.svc.PreviewInvite(ctx, f.tenant, code)
		if err != nil || preview.RewardUSD != 2 || len(preview.Rules) != 2 {
			t.Fatalf("the form says %+v, %v", preview, err)
		}
		result, err := f.register(address("bob"), code)
		if err != nil || result.RewardUSD != 2 || result.InitialCreditUSD != 5 || result.Session.User.SpendingLimit != 7 {
			t.Fatalf("bob = %+v, %v", result, err)
		}
		bob := result.Session.User.ID
		if f.limit(ann) != 6 {
			t.Fatalf("ann has %v right after the sign-up, want 5 + 1", f.limit(ann))
		}
		f.settle(0)
		f.spend(bob, 0.6)
		f.settle(0)
		if got := f.expectReward(bob, 2, RewardPending, ReasonNone); got.Progress == nil || got.Progress.Have != 0.6 || got.Progress.Need != 1 || got.SettledAt != nil {
			t.Fatalf("on the way = %+v", got)
		}
		f.spend(bob, 0.4)
		f.settle(1)
		if got := f.expectReward(bob, 2, RewardGranted, ReasonNone); got.Progress != nil || got.SettledAt == nil || got.AmountUSD != 4 {
			t.Fatalf("there = %+v", got)
		}
		f.pay(bob, 0)
		f.settle(0)
		f.pay(bob, 990)
		f.pay(bob, 990)
		f.spend(bob, 50)
		f.settle(2)
		f.settle(0)
		if f.limit(ann) != 18 || f.limit(bob) != 23 {
			t.Fatalf("ann %v and bob %v, want 18 and 23", f.limit(ann), f.limit(bob))
		}
		page, err := f.svc.InvitePage(ctx, f.tenant, ann, true, Page{})
		if err != nil || page.Code != code || !page.Enabled || page.TenantSlug != f.slug || page.Total != 1 || page.Summary != (InviteSummary{People: 1, EarnedUSD: 13}) {
			t.Fatalf("ann's page = %+v, %v", page, err)
		}
		// Her friend's own rewards are none of her business, nor is the address.
		if person := page.People[0]; person.Email != "b***@example.test" || len(person.Rewards) != 3 {
			t.Fatalf("ann sees %+v", person)
		}
		stats, err := f.svc.Stats(ctx, f.tenant)
		if err != nil || stats.RewardUSD != 31 || stats.CreditUSD != 10 || stats.ActiveInvites != 0 {
			t.Fatalf("stats = %+v, %v", stats, err)
		}
	})
}

// However many rounds run at once, and two nodes may both think they lead for a
// moment, a reward is given once.
func TestRewardIsGivenOnceUnderRace(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		f.offer(Terms{Rules: []Rule{rule(Inviter, WhenSpend, Params{paramUSD: 1}, 5)}})
		ann, code := f.member("ann", "")
		for range 4 {
			friend, _ := f.member("friend", code)
			f.spend(friend, 2)
		}
		var wg sync.WaitGroup
		given := make([]int, 6)
		for i := range given {
			wg.Go(func() {
				var err error
				if given[i], err = f.svc.SettleDue(context.Background()); err != nil {
					t.Errorf("SettleDue: %v", err)
				}
			})
		}
		wg.Wait()
		total := 0
		for _, n := range given {
			total += n
		}
		if total != 4 || f.limit(ann) != 25 {
			t.Fatalf("%d rewards and a limit of %v, want 4 and 25", total, f.limit(ann))
		}
	})
}

// The caps hold for people who sign up at the same moment as well.
func TestRewardCaps(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		rush := func(terms Terms, want int, reason RewardReason) {
			t.Helper()
			const people = 6
			f.offer(terms)
			ann, code := f.member("ann", "")
			requests := make([]Request, people)
			for i := range requests {
				email := address("rush")
				requests[i] = Request{Email: email, Ticket: f.ticket(f.tenant, email), Password: testPassword, InviteCode: code}
			}
			users := make([]string, people)
			var wg sync.WaitGroup
			for i, request := range requests {
				wg.Go(func() {
					result, err := f.svc.Register(context.Background(), f.tenant, request)
					if err != nil {
						t.Errorf("register: %v", err)
						return
					}
					users[i] = result.Session.User.ID
				})
			}
			wg.Wait()
			granted := 0
			for _, user := range users {
				switch got := f.rewards(user)[0]; {
				case got.Status == RewardGranted:
					granted++
				case got.Status != RewardSkipped || got.Reason != reason:
					t.Errorf("over the cap = %s %q, want skipped %q", got.Status, got.Reason, reason)
				}
			}
			if granted != want || f.limit(ann) != 5+2*float64(want) {
				t.Fatalf("%d rewards and a limit of %v, want %d", granted, f.limit(ann), want)
			}
		}
		rush(Terms{Rules: []Rule{rule(Inviter, WhenSignup, nil, 2)}, MaxPeople: 2}, 2, ReasonCapPeople)
		rush(Terms{Rules: []Rule{rule(Inviter, WhenSignup, nil, 2)}, MaxUSD: 7}, 3, ReasonCapUSD)
	})
}

// Two rewards for the same friend count as one person.
func TestPeopleCapCountsFriendsNotRewards(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		f.offer(Terms{MaxPeople: 1, Rules: []Rule{rule(Inviter, WhenSignup, nil, 1), rule(Inviter, WhenSpend, Params{paramUSD: 1}, 2)}})
		ann, code := f.member("ann", "")
		first, _ := f.member("first", code)
		second, _ := f.member("second", code)
		f.expectReward(second, 0, RewardSkipped, ReasonCapPeople)
		f.spend(first, 1)
		f.spend(second, 1)
		f.settle(1)
		f.expectReward(first, 1, RewardGranted, ReasonNone)
		f.expectReward(second, 1, RewardSkipped, ReasonCapPeople)
		if f.limit(ann) != 8 {
			t.Fatalf("ann has %v, want 5 + 1 + 2", f.limit(ann))
		}
	})
}

// What somebody signed up under holds, whatever the operator changes later.
func TestRewardsKeepTheTermsOfTheDay(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		ctx := context.Background()
		f.offer(Terms{Rules: []Rule{rule(Inviter, WhenSpend, Params{paramUSD: 1}, 5)}})
		ann, code := f.member("ann", "")
		early, _ := f.member("early", code)
		f.offer(Terms{Rules: []Rule{rule(Inviter, WhenSpend, Params{paramUSD: 100}, 50)}})
		late, _ := f.member("late", code)
		// Nobody can invite any more, and what was promised is still given.
		f.configure(f.tenant, Change{InviteCodes: ptr(false), Enabled: ptr(false)})
		f.spend(early, 1)
		f.spend(late, 1)
		f.settle(1)
		f.expectReward(early, 0, RewardGranted, ReasonNone)
		f.expectReward(late, 0, RewardPending, ReasonNone)
		if f.limit(ann) != 10 {
			t.Fatalf("ann has %v, want 5 + 5", f.limit(ann))
		}
		if _, err := f.svc.InvitePage(ctx, f.tenant, ann, true, Page{}); !errors.Is(err, ErrInvitesClosed) {
			t.Fatalf("her page while invites are off = %v", err)
		}
	})
}

// An account without a total limit can spend without end. A reward must not
// turn it into one that stops after a few dollars.
func TestRewardLeavesUnlimitedAccountsAlone(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		f.offer(Terms{Rules: []Rule{rule(Inviter, WhenSignup, nil, 5), rule(Inviter, WhenSpend, Params{paramUSD: 1}, 5), rule(Invitee, WhenSignup, nil, 3)}})
		ann, code := f.member("ann", "")
		if _, err := f.db.Exec(`UPDATE end_users SET spending_limit = 0 WHERE id = ?`, ann); err != nil {
			t.Fatal(err)
		}
		bob, _ := f.member("bob", code)
		f.spend(bob, 1)
		f.settle(0)
		f.expectReward(bob, 0, RewardSkipped, ReasonUnlimited)
		f.expectReward(bob, 1, RewardSkipped, ReasonUnlimited)
		f.expectReward(bob, 2, RewardGranted, ReasonNone)
		if f.limit(ann) != 0 {
			t.Fatalf("ann was given a limit of %v", f.limit(ann))
		}
		// A new account whose template sets no total limit: nothing is promised.
		f.profile(f.tenant, sqlapikey.PermissionProfileRow{ID: "daily", Name: "Daily", AccessPolicy: dailyCost(0), DailySpendingLimit: 2})
		f.configure(f.tenant, Change{PermissionProfileID: ptr("daily"), InitialCreditUSD: ptr(0.0)})
		preview, err := f.svc.PreviewInvite(context.Background(), f.tenant, code)
		if err != nil || preview.RewardUSD != 0 || len(preview.Rules) != 0 {
			t.Fatalf("the form promises %+v, %v", preview, err)
		}
		cid, _ := f.member("cid", code)
		f.expectReward(cid, 2, RewardSkipped, ReasonUnlimited)
	})
}

// A template's share counts as a total limit too, and the reward goes on top.
func TestRewardRaisesATemplateAccount(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		f.offer(Terms{Rules: []Rule{rule(Inviter, WhenSignup, nil, 5)}})
		policy := quota.AccessPolicy{}
		policy.Limits.Cost.Lifetime = 20
		f.profile(f.tenant, sqlapikey.PermissionProfileRow{ID: "starter", Name: "Starter", AccessPolicy: policy})
		f.configure(f.tenant, Change{PermissionProfileID: ptr("starter"), InitialCreditUSD: ptr(0.0)})
		ann, code := f.member("ann", "")
		bob, _ := f.member("bob", code)
		f.expectReward(bob, 0, RewardGranted, ReasonNone)
		if f.limit(ann) != 5 {
			t.Fatalf("ann's own share is %v, want 5 on top of the template's 20", f.limit(ann))
		}
	})
}

func TestRewardsWaitForPausedAccounts(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		f.offer(Terms{Rules: []Rule{rule(Inviter, WhenSpend, Params{paramUSD: 1}, 5)}})
		ann, code := f.member("ann", "")
		bob, _ := f.member("bob", code)
		f.spend(bob, 1)
		f.setStatus(ann, "disabled")
		f.settle(0)
		f.expectReward(bob, 0, RewardPending, ReasonRecipientDisabled)
		f.setStatus(ann, "active")
		f.setStatus(bob, "disabled")
		f.settle(0)
		f.expectReward(bob, 0, RewardPending, ReasonInviteeDisabled)
		f.setStatus(bob, "active")
		f.settle(1)
		if f.limit(ann) != 10 {
			t.Fatalf("ann has %v, want 10", f.limit(ann))
		}

		remove := func(userID string) {
			t.Helper()
			for _, statement := range []string{`DELETE FROM api_keys WHERE end_user_id = ?`, `DELETE FROM end_users WHERE id = ?`} {
				if _, err := f.db.Exec(statement, userID); err != nil {
					t.Fatal(err)
				}
			}
		}
		// Gone before they got there: the moment cannot come any more.
		gone, _ := f.member("gone", code)
		remove(gone)
		f.settle(0)
		f.expectReward(gone, 0, RewardCancelled, ReasonInviteeDeleted)
		// Gone after they got there: the inviter earned it.
		done, _ := f.member("done", code)
		f.spend(done, 3)
		remove(done)
		f.settle(1)
		last, _ := f.member("last", code)
		f.spend(last, 3)
		remove(ann)
		f.settle(0)
		f.expectReward(last, 0, RewardCancelled, ReasonRecipientDeleted)
	})
}

// A new kind is one entry in the catalog: the form is told about it, a template
// can use it and it is settled like the others.
func TestCatalogTakesANewKind(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		ctx := context.Background()
		logins := map[string]float64{}
		cheered := map[string]float64{}
		catalog := StandardCatalog(f.db)
		catalog.Triggers = append(catalog.Triggers, Trigger{
			ID: "logins", Fields: []Field{{Name: "times", Kind: FieldCount, Min: 1, Max: 100, Default: 3}},
			Progress: func(context.Context, string, []string) (map[string]float64, error) { return logins, nil },
			Target:   func(p Params) float64 { return p["times"] },
		})
		catalog.Rewards = append(catalog.Rewards, Reward{
			ID: "cheers", Fields: []Field{{Name: "count", Kind: FieldCount, Min: 1, Max: 9, Default: 1}},
			Grant: func(_ context.Context, _ *sql.Tx, _, userID string, p Params, _ time.Time) (bool, error) {
				cheered[userID] += p["count"]
				return true, nil
			},
		})
		f.svc.catalog = catalog

		book, err := f.svc.Rulebook(ctx, f.tenant)
		if err != nil || len(book.Triggers) != 4 || book.Triggers[3].ID != "logins" || book.Triggers[3].Fields[0].Default != 3 || book.Rewards[1].ID != "cheers" {
			t.Fatalf("the form is told %+v, %v", book, err)
		}
		var field *FieldError
		half := Terms{Rules: []Rule{{To: Inviter, When: "logins", WhenParams: Params{"times": 1.5}, Give: "cheers"}}}
		if _, err := f.svc.SaveTemplate(ctx, f.tenant, "", "half", half); !errors.As(err, &field) || field.Field != "rules[0].when_params.times" {
			t.Fatalf("one and a half logins = %v", err)
		}
		// A cap on money does not stop what is not money.
		f.offer(Terms{MaxUSD: 1, Rules: []Rule{{To: Inviter, When: "logins", Give: "cheers", GiveParams: Params{"count": 2}}}})
		ann, code := f.member("ann", "")
		bob, _ := f.member("bob", code)
		logins[bob] = 2
		f.settle(0)
		if got := f.expectReward(bob, 0, RewardPending, ReasonNone); got.Progress == nil || got.Progress.Have != 2 || got.Progress.Need != 3 || got.AmountUSD != 0 {
			t.Fatalf("on the way = %+v", got)
		}
		logins[bob] = 3
		f.settle(1)
		f.settle(0)
		if cheered[ann] != 2 {
			t.Fatalf("ann was cheered %v times, want 2", cheered[ann])
		}
		// A version that does not know the kind leaves it for one that does.
		cid, _ := f.member("cid", code)
		logins[cid] = 3
		f.svc.catalog = StandardCatalog(f.db)
		f.settle(0)
		f.expectReward(cid, 0, RewardPending, ReasonNone)
		f.svc.catalog = catalog
		f.settle(1)
	})
}
