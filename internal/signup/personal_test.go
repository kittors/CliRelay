package signup

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/billing"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/enduser"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
)

// Accounts an administrator made have no code until they look, and then one for
// good.
func TestOlderAccountsGetTheirCodeOnFirstLook(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		ctx := context.Background()
		created, err := enduser.NewService(f.db).CreateUser(ctx, identity.Principal{PlatformAdmin: true, EffectiveTenant: identity.Tenant{ID: f.tenant}}, f.tenant, "older-"+f.slug, "Older", testPassword)
		if err != nil {
			t.Fatal(err)
		}
		user := created.User.ID
		codes := make([]string, 8)
		var wg sync.WaitGroup
		for i := range codes {
			wg.Go(func() {
				own, err := f.svc.OwnInvite(ctx, f.tenant, user)
				if err != nil {
					t.Errorf("OwnInvite: %v", err)
				}
				codes[i] = own.Code
			})
		}
		wg.Wait()
		if slices.Sort(codes); codes[0] == "" || codes[0] != codes[len(codes)-1] {
			t.Fatalf("one person has the codes %v", codes)
		}
		if n := f.count(`SELECT COUNT(*) FROM signup_invite_codes WHERE owner_id = ?`, user); n != 1 {
			t.Fatalf("%d codes for one person", n)
		}
		friend, _ := f.member("friend", codes[0])
		// That account has no total limit, so it is told that rewards do not apply.
		page, err := f.svc.InvitePage(ctx, f.tenant, user, false, Page{})
		if err != nil || page.RewardApplies || page.Total != 1 || page.People[0].Rewards[0].Status != RewardPending {
			t.Fatalf("page = %+v, %v", page, err)
		}
		f.spend(friend, 1)
		f.settle(0)
		f.expectReward(friend, 1, RewardSkipped, ReasonUnlimited)
	})
}

func TestPersonalCodeStopsWithItsOwner(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		ctx := context.Background()
		ann, code := f.member("ann", "")
		email := address("guest")
		request := Request{Email: email, Ticket: f.ticket(f.tenant, email), Password: testPassword, InviteCode: code}
		refused := func(step string, want error) {
			t.Helper()
			if _, err := f.svc.PreviewInvite(ctx, f.tenant, code); !errors.Is(err, want) {
				t.Errorf("%s: preview = %v, want %v", step, err, want)
			}
			if _, err := f.svc.Register(ctx, f.tenant, request); !errors.Is(err, want) {
				t.Errorf("%s: register = %v, want %v", step, err, want)
			}
		}
		own, err := f.svc.OwnInvite(ctx, f.tenant, ann)
		if err != nil {
			t.Fatal(err)
		}
		f.setStatus(ann, "disabled")
		refused("the inviter's account is paused", ErrInviteDisabled)
		if list, total, err := f.svc.Invites(ctx, f.tenant, InviteFilter{Kind: InvitePersonal, Status: InviteDisabled}); err != nil || total != 1 || list[0].ID != own.ID || list[0].Status != InviteDisabled {
			t.Fatalf("listed as %+v, %d, %v", list, total, err)
		}
		f.setStatus(ann, "active")
		f.configure(f.tenant, Change{UserInvites: ptr(false)})
		refused("users may not invite", ErrInviteDisabled)
		if open, err := f.svc.UsersInvite(ctx, f.tenant); err != nil || open {
			t.Fatalf("UsersInvite = %v, %v", open, err)
		}
		// The operator's codes are another matter.
		issued := f.invite(NewInvites{Terms: credit(1), MaxUses: 1})
		if _, err := f.svc.PreviewInvite(ctx, f.tenant, issued.Code); err != nil {
			t.Fatalf("an operator's code then: %v", err)
		}
		f.configure(f.tenant, Change{UserInvites: ptr(true)})
		if _, err := f.svc.UpdateInvite(ctx, f.tenant, own.ID, InvitePatch{Enabled: ptr(false)}); err != nil {
			t.Fatal(err)
		}
		refused("the operator paused this one", ErrInviteDisabled)
		if page, err := f.svc.InvitePage(ctx, f.tenant, ann, true, Page{}); err != nil || page.Enabled {
			t.Fatalf("her page then = %+v, %v", page, err)
		}
		if f.usedCount(own.ID) != 0 {
			t.Fatal("refused sign-ups counted as uses")
		}
		if _, err := f.svc.UpdateInvite(ctx, f.tenant, own.ID, InvitePatch{Enabled: ptr(true)}); err != nil {
			t.Fatal(err)
		}
		f.configure(f.tenant, Change{InviteCodes: ptr(false)})
		if _, err := f.svc.PreviewInvite(ctx, f.tenant, code); !errors.Is(err, ErrInviteInvalid) {
			t.Fatalf("with invite codes off = %v", err)
		}
		if result, err := f.svc.Register(ctx, f.tenant, request); err != nil || result.RewardUSD != 0 || len(f.rewards(result.Session.User.ID)) != 0 {
			t.Fatalf("with invite codes off: %+v, %v", result, err)
		}
	})
}

func TestPersonalCodesInTheList(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		ctx := context.Background()
		ann, _ := f.member("ann", "")
		own, err := f.svc.OwnInvite(ctx, f.tenant, ann)
		if err != nil {
			t.Fatal(err)
		}
		issued := f.invite(NewInvites{Terms: &Terms{MaxPeople: 3, Rules: []Rule{rule(Inviter, WhenSignup, nil, 1), rule(Invitee, WhenSignup, nil, 2)}}})
		// Nobody invites with it, so that is all that is left.
		if len(issued.Terms.Rules) != 1 || issued.Terms.Rules[0].To != Invitee || issued.Terms.MaxPeople != 0 || issued.Owner != nil {
			t.Fatalf("an operator's code promises %+v", issued.Terms)
		}
		for kind, want := range map[InviteKind]string{InviteIssued: issued.ID, InvitePersonal: own.ID} {
			list, total, err := f.svc.Invites(ctx, f.tenant, InviteFilter{Kind: kind})
			if err != nil || total != 1 || list[0].ID != want || (list[0].Owner != nil) != (kind == InvitePersonal) {
				t.Fatalf("%s = %+v, %d, %v", kind, list, total, err)
			}
		}
		list, _, err := f.svc.Invites(ctx, f.tenant, InviteFilter{Kind: InvitePersonal, Query: "ANN-"})
		if err != nil || len(list) != 1 || list[0].Owner.ID != ann || len(list[0].Terms.Rules) != 2 || list[0].MaxUses != 0 {
			t.Fatalf("by its owner's name = %+v, %v", list, err)
		}
		for name, patch := range map[string]InvitePatch{"terms": {Terms: credit(9)}, "uses": {MaxUses: ptr(1)}, "expiry": {NoExpiry: true}} {
			if _, err := f.svc.UpdateInvite(ctx, f.tenant, own.ID, patch); !errors.Is(err, ErrInvitePersonal) {
				t.Errorf("changing its %s = %v", name, err)
			}
		}
		if changed, err := f.svc.UpdateInvite(ctx, f.tenant, own.ID, InvitePatch{Note: ptr("partner")}); err != nil || changed.Note != "partner" || len(changed.Terms.Rules) != 2 {
			t.Fatalf("a note = %+v, %v", changed, err)
		}
		if err := f.svc.DeleteInvite(ctx, f.tenant, own.ID); !errors.Is(err, ErrInvitePersonal) {
			t.Fatalf("deleting it = %v", err)
		}
		if err := f.svc.DeleteInvite(ctx, f.tenant, "no-such-code"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("deleting nothing = %v", err)
		}
		if n, err := f.svc.BatchInvites(ctx, f.tenant, InviteDelete, []string{own.ID, issued.ID}); err != nil || n != 1 {
			t.Fatalf("deleting both = %d, %v, want the operator's only", n, err)
		}
	})
}

// A user's code opens accounts with their own tenant only.
func TestPersonalCodeOfAnotherTenant(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		ctx := context.Background()
		_, code := f.member("ann", "")
		other, slug := f.newTenant()
		f.configure(other, Change{Enabled: ptr(true), InviteCodes: ptr(true), InitialCreditUSD: ptr(1.0)})
		if _, err := f.svc.PreviewInvite(ctx, other, code); !errors.Is(err, ErrInviteInvalid) {
			t.Fatalf("preview there = %v", err)
		}
		email := address("guest")
		result, err := f.svc.Register(ctx, other, Request{Email: email, Ticket: f.ticket(other, email), Password: testPassword})
		if err != nil || result.Session.User.TenantID != other {
			t.Fatalf("signed up there = %+v, %v", result, err)
		}
		page, err := f.svc.InvitePage(ctx, other, result.Session.User.ID, true, Page{})
		if err != nil || page.TenantSlug != slug || page.Code == code {
			t.Fatalf("the page there = %+v, %v", page, err)
		}
		// Settings, templates and lists of one tenant never show in the other.
		if _, err := f.svc.SaveTemplate(ctx, f.tenant, "", "ours", *credit(1)); err != nil {
			t.Fatal(err)
		}
		if book, err := f.svc.Rulebook(ctx, other); err != nil || len(book.Templates) != len(builtinTemplates()) {
			t.Fatalf("templates there = %+v, %v", book.Templates, err)
		}
		if list, _, err := f.svc.Invites(ctx, other, InviteFilter{}); err != nil || len(list) != 1 || list[0].Code == code {
			t.Fatalf("codes there = %+v, %v", list, err)
		}
	})
}

func TestTemplates(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		ctx := context.Background()
		read := func() Rulebook {
			t.Helper()
			book, err := f.svc.Rulebook(ctx, f.tenant)
			if err != nil {
				t.Fatal(err)
			}
			return book
		}
		book := read()
		if len(book.Templates) != 5 || book.Selected != DefaultTemplate || book.Templates[0].ID != DefaultTemplate || book.Templates[0].Modified {
			t.Fatalf("out of the box = %+v", book)
		}
		for _, template := range book.Templates {
			if checked, err := f.svc.catalog.Check(template.Terms); err != nil || len(checked.Rules) != len(template.Terms.Rules) {
				t.Errorf("template %s cannot be saved as it is: %v", template.ID, err)
			}
		}
		paid := func() KindView {
			t.Helper()
			triggers := read().Triggers
			return triggers[slices.IndexFunc(triggers, func(k KindView) bool { return k.ID == WhenPaid })]
		}
		if got := paid(); got.Ready || got.Needs != NeedsPayments {
			t.Fatalf("waiting for payments nobody can make = %+v", got)
		}
		if _, err := billing.NewStore(f.db).UpsertSettings(ctx, billing.Settings{TenantID: f.tenant, Enabled: true, Provider: "xunhupay", Currency: "CNY", XunhuWeChatEnabled: true, XunhuWeChatAppID: "app", XunhuWeChatSecret: "secret", OrderExpireMinutes: 30}); err != nil {
			t.Fatal(err)
		}
		if got := paid(); !got.Ready {
			t.Fatalf("with payments set up = %+v", got)
		}

		if _, err := f.svc.SaveTemplate(ctx, f.tenant, DefaultTemplate, "", Terms{MaxPeople: 7, Rules: []Rule{rule(Inviter, WhenSignup, nil, 9)}}); err != nil {
			t.Fatal(err)
		}
		if got := read().Templates[0]; !got.Modified || !got.Builtin || got.Terms.MaxPeople != 7 || len(read().Templates) != 5 {
			t.Fatalf("a changed built-in one = %+v", got)
		}
		if err := f.svc.RemoveTemplate(ctx, f.tenant, DefaultTemplate); err != nil {
			t.Fatal(err)
		}
		if got := read().Templates[0]; got.Modified || len(got.Terms.Rules) != 2 {
			t.Fatalf("put back = %+v", got)
		}

		id, err := f.svc.SaveTemplate(ctx, f.tenant, "", " Spring ", *credit(3))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.SaveTemplate(ctx, f.tenant, id, "Summer", *credit(4)); err != nil {
			t.Fatal(err)
		}
		f.configure(f.tenant, Change{InviteTemplate: &id})
		book = read()
		if own := book.Templates[5]; len(book.Templates) != 6 || own.Name != "Summer" || own.Builtin || book.Selected != id {
			t.Fatalf("one of their own = %+v", book)
		}
		if err := f.svc.RemoveTemplate(ctx, f.tenant, id); !errors.Is(err, ErrTemplateInUse) {
			t.Fatalf("deleting the one in use = %v", err)
		}
		f.configure(f.tenant, Change{InviteTemplate: ptr("record")})
		if err := f.svc.RemoveTemplate(ctx, f.tenant, id); err != nil {
			t.Fatal(err)
		}
		if err := f.svc.RemoveTemplate(ctx, f.tenant, id); !errors.Is(err, ErrTemplateNotFound) {
			t.Fatalf("deleting it again = %v", err)
		}
		if _, err := f.svc.SaveTemplate(ctx, f.tenant, id, "Back", *credit(1)); !errors.Is(err, ErrTemplateNotFound) {
			t.Fatalf("saving what is gone = %v", err)
		}
		if _, err := f.svc.UpdateSettings(ctx, f.tenant, Change{InviteTemplate: &id}); !errors.Is(err, ErrTemplateNotFound) {
			t.Fatalf("choosing what is gone = %v", err)
		}
		var field *FieldError
		for name, terms := range map[string]Terms{
			"rules[0].to":              {Rules: []Rule{{To: "everybody", When: WhenSignup, Give: GiveCredit}}},
			"rules[0].when":            {Rules: []Rule{{To: Inviter, When: "someday", Give: GiveCredit}}},
			"rules[0].give":            {Rules: []Rule{{To: Inviter, When: WhenSignup, Give: "pony"}}},
			"rules[1].when_params.usd": {Rules: []Rule{rule(Inviter, WhenSignup, nil, 1), rule(Inviter, WhenSpend, Params{paramUSD: 0}, 1)}},
			"rules[0].give_params.usd": {Rules: []Rule{rule(Inviter, WhenSignup, nil, maxCreditUSD+1)}},
			"max_people":               {MaxPeople: -1},
			"max_usd":                  {MaxUSD: -1},
			"rules":                    {Rules: make([]Rule, maxRules+1)},
		} {
			if _, err := f.svc.SaveTemplate(ctx, f.tenant, "", "bad", terms); !errors.As(err, &field) || field.Field != name {
				t.Errorf("%s: %v", name, err)
			}
		}
		if _, err := f.svc.SaveTemplate(ctx, f.tenant, "", "  ", *credit(1)); !errors.As(err, &field) || field.Field != "name" {
			t.Errorf("a template without a name = %v", err)
		}
	})
}

func TestMaskEmail(t *testing.T) {
	for in, want := range map[string]string{"zoe@gmail.com": "z***@gmail.com", "a@b.co": "a***@b.co", "юля@пример.рф": "ю***@пример.рф", "@x.y": "***", "nothing": "***", "": "***"} {
		if got := maskEmail(in); got != want {
			t.Errorf("maskEmail(%q) = %q, want %q", in, got, want)
		}
	}
}
