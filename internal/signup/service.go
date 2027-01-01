package signup

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/enduser"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/mailer"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	log "github.com/sirupsen/logrus"
)

// SendFunc delivers one mail through a tenant's channel.
type SendFunc func(ctx context.Context, tenantID string, settings mailer.Settings, msg mailer.Message) error

// Options are what a Service works with; only DB is required.
type Options struct {
	DB *sql.DB
	// Users is the account service to share; without it the Service makes its own.
	Users *enduser.Service
	// Send replaces real delivery in tests.
	Send SendFunc
	Now  func() time.Time
	// OnAccountCreated runs after an account is committed, for this node to
	// accept its API key at once.
	OnAccountCreated func()
}

// Service opens portal accounts for the people they belong to.
type Service struct {
	db        *sql.DB
	users     *enduser.Service
	mail      *mailer.Store
	send      SendFunc
	now       func() time.Time
	onCreated func()
}

// NewService returns a service on opts.
func NewService(opts Options) *Service {
	s := &Service{
		db: opts.DB, users: opts.Users, mail: mailer.NewStore(opts.DB),
		send: opts.Send, now: opts.Now, onCreated: opts.OnAccountCreated,
	}
	if s.users == nil {
		s.users = enduser.NewService(opts.DB)
	}
	if s.send == nil {
		s.send = deliver
	}
	if s.now == nil {
		s.now = time.Now
	}
	return s
}

// deliver sends for real. Only the system tenant belongs to whoever runs the
// gateway, so only its SMTP server may sit on a private address.
func deliver(ctx context.Context, tenantID string, settings mailer.Settings, msg mailer.Message) error {
	return mailer.NewSender(tenantID == identity.SystemTenantID).Send(ctx, settings, msg)
}

func (s *Service) usable() bool { return s != nil && s.db != nil }

func (s *Service) clock() time.Time { return s.now().UTC() }

// Mail returns the store of the tenant's mail channel.
func (s *Service) Mail() *mailer.Store { return s.mail }

// Missing is what keeps sign-up closed although it is switched on.
type Missing string

const (
	// MissingMail: codes have to be sent, and no mail channel was tested yet.
	MissingMail Missing = "mail"
	// MissingProfile: the chosen template does not exist any more.
	MissingProfile Missing = "profile"
	// MissingLimits: a new account would have no limit at all.
	MissingLimits Missing = "limits"
)

// Status is where a tenant's sign-up stands.
type Status struct {
	Settings Settings
	Missing  []Missing
	// Open reports whether somebody can sign up right now.
	Open bool
	// RewardApplies reports whether new accounts have a total spending limit for
	// an invite reward to raise. Without one a reward would be their first
	// limit, and leave them with less than people who typed no code.
	RewardApplies bool
	// Mail is the tenant's channel, secrets included: never answer with it.
	Mail mailer.Settings
}

// Status reads the tenant's settings and checks that they can work.
func (s *Service) Status(ctx context.Context, tenantID string) (Status, error) {
	if !s.usable() {
		return Status{Settings: Defaults()}, nil
	}
	settings, _, err := LoadSettings(ctx, tenantID)
	if err != nil {
		return Status{}, err
	}
	return s.Assess(ctx, tenantID, settings)
}

// Assess is Status for settings that are not stored yet.
func (s *Service) Assess(ctx context.Context, tenantID string, settings Settings) (Status, error) {
	out := Status{Settings: settings}
	var err error
	if out.Mail, err = s.mail.Load(ctx, tenantID); err != nil {
		return Status{}, err
	}
	if settings.EmailVerification && !out.Mail.Ready() {
		out.Missing = append(out.Missing, MissingMail)
	}
	limits, found := quota.Matrix{}, true
	if settings.PermissionProfileID != "" {
		if limits, found, err = s.users.ProfileLimits(ctx, tenantID, settings.PermissionProfileID); err != nil {
			return Status{}, err
		}
	}
	limits.Cost.Lifetime += settings.InitialCreditUSD
	switch {
	case !found:
		out.Missing = append(out.Missing, MissingProfile)
	case limits.IsZero():
		out.Missing = append(out.Missing, MissingLimits)
	}
	out.RewardApplies = limits.Cost.Lifetime > 0
	out.Open = settings.Enabled && len(out.Missing) == 0
	return out, nil
}

// open is Status for somebody who wants to sign up.
func (s *Service) open(ctx context.Context, tenantID string) (Status, error) {
	status, err := s.Status(ctx, tenantID)
	if err != nil {
		return Status{}, err
	}
	if !status.Open {
		return Status{}, ErrClosed
	}
	return status, nil
}

// Tenant resolves the tenant a sign-up page belongs to: the one named by slug,
// or the system tenant. An unknown, suspended or expired one is simply closed.
func (s *Service) Tenant(ctx context.Context, slug string) (string, error) {
	if !s.usable() {
		return "", ErrClosed
	}
	column, value := "slug", strings.ToLower(strings.TrimSpace(slug))
	if value == "" {
		column, value = "id", identity.SystemTenantID
	}
	var id, kind, status string
	var expires sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT id, type, status, expires_at FROM tenants WHERE `+column+` = ?`, value).Scan(&id, &kind, &status, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrClosed
	}
	if err != nil {
		return "", err
	}
	if status != "active" || (kind != "system" && expires.Valid && !expires.Time.After(s.clock())) {
		return "", ErrClosed
	}
	return id, nil
}

// checkEmail normalizes an address and holds it against the domain rule.
func checkEmail(settings Settings, raw string) (Address, error) {
	address, ok := ParseEmail(raw)
	if !ok {
		return Address{}, ErrEmailInvalid
	}
	if !settings.DomainAllowed(address.Domain) {
		return Address{}, ErrEmailDomain
	}
	return address, nil
}

// TestMail sends a mail through the stored settings and remembers that they
// work. Only a mail somebody can look at tells; a connection that opens does
// not say the sender is allowed to write.
func (s *Service) TestMail(ctx context.Context, tenantID, to, locale string) (mailer.Settings, error) {
	address, ok := ParseEmail(to)
	if !ok {
		return mailer.Settings{}, ErrEmailInvalid
	}
	settings, err := s.mail.Load(ctx, tenantID)
	if err != nil {
		return mailer.Settings{}, err
	}
	if err := s.send(ctx, tenantID, settings, testMail(address.Email, settings.FromName, locale)); err != nil {
		s.recordFailure(ctx, tenantID, settings, err)
		return mailer.Settings{}, mailer.AsSendError(err)
	}
	if err := s.mail.RecordSent(ctx, tenantID, settings.Version, true); err != nil {
		return mailer.Settings{}, err
	}
	return s.mail.Load(ctx, tenantID)
}

func (s *Service) recordFailure(ctx context.Context, tenantID string, settings mailer.Settings, cause error) {
	log.WithFields(log.Fields{"tenant": tenantID, "provider": settings.Provider}).Warnf("sign-up mail: %v", cause)
	// The visitor may already have left; the operator still has to find it.
	if err := s.mail.RecordFailure(context.WithoutCancel(ctx), tenantID, settings.Version, cause); err != nil {
		log.Warnf("sign-up mail: could not store why it failed: %v", err)
	}
}
