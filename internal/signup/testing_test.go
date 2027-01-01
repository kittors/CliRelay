package signup

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/billing"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/mailer"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	sqlapikey "github.com/router-for-me/CLIProxyAPI/v6/internal/storage/sqlstore/apikey"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/testutil/portalaccounts"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/testutil/postgrestest"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	_ "modernc.org/sqlite"
)

const testPassword = "Correct-Horse-42"

// fixture is one tenant with sign-up open and a mailbox that keeps everything.
type fixture struct {
	t      *testing.T
	db     *sql.DB
	svc    *Service
	tenant string
	slug   string

	mu   sync.Mutex
	now  time.Time
	sent []mailer.Message
	fail error
}

func (f *fixture) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fixture) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

func (f *fixture) mails() []mailer.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]mailer.Message(nil), f.sent...)
}

// eachDatabase runs the test on SQLite, and on Postgres when one is at hand.
func eachDatabase(t *testing.T, test func(t *testing.T, f *fixture)) {
	t.Run("sqlite", func(t *testing.T) {
		usage.CloseDB()
		t.Cleanup(usage.CloseDB)
		if err := usage.InitDB(filepath.Join(t.TempDir(), "usage.db"), config.RequestLogStorageConfig{}, time.UTC); err != nil {
			t.Fatal(err)
		}
		createSQLiteAccounts(t, usage.RuntimeDB())
		test(t, newFixture(t))
	})
	t.Run("postgres", func(t *testing.T) {
		dsn := strings.TrimSpace(os.Getenv("CLIRELAY_POSTGRES_TEST_DSN"))
		if dsn == "" {
			t.Skip("CLIRELAY_POSTGRES_TEST_DSN is not set")
		}
		postgrestest.LockSharedRuntimeDB(t, dsn)
		usage.CloseDB()
		t.Cleanup(usage.CloseDB)
		if err := usage.InitPostgres(config.PostgresConfig{DSN: dsn, MaxOpenConns: 12, MaxIdleConns: 2}, config.RequestLogStorageConfig{}, time.UTC); err != nil {
			t.Fatal(err)
		}
		test(t, newFixture(t))
	})
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, db: usage.RuntimeDB(), now: time.Now().UTC().Truncate(time.Second)}
	f.svc = NewService(Options{DB: f.db, Now: f.clock, Send: func(_ context.Context, _ string, _ mailer.Settings, msg mailer.Message) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.fail != nil {
			return f.fail
		}
		f.sent = append(f.sent, msg)
		return nil
	}})
	f.tenant, f.slug = f.newTenant()
	f.configure(f.tenant, Change{Enabled: ptr(true), InviteCodes: ptr(true), InitialCreditUSD: ptr(5.0)})
	return f
}

// newTenant adds a tenant whose mail channel works. Tests on the shared
// Postgres database never meet each other's rows that way.
func (f *fixture) newTenant() (id, slug string) {
	f.t.Helper()
	ctx := context.Background()
	id = uuid.NewString()
	slug = "t-" + id[:8]
	if _, err := f.db.Exec(`INSERT INTO tenants (id, slug, name, type, status, expires_at) VALUES (?, ?, ?, 'standard', 'active', ?)`, id, slug, slug, f.now.Add(24*time.Hour)); err != nil {
		f.t.Fatalf("insert tenant: %v", err)
	}
	password := "mail-password"
	saved, err := f.svc.Mail().Save(ctx, id, mailer.Input{Provider: mailer.ProviderSMTP, FromAddress: "no-reply@example.test", FromName: "Relay", SMTPHost: "smtp.example.test", SMTPUsername: "relay", SMTPPassword: &password}, "test")
	if err != nil {
		f.t.Fatalf("save mail: %v", err)
	}
	if err := f.svc.Mail().RecordSent(ctx, id, saved.Version, true); err != nil {
		f.t.Fatal(err)
	}
	return id, slug
}

func (f *fixture) configure(tenantID string, change Change) Settings {
	f.t.Helper()
	settings, err := f.svc.UpdateSettings(context.Background(), tenantID, change)
	if err != nil {
		f.t.Fatalf("UpdateSettings: %v", err)
	}
	return settings
}

func (f *fixture) profile(tenantID string, row sqlapikey.PermissionProfileRow) {
	f.t.Helper()
	if err := sqlapikey.NewTenantStore(f.db, tenantID).ReplaceAllPermissionProfiles([]sqlapikey.PermissionProfileRow{row}); err != nil {
		f.t.Fatalf("profiles: %v", err)
	}
}

var codePattern = regexp.MustCompile(`(?m)^\d{6}$`)

// lastCode reads the code out of the newest mail, like its reader would.
func (f *fixture) lastCode() string {
	f.t.Helper()
	mails := f.mails()
	if len(mails) == 0 {
		f.t.Fatal("no mail was sent")
	}
	code := codePattern.FindString(mails[len(mails)-1].Text)
	if code == "" {
		f.t.Fatalf("no code in %q", mails[len(mails)-1].Text)
	}
	return code
}

// ticket confirms an address.
func (f *fixture) ticket(tenantID, email string) string {
	f.t.Helper()
	ctx := context.Background()
	if _, err := f.svc.SendCode(ctx, tenantID, email, "en"); err != nil {
		f.t.Fatalf("SendCode(%s): %v", email, err)
	}
	ticket, _, err := f.svc.VerifyCode(ctx, tenantID, email, f.lastCode())
	if err != nil {
		f.t.Fatalf("VerifyCode(%s): %v", email, err)
	}
	return ticket
}

func (f *fixture) register(email, invite string) (Result, error) {
	f.t.Helper()
	return f.svc.Register(context.Background(), f.tenant, Request{Email: email, Ticket: f.ticket(f.tenant, email), Password: testPassword, InviteCode: invite})
}

func (f *fixture) invite(in NewInvites) Invite {
	f.t.Helper()
	out, err := f.svc.CreateInvites(context.Background(), f.tenant, in, "admin")
	if err != nil {
		f.t.Fatalf("CreateInvites: %v", err)
	}
	return out[0]
}

func (f *fixture) usedCount(id string) int {
	f.t.Helper()
	invite, err := f.svc.Invite(context.Background(), f.tenant, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return invite.UsedCount
}

func (f *fixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.db.QueryRow(query, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// credit are terms that give the new user usd on the spot.
func credit(usd float64) *Terms {
	return &Terms{Rules: []Rule{{To: Invitee, When: WhenSignup, Give: GiveCredit, GiveParams: Params{paramUSD: usd}}}}
}

func address(name string) string { return name + "-" + uuid.NewString()[:8] + "@example.test" }

func ptr[T any](value T) *T { return &value }

func dailyCost(usd float64) quota.AccessPolicy {
	var policy quota.AccessPolicy
	policy.Limits.Cost.Day = usd
	return policy
}

func createSQLiteAccounts(t *testing.T, db *sql.DB) {
	t.Helper()
	portalaccounts.CreateSQLiteTables(t, db)
	for _, init := range []func(*sql.DB) error{InitSQLiteTables, mailer.InitSQLiteTable, billing.InitSQLiteTables} {
		if err := init(db); err != nil {
			t.Fatal(err)
		}
	}
}
