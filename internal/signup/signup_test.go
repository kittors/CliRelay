package signup

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/enduser"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/mailer"
	sqlapikey "github.com/router-for-me/CLIProxyAPI/v6/internal/storage/sqlstore/apikey"
)

func TestRegisterOpensAnAccountAndPaysTheReward(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		ctx := context.Background()
		f.configure(f.tenant, Change{PlanIDs: ptr([]string{"plan-a", "plan-b"})})
		invite := f.invite(NewInvites{Code: "welcome-2027", Terms: credit(2.5), MaxUses: 3, Note: "launch"})
		email := address("Alice")

		// Typed the way people copy a code.
		if preview, err := f.svc.PreviewInvite(ctx, f.tenant, " welcome 2027 "); err != nil || preview.RewardUSD != 2.5 || len(preview.Rules) != 1 {
			t.Fatalf("PreviewInvite = %+v, %v", preview, err)
		}
		result, err := f.register(strings.ToUpper(email), "Welcome2027")
		if err != nil {
			t.Fatalf("Register: %v", err)
		}
		if result.InitialCreditUSD != 5 || result.RewardUSD != 2.5 {
			t.Fatalf("credit = %v + %v, want 5 + 2.5", result.InitialCreditUSD, result.RewardUSD)
		}
		user := result.Session.User
		if user.Username != strings.ToLower(email) || user.SpendingLimit != 7.5 || user.MustChangePassword || user.TenantID != f.tenant {
			t.Fatalf("account = %+v", user)
		}
		signedIn, _, err := enduser.NewService(f.db).Authenticate(ctx, result.Session.AccessToken)
		if err != nil || signedIn.ID != user.ID {
			t.Fatalf("the returned session does not work: %+v, %v", signedIn, err)
		}
		keys, err := enduser.NewService(f.db).ListKeys(ctx, f.tenant, user.ID)
		if err != nil || len(keys) != 1 || !keys[0].IsDefault {
			t.Fatalf("keys = %+v, %v", keys, err)
		}
		if f.usedCount(invite.ID) != 1 {
			t.Fatalf("used_count = %d, want 1", f.usedCount(invite.ID))
		}
		if n := f.count(`SELECT COUNT(*) FROM billing_bindings WHERE tenant_id = ? AND target_id = ? AND plan_ids_json LIKE '%plan-b%'`, f.tenant, user.ID); n != 1 {
			t.Fatalf("plan bindings = %d, want 1", n)
		}
		records, total, err := f.svc.Records(ctx, f.tenant, RecordFilter{InviteCodeID: invite.ID})
		if err != nil || total != 1 || records[0].EndUserID != user.ID || len(records[0].Rewards) != 1 || records[0].Rewards[0].AmountUSD != 2.5 || records[0].Rewards[0].Status != RewardGranted || records[0].AccountStatus != "active" || !records[0].EmailVerified {
			t.Fatalf("records = %+v, %d, %v", records, total, err)
		}
		stats, err := f.svc.Stats(ctx, f.tenant)
		if err != nil || stats.Total != 1 || stats.Today != 1 || stats.WithInvite != 1 || stats.RewardUSD != 2.5 || stats.ActiveInvites != 1 {
			t.Fatalf("stats = %+v, %v", stats, err)
		}

		// The record outlives the account.
		if _, err := f.db.Exec(`DELETE FROM api_keys WHERE tenant_id = ?`, f.tenant); err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.Exec(`DELETE FROM end_users WHERE id = ?`, user.ID); err != nil {
			t.Fatal(err)
		}
		records, _, err = f.svc.Records(ctx, f.tenant, RecordFilter{Query: strings.ToLower(email)})
		if err != nil || len(records) != 1 || records[0].AccountStatus != "deleted" {
			t.Fatalf("records after deletion = %+v, %v", records, err)
		}
		// Nor does deleting it let the same mailbox cash the code in again.
		f.advance(2 * ResendAfter)
		if _, err := f.register(email, invite.Code); !errors.Is(err, ErrInviteRepeated) {
			t.Fatalf("second use by the same mailbox = %v, want ErrInviteRepeated", err)
		}
		if f.usedCount(invite.ID) != 1 {
			t.Fatal("a refused sign-up used the code up")
		}
	})
}

// The last use of a code goes to one of the people who want it at that moment,
// and the others get no account.
func TestInviteCodeIsNeverOverspent(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		const people, uses = 8, 3
		invite := f.invite(NewInvites{Terms: credit(1), MaxUses: uses})
		requests := make([]Request, people)
		for i := range requests {
			email := address("racer")
			requests[i] = Request{Email: email, Ticket: f.ticket(f.tenant, email), Password: testPassword, InviteCode: invite.Code}
		}
		errs := make([]error, people)
		var wg sync.WaitGroup
		for i, request := range requests {
			wg.Go(func() { _, errs[i] = f.svc.Register(context.Background(), f.tenant, request) })
		}
		wg.Wait()
		won := 0
		for _, err := range errs {
			switch {
			case err == nil:
				won++
			case !errors.Is(err, ErrInviteUsedUp):
				t.Errorf("a late sign-up failed with %v, want ErrInviteUsedUp", err)
			}
		}
		if won != uses || f.usedCount(invite.ID) != uses {
			t.Fatalf("%d accounts and %d uses, want %d", won, f.usedCount(invite.ID), uses)
		}
		if n := f.count(`SELECT COUNT(*) FROM end_users WHERE tenant_id = ?`, f.tenant); n != uses {
			t.Fatalf("accounts = %d, want %d: a refused sign-up left one behind", n, uses)
		}
	})
}

// One person pressing the button twice, or using two aliases of one mailbox.
func TestOneAccountPerMailbox(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		email := address("twice")
		ticket := f.ticket(f.tenant, email)
		errs := make([]error, 4)
		var wg sync.WaitGroup
		for i := range errs {
			wg.Go(func() {
				_, errs[i] = f.svc.Register(context.Background(), f.tenant, Request{Email: email, Ticket: ticket, Password: testPassword})
			})
		}
		wg.Wait()
		won := 0
		for _, err := range errs {
			if err == nil {
				won++
			} else if !errors.Is(err, ErrNotVerified) && !errors.Is(err, ErrEmailTaken) {
				t.Errorf("the repeated request failed with %v", err)
			}
		}
		if won != 1 {
			t.Fatalf("%d accounts for one mailbox", won)
		}

		// Without verification the address itself is all there is to go by.
		f.configure(f.tenant, Change{EmailVerification: ptr(false)})
		local, domain, _ := strings.Cut(email, "@")
		if _, err := f.svc.Register(context.Background(), f.tenant, Request{Email: local + "+again@" + domain, Password: testPassword}); !errors.Is(err, ErrEmailTaken) {
			t.Fatalf("an alias of a registered mailbox = %v, want ErrEmailTaken", err)
		}
		f.configure(f.tenant, Change{EmailVerification: ptr(true)})
		// With it, the page never says so before the mailbox is confirmed.
		f.advance(2 * ResendAfter)
		if _, err := f.svc.SendCode(context.Background(), f.tenant, email, "en"); err != nil {
			t.Fatalf("SendCode for a registered address = %v: that tells who is registered", err)
		}
		mails := f.mails()
		if last := mails[len(mails)-1]; codePattern.MatchString(last.Text) || !strings.Contains(last.Subject, "already have") {
			t.Fatalf("a registered address got a code: %q", last.Text)
		}
	})
}

func TestInviteCodesThatDoNotWork(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		ctx := context.Background()
		expired := f.invite(NewInvites{MaxUses: 1, ExpiresAt: ptr(f.now.Add(time.Hour))})
		disabled := f.invite(NewInvites{MaxUses: 1})
		if _, err := f.svc.UpdateInvite(ctx, f.tenant, disabled.ID, InvitePatch{Enabled: ptr(false)}); err != nil {
			t.Fatal(err)
		}
		used := f.invite(NewInvites{MaxUses: 1})
		if _, err := f.register(address("first"), used.Code); err != nil {
			t.Fatal(err)
		}
		f.advance(2 * time.Hour)
		email := address("guest")
		ticket := f.ticket(f.tenant, email)
		for _, test := range []struct {
			name, code string
			want       error
		}{
			{"unknown", "NOPE-NOPE", ErrInviteInvalid},
			{"not a code at all", "emoji \U0001F600", ErrInviteInvalid},
			{"expired", expired.Code, ErrInviteExpired},
			{"disabled", disabled.Code, ErrInviteDisabled},
			{"used up", used.Code, ErrInviteUsedUp},
		} {
			if _, err := f.svc.PreviewInvite(ctx, f.tenant, test.code); !errors.Is(err, test.want) {
				t.Errorf("%s: preview = %v, want %v", test.name, err, test.want)
			}
			if _, err := f.svc.Register(ctx, f.tenant, Request{Email: email, Ticket: ticket, Password: testPassword, InviteCode: test.code}); !errors.Is(err, test.want) {
				t.Errorf("%s: register = %v, want %v", test.name, err, test.want)
			}
		}
		// Five wrong invite codes later the confirmation still stands.
		if _, err := f.svc.Register(ctx, f.tenant, Request{Email: email, Ticket: ticket, Password: testPassword}); err != nil {
			t.Fatalf("register without a code after the failures: %v", err)
		}
		for status, want := range map[InviteStatus]string{InviteExpired: expired.ID, InviteDisabled: disabled.ID, InviteUsedUp: used.ID} {
			list, total, err := f.svc.Invites(ctx, f.tenant, InviteFilter{Status: status})
			if err != nil || total != 1 || list[0].ID != want || list[0].Status != status {
				t.Errorf("filter %s = %+v, %d, %v", status, list, total, err)
			}
		}
	})
}

func TestInviteRequired(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		f.configure(f.tenant, Change{InviteRequired: ptr(true)})
		email := address("nocode")
		request := Request{Email: email, Ticket: f.ticket(f.tenant, email), Password: testPassword}
		if _, err := f.svc.Register(context.Background(), f.tenant, request); !errors.Is(err, ErrInviteRequired) {
			t.Fatalf("without a code = %v, want ErrInviteRequired", err)
		}
		// Turning invite codes off turns the requirement off with them.
		f.configure(f.tenant, Change{InviteCodes: ptr(false)})
		if _, err := f.svc.Register(context.Background(), f.tenant, request); err != nil {
			t.Fatalf("with invite codes off: %v", err)
		}
	})
}

func TestTenantsDoNotShareCodes(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		ctx := context.Background()
		other, _ := f.newTenant()
		f.configure(other, Change{Enabled: ptr(true), InviteCodes: ptr(true), InitialCreditUSD: ptr(1.0)})
		invite := f.invite(NewInvites{Code: "SHARED", Terms: credit(3), MaxUses: 5})
		email := address("neighbour")
		ticket := f.ticket(other, email)
		if _, err := f.svc.Register(ctx, other, Request{Email: email, Ticket: ticket, Password: testPassword, InviteCode: invite.Code}); !errors.Is(err, ErrInviteInvalid) {
			t.Fatalf("another tenant's invite code = %v, want ErrInviteInvalid", err)
		}
		// A confirmation given to one tenant is none for another.
		if _, err := f.svc.Register(ctx, f.tenant, Request{Email: email, Ticket: ticket, Password: testPassword}); !errors.Is(err, ErrNotVerified) {
			t.Fatalf("another tenant's ticket = %v, want ErrNotVerified", err)
		}
		if _, err := f.svc.Invite(ctx, other, invite.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("reading it from the other tenant = %v, want ErrNotFound", err)
		}
		if _, err := f.svc.UpdateInvite(ctx, other, invite.ID, InvitePatch{Enabled: ptr(false)}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("changing it from the other tenant = %v, want ErrNotFound", err)
		}
		if n, err := f.svc.BatchInvites(ctx, other, InviteDelete, []string{invite.ID}); err != nil || n != 0 {
			t.Fatalf("deleting it from the other tenant = %d, %v", n, err)
		}
		// The same wording is free there.
		if _, err := f.svc.CreateInvites(ctx, other, NewInvites{Code: "shared", MaxUses: 1}, "admin"); err != nil {
			t.Fatalf("the same code in another tenant: %v", err)
		}
		if _, err := f.svc.CreateInvites(ctx, f.tenant, NewInvites{Code: "sha-red", MaxUses: 1}, "admin"); !errors.Is(err, ErrInviteTaken) {
			t.Fatalf("the same code in this tenant = %v, want ErrInviteTaken", err)
		}
	})
}

func TestCodeRules(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		ctx := context.Background()
		email := address("codes")
		sent, err := f.svc.SendCode(ctx, f.tenant, email, "zh-CN")
		if err != nil || sent.ResendAfter != ResendAfter || sent.ExpiresIn != CodeLifetime {
			t.Fatalf("SendCode = %+v, %v", sent, err)
		}
		if subject := f.mails()[0].Subject; !strings.Contains(subject, "验证码") {
			t.Fatalf("subject = %q, want the reader's language", subject)
		}
		code := f.lastCode()
		wrong := "000000"
		if code == wrong {
			wrong = "111111"
		}

		var wait *WaitError
		if _, err := f.svc.SendCode(ctx, f.tenant, email, "en"); !errors.As(err, &wait) || wait.Daily || wait.Wait <= 0 || wait.Wait > ResendAfter {
			t.Fatalf("a second code at once = %v", err)
		}
		if len(f.mails()) != 1 {
			t.Fatal("the refused request still sent a mail")
		}
		var miss *CodeWrongError
		if _, _, err := f.svc.VerifyCode(ctx, f.tenant, email, wrong); !errors.As(err, &miss) || miss.Remaining != maxCodeTries-1 {
			t.Fatalf("a wrong code = %v", err)
		}
		for range maxCodeTries - 2 {
			_, _, err = f.svc.VerifyCode(ctx, f.tenant, email, wrong)
		}
		if !errors.Is(err, ErrCodeWrong) {
			t.Fatalf("the fourth wrong code = %v", err)
		}
		if _, _, err := f.svc.VerifyCode(ctx, f.tenant, email, wrong); !errors.Is(err, ErrCodeExhausted) {
			t.Fatalf("the fifth wrong code = %v, want ErrCodeExhausted", err)
		}
		if _, _, err := f.svc.VerifyCode(ctx, f.tenant, email, code); !errors.Is(err, ErrCodeExhausted) {
			t.Fatalf("the right code after five wrong ones = %v, want ErrCodeExhausted", err)
		}

		// A new code starts over, and runs out on its own.
		f.advance(ResendAfter)
		if _, err := f.svc.SendCode(ctx, f.tenant, email, "en"); err != nil {
			t.Fatal(err)
		}
		f.advance(CodeLifetime)
		if _, _, err := f.svc.VerifyCode(ctx, f.tenant, email, f.lastCode()); !errors.Is(err, ErrCodeExpired) {
			t.Fatalf("a code past its time = %v, want ErrCodeExpired", err)
		}

		// A confirmation runs out as well, and is good for its own address only.
		ticket := f.ticket(f.tenant, email)
		if _, err := f.svc.Register(ctx, f.tenant, Request{Email: address("other"), Ticket: ticket, Password: testPassword}); !errors.Is(err, ErrNotVerified) {
			t.Fatalf("somebody else's ticket = %v, want ErrNotVerified", err)
		}
		f.advance(TicketLifetime)
		if _, err := f.svc.Register(ctx, f.tenant, Request{Email: email, Ticket: ticket, Password: testPassword}); !errors.Is(err, ErrNotVerified) {
			t.Fatalf("an old ticket = %v, want ErrNotVerified", err)
		}

		// Ten mails a day to one address, whoever asks for them.
		for err == nil || !errors.As(err, &wait) {
			f.advance(ResendAfter)
			if _, err = f.svc.SendCode(ctx, f.tenant, email, "en"); err != nil {
				break
			}
		}
		if !errors.As(err, &wait) || !wait.Daily || len(f.mails()) != maxWindowSends {
			t.Fatalf("after %d mails: %v, want the daily limit at %d", len(f.mails()), err, maxWindowSends)
		}
		f.advance(sendWindow)
		if _, err := f.svc.SendCode(ctx, f.tenant, email, "en"); err != nil {
			t.Fatalf("the next day: %v", err)
		}
	})
}

// Guessing side by side must not buy more guesses.
func TestCodeTriesAreCountedUnderRace(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		email := address("guess")
		if _, err := f.svc.SendCode(context.Background(), f.tenant, email, "en"); err != nil {
			t.Fatal(err)
		}
		wrong := "000000"
		if f.lastCode() == wrong {
			wrong = "111111"
		}
		var mu sync.Mutex
		compared := 0
		var wg sync.WaitGroup
		for range 20 {
			wg.Go(func() {
				_, _, err := f.svc.VerifyCode(context.Background(), f.tenant, email, wrong)
				var miss *CodeWrongError
				if errors.As(err, &miss) {
					mu.Lock()
					compared++
					mu.Unlock()
				}
			})
		}
		wg.Wait()
		if compared != maxCodeTries-1 {
			t.Fatalf("%d guesses were answered as wrong, want %d", compared, maxCodeTries-1)
		}
	})
}

// A mail that never left costs neither a wait nor one of the day's mails, and
// the operator can read why.
func TestUndeliveredCode(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		ctx := context.Background()
		email := address("undelivered")
		f.fail = &mailer.SendError{Reason: mailer.ReasonAuth, Detail: "535 bad credentials"}
		for range 3 {
			var failure *mailer.SendError
			if _, err := f.svc.SendCode(ctx, f.tenant, email, "en"); !errors.As(err, &failure) || failure.Reason != mailer.ReasonAuth {
				t.Fatalf("SendCode = %v", err)
			}
		}
		channel, err := f.svc.Mail().Load(ctx, f.tenant)
		if err != nil || !strings.Contains(channel.LastError, "535") || channel.LastErrorAt == nil {
			t.Fatalf("last error = %q, %v", channel.LastError, err)
		}
		f.fail = nil
		if _, err := f.svc.SendCode(ctx, f.tenant, email, "en"); err != nil {
			t.Fatalf("right after the failures: %v", err)
		}
		if channel, err = f.svc.Mail().Load(ctx, f.tenant); err != nil || channel.LastError != "" {
			t.Fatalf("last error after a good mail = %q, %v", channel.LastError, err)
		}
	})
}

func TestClosed(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		ctx := context.Background()
		email := address("late")
		ticket := f.ticket(f.tenant, email)
		f.configure(f.tenant, Change{Enabled: ptr(false)})
		if _, err := f.svc.SendCode(ctx, f.tenant, address("x"), "en"); !errors.Is(err, ErrClosed) {
			t.Errorf("SendCode = %v", err)
		}
		if _, _, err := f.svc.VerifyCode(ctx, f.tenant, email, "123456"); !errors.Is(err, ErrClosed) {
			t.Errorf("VerifyCode = %v", err)
		}
		if _, err := f.svc.PreviewInvite(ctx, f.tenant, "ABCD-EFGH"); !errors.Is(err, ErrClosed) {
			t.Errorf("PreviewInvite = %v", err)
		}
		// Also for somebody who was already at the last step.
		if _, err := f.svc.Register(ctx, f.tenant, Request{Email: email, Ticket: ticket, Password: testPassword}); !errors.Is(err, ErrClosed) {
			t.Errorf("Register = %v", err)
		}

		if tenant, err := f.svc.Tenant(ctx, strings.ToUpper(f.slug)); err != nil || tenant.ID != f.tenant || tenant.Name != f.slug {
			t.Errorf("Tenant = %+v, %v", tenant, err)
		}
		// The portal's plain address names nobody, not even the system tenant.
		for _, slug := range []string{"", "  ", "no-such-tenant"} {
			if _, err := f.svc.Tenant(ctx, slug); !errors.Is(err, ErrClosed) {
				t.Errorf("tenant %q = %v", slug, err)
			}
		}
		if _, err := f.db.Exec(`UPDATE tenants SET status = 'suspended' WHERE id = ?`, f.tenant); err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.Tenant(ctx, f.slug); !errors.Is(err, ErrClosed) {
			t.Errorf("a suspended tenant = %v", err)
		}
	})
}

// Switched on is not open: nobody may be stranded at the code step, and nobody
// may walk in and find an account without any limit.
func TestSwitchedOnButNotReady(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		ctx := context.Background()
		expect := func(what string, want ...Missing) Status {
			t.Helper()
			status, err := f.svc.Status(ctx, f.tenant)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(status.Missing, want) || status.Open != (len(want) == 0) {
				t.Fatalf("%s: missing = %v, open = %v, want %v", what, status.Missing, status.Open, want)
			}
			return status
		}
		expect("set up")
		f.configure(f.tenant, Change{InitialCreditUSD: ptr(0.0)})
		expect("no credit and no template", MissingLimits)
		f.configure(f.tenant, Change{PermissionProfileID: ptr("gone")})
		expect("a template that does not exist", MissingProfile)

		f.profile(f.tenant, sqlapikey.PermissionProfileRow{ID: "starter", Name: "Starter", AccessPolicy: dailyCost(0), DailySpendingLimit: 2})
		f.configure(f.tenant, Change{PermissionProfileID: ptr("starter")})
		if status := expect("a template with a daily limit"); status.RewardApplies {
			t.Fatal("a reward would become the first total limit of an account that had none")
		}
		if _, err := f.svc.CreateInvites(ctx, f.tenant, NewInvites{Terms: credit(1), MaxUses: 1}, "admin"); !errors.Is(err, ErrRewardMeaningless) {
			t.Fatalf("a rewarding code then = %v, want ErrRewardMeaningless", err)
		}
		// A code made while it still meant something gives nothing now, and takes
		// nothing away.
		f.configure(f.tenant, Change{InitialCreditUSD: ptr(1.0)})
		invite := f.invite(NewInvites{Terms: credit(9), MaxUses: 1})
		f.configure(f.tenant, Change{InitialCreditUSD: ptr(0.0)})
		result, err := f.register(address("daily"), invite.Code)
		if err != nil || result.RewardUSD != 0 || result.Session.User.SpendingLimit != 0 || result.Session.User.PermissionProfileID != "starter" {
			t.Fatalf("result = %+v, %v", result, err)
		}

		password := "another"
		if _, err := f.svc.Mail().Save(ctx, f.tenant, mailer.Input{Provider: mailer.ProviderSMTP, FromAddress: "no-reply@example.test", SMTPHost: "smtp.example.test", SMTPUsername: "relay", SMTPPassword: &password}, "test"); err != nil {
			t.Fatal(err)
		}
		expect("a mail password nobody tried", MissingMail)
		f.configure(f.tenant, Change{EmailVerification: ptr(false)})
		expect("without verification")
		if result, err := f.svc.Register(ctx, f.tenant, Request{Email: address("plain"), Password: testPassword}); err != nil {
			t.Fatalf("without verification: %v", err)
		} else if f.count(`SELECT COUNT(*) FROM end_users WHERE id = ? AND email_verified_at IS NULL`, result.Session.User.ID) != 1 {
			t.Fatal("an address nobody confirmed is stored as confirmed")
		}
		f.configure(f.tenant, Change{EmailVerification: ptr(true)})
		if _, err := f.svc.TestMail(ctx, f.tenant, "admin@example.test", "ru"); err != nil {
			t.Fatal(err)
		}
		expect("after a test mail")
	})
}

func TestDailyLimitAndDomains(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		ctx := context.Background()
		f.configure(f.tenant, Change{DailyLimit: ptr(1), DomainMode: ptr(DomainsAllow), Domains: ptr([]string{"@Example.test"})})
		if _, err := f.svc.SendCode(ctx, f.tenant, "someone@elsewhere.test", "en"); !errors.Is(err, ErrEmailDomain) {
			t.Fatalf("another domain = %v, want ErrEmailDomain", err)
		}
		if _, err := f.svc.SendCode(ctx, f.tenant, "not an address", "en"); !errors.Is(err, ErrEmailInvalid) {
			t.Fatalf("no address = %v, want ErrEmailInvalid", err)
		}
		if _, err := f.register(address("one"), ""); err != nil {
			t.Fatal(err)
		}
		email := address("two")
		ticket := f.ticket(f.tenant, email)
		if _, err := f.svc.Register(ctx, f.tenant, Request{Email: email, Ticket: ticket, Password: testPassword}); !errors.Is(err, ErrDailyLimit) {
			t.Fatalf("one too many = %v, want ErrDailyLimit", err)
		}
		if n := f.count(`SELECT COUNT(*) FROM end_users WHERE tenant_id = ?`, f.tenant); n != 1 {
			t.Fatalf("accounts = %d, want 1", n)
		}
		f.configure(f.tenant, Change{DailyLimit: ptr(0)})
		if _, err := f.svc.Register(ctx, f.tenant, Request{Email: email, Ticket: ticket, Password: "short"}); !errors.Is(err, enduser.ErrValidation) {
			t.Fatalf("a weak password = %v", err)
		}
		if _, err := f.svc.Register(ctx, f.tenant, Request{Email: email, Ticket: ticket, Password: testPassword}); err != nil {
			t.Fatalf("without a limit, with the same ticket: %v", err)
		}
	})
}

func TestInviteManagement(t *testing.T) {
	eachDatabase(t, func(t *testing.T, f *fixture) {
		ctx := context.Background()
		batch, err := f.svc.CreateInvites(ctx, f.tenant, NewInvites{Count: 25, Note: "50% off_party", Terms: credit(1.239), MaxUses: 0}, "admin")
		if err != nil || len(batch) != 25 || batch[0].Terms.Rules[0].GiveParams[paramUSD] != 1.24 || batch[0].CreatedBy != "admin" {
			t.Fatalf("batch = %d, %v", len(batch), err)
		}
		seen := map[string]bool{}
		for _, invite := range batch {
			if len(invite.Code) != 9 || invite.Code[4] != '-' || seen[invite.Code] {
				t.Fatalf("generated code %q", invite.Code)
			}
			seen[invite.Code] = true
		}
		// "%" and "_" are letters of the note, not wildcards.
		if _, total, err := f.svc.Invites(ctx, f.tenant, InviteFilter{Query: "0% OFF_"}); err != nil || total != 25 {
			t.Fatalf("search by note = %d, %v", total, err)
		}
		if _, total, err := f.svc.Invites(ctx, f.tenant, InviteFilter{Query: "0_% off"}); err != nil || total != 0 {
			t.Fatalf("a wildcard matched: %d, %v", total, err)
		}
		if list, total, err := f.svc.Invites(ctx, f.tenant, InviteFilter{Query: strings.ToLower(batch[3].Code[2:8])}); err != nil || total < 1 || !slices.ContainsFunc(list, func(i Invite) bool { return i.ID == batch[3].ID }) {
			t.Fatalf("search by part of a code = %d, %v", total, err)
		}
		if list, total, err := f.svc.Invites(ctx, f.tenant, InviteFilter{Page: Page{Limit: 10, Offset: 20}}); err != nil || total != 25 || len(list) != 5 {
			t.Fatalf("the last page = %d of %d, %v", len(list), total, err)
		}

		until := f.now.Add(time.Hour)
		changed, err := f.svc.UpdateInvite(ctx, f.tenant, batch[0].ID, InvitePatch{MaxUses: ptr(5), Terms: credit(2), ExpiresAt: &until, Note: ptr(" vip ")})
		if err != nil || changed.MaxUses != 5 || changed.Terms.Rules[0].GiveParams[paramUSD] != 2 || changed.Note != "vip" || changed.ExpiresAt == nil || !changed.ExpiresAt.Equal(until) {
			t.Fatalf("UpdateInvite = %+v, %v", changed, err)
		}
		if changed, err = f.svc.UpdateInvite(ctx, f.tenant, batch[0].ID, InvitePatch{NoExpiry: true}); err != nil || changed.ExpiresAt != nil || changed.MaxUses != 5 {
			t.Fatalf("without a date = %+v, %v", changed, err)
		}
		var field *FieldError
		for name, in := range map[string]NewInvites{
			"rules[0].give_params.usd": {Terms: credit(-1)}, "max_uses": {MaxUses: -1}, "count": {Count: maxBatch + 1},
			"code": {Code: "a!"}, "expires_at": {ExpiresAt: ptr(f.now.Add(-time.Minute))}, "note": {Note: strings.Repeat("x", maxNote+1)},
		} {
			if _, err := f.svc.CreateInvites(ctx, f.tenant, in, "admin"); !errors.As(err, &field) || field.Field != name {
				t.Errorf("%s: %v", name, err)
			}
		}
		ids := []string{batch[1].ID, batch[2].ID}
		if n, err := f.svc.BatchInvites(ctx, f.tenant, InviteDisable, ids); err != nil || n != 2 {
			t.Fatalf("disable = %d, %v", n, err)
		}
		if _, total, _ := f.svc.Invites(ctx, f.tenant, InviteFilter{Status: InviteDisabled}); total != 2 {
			t.Fatalf("disabled = %d, want 2", total)
		}
		if n, err := f.svc.BatchInvites(ctx, f.tenant, InviteDelete, ids); err != nil || n != 2 {
			t.Fatalf("delete = %d, %v", n, err)
		}
		if _, err := f.svc.Invite(ctx, f.tenant, batch[1].ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("a deleted code = %v", err)
		}
	})
}
