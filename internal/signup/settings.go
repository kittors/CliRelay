// Package signup lets people open their own portal account: a tenant's operator
// turns it on, decides what a new account gets, and may hand out invite codes
// that add credit to it.
package signup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// SettingKey is the runtime_settings row of a tenant.
const SettingKey = "portal-registration"

// DomainMode says what the domain list of the settings means.
type DomainMode string

const (
	DomainsAny   DomainMode = "any"
	DomainsAllow DomainMode = "allow"
	DomainsDeny  DomainMode = "deny"
)

const (
	defaultDailyLimit = 100
	maxDailyLimit     = 100000
	maxDomains        = 200
	maxPlans          = 100
	// maxCreditUSD bounds what one typo can give away per account.
	maxCreditUSD = 100000
)

// Settings is how a tenant takes sign-ups. Off until somebody turns it on.
type Settings struct {
	Enabled bool `json:"enabled"`
	// EmailVerification asks for a code sent to the address before the account
	// is opened.
	EmailVerification bool `json:"email_verification"`
	// InviteCodes shows the invite code field; InviteRequired makes it mandatory.
	InviteCodes    bool `json:"invite_codes"`
	InviteRequired bool `json:"invite_required"`
	// UserInvites lets users invite with a code of their own; without it only the
	// operator's codes work. InviteTemplate says what their codes promise.
	UserInvites    bool       `json:"user_invites"`
	InviteTemplate string     `json:"invite_template"`
	DomainMode     DomainMode `json:"email_domain_mode"`
	Domains        []string   `json:"email_domains"`
	// PermissionProfileID is the template a new account is bound to.
	PermissionProfileID string `json:"permission_profile_id"`
	// InitialCreditUSD is the lifetime spending limit a new account starts with,
	// on top of what the template gives.
	InitialCreditUSD float64 `json:"initial_credit_usd"`
	// PlanIDs are the billing plans a new account may buy.
	PlanIDs []string `json:"plan_ids"`
	// DailyLimit caps how many accounts open per day; 0 means no cap.
	DailyLimit int `json:"daily_limit"`
}

// Defaults is what a tenant that never saved anything has.
func Defaults() Settings {
	return Settings{
		EmailVerification: true, DomainMode: DomainsAny, Domains: []string{},
		UserInvites: true, InviteTemplate: DefaultTemplate,
		PlanIDs: []string{}, DailyLimit: defaultDailyLimit,
	}
}

// Change is what an operator sends; a nil field keeps the stored value.
type Change struct {
	Enabled             *bool       `json:"enabled"`
	EmailVerification   *bool       `json:"email_verification"`
	InviteCodes         *bool       `json:"invite_codes"`
	InviteRequired      *bool       `json:"invite_required"`
	UserInvites         *bool       `json:"user_invites"`
	InviteTemplate      *string     `json:"invite_template"`
	DomainMode          *DomainMode `json:"email_domain_mode"`
	Domains             *[]string   `json:"email_domains"`
	PermissionProfileID *string     `json:"permission_profile_id"`
	InitialCreditUSD    *float64    `json:"initial_credit_usd"`
	PlanIDs             *[]string   `json:"plan_ids"`
	DailyLimit          *int        `json:"daily_limit"`
}

// FieldError names the value that is wrong.
type FieldError struct {
	Field  string
	Reason string
}

func (e *FieldError) Error() string { return e.Field + ": " + e.Reason }

func invalid(field, reason string) error { return &FieldError{Field: field, Reason: reason} }

// Apply returns the settings with change on top.
func (s Settings) Apply(change Change) (Settings, error) {
	next := s
	set(&next.Enabled, change.Enabled)
	set(&next.EmailVerification, change.EmailVerification)
	set(&next.InviteCodes, change.InviteCodes)
	set(&next.InviteRequired, change.InviteRequired)
	set(&next.UserInvites, change.UserInvites)
	set(&next.InviteTemplate, change.InviteTemplate)
	set(&next.DomainMode, change.DomainMode)
	set(&next.DailyLimit, change.DailyLimit)
	set(&next.InitialCreditUSD, change.InitialCreditUSD)
	if change.PermissionProfileID != nil {
		next.PermissionProfileID = strings.TrimSpace(*change.PermissionProfileID)
	}
	if change.PlanIDs != nil {
		next.PlanIDs = tidy(*change.PlanIDs)
	}
	if change.Domains != nil {
		domains := make([]string, 0, len(*change.Domains))
		for _, raw := range tidy(*change.Domains) {
			domain, ok := normalizeDomain(raw)
			if !ok {
				return Settings{}, invalid("email_domains", "invalid: "+raw)
			}
			if !slices.Contains(domains, domain) {
				domains = append(domains, domain)
			}
		}
		next.Domains = domains
	}
	switch next.DomainMode {
	case DomainsAny, DomainsAllow, DomainsDeny:
	default:
		return Settings{}, invalid("email_domain_mode", "invalid")
	}
	// An empty allow list would turn everybody away while sign-up reads as open.
	if next.DomainMode == DomainsAllow && len(next.Domains) == 0 {
		return Settings{}, invalid("email_domains", "required")
	}
	if len(next.Domains) > maxDomains {
		return Settings{}, invalid("email_domains", fmt.Sprintf("at most %d", maxDomains))
	}
	if len(next.PlanIDs) > maxPlans {
		return Settings{}, invalid("plan_ids", fmt.Sprintf("at most %d", maxPlans))
	}
	if next.DailyLimit < 0 || next.DailyLimit > maxDailyLimit {
		return Settings{}, invalid("daily_limit", fmt.Sprintf("0 to %d", maxDailyLimit))
	}
	credit, err := normalizeCredit("initial_credit_usd", next.InitialCreditUSD)
	if err != nil {
		return Settings{}, err
	}
	next.InitialCreditUSD = credit
	return next, nil
}

// InviteField reports whether the form has an invite code field.
func (s Settings) InviteField() bool { return s.InviteCodes }

// InviteNeeded reports whether an account cannot be opened without a code.
// "Required" only means something while invite codes are on at all.
func (s Settings) InviteNeeded() bool { return s.InviteCodes && s.InviteRequired }

// UsersInvite reports whether the codes of users work.
func (s Settings) UsersInvite() bool { return s.InviteCodes && s.UserInvites }

// DomainAllowed reports whether an address at domain may sign up. A listed
// domain covers its subdomains.
func (s Settings) DomainAllowed(domain string) bool {
	if s.DomainMode != DomainsAllow && s.DomainMode != DomainsDeny {
		return true
	}
	listed := slices.ContainsFunc(s.Domains, func(item string) bool {
		return domain == item || strings.HasSuffix(domain, "."+item)
	})
	return listed == (s.DomainMode == DomainsAllow)
}

func set[T any](target *T, value *T) {
	if value != nil {
		*target = *value
	}
}

func tidy(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" && !slices.Contains(out, value) {
			out = append(out, value)
		}
	}
	return out
}

// normalizeCredit rounds to cents: a fraction of a cent cannot be shown, so it
// must not be given either.
func normalizeCredit(field string, usd float64) (float64, error) {
	if math.IsNaN(usd) || math.IsInf(usd, 0) || usd < 0 || usd > maxCreditUSD {
		return 0, invalid(field, fmt.Sprintf("0 to %d", maxCreditUSD))
	}
	return math.Round(usd*100) / 100, nil
}

// ErrNotPersistent: there is no database to keep the settings in.
var ErrNotPersistent = errors.New("registration settings storage is unavailable")

// saveAttempts bounds the retries when several people save at once.
const saveAttempts = 5

// LoadSettings reads the tenant's settings from the database, never from a
// cache: turning sign-up off has to hold on every node from that moment on. An
// unreadable row counts as never saved, which is off.
func LoadSettings(ctx context.Context, tenantID string) (Settings, int64, error) {
	settings := Defaults()
	if !usage.ConfigStoreAvailable() {
		return settings, 0, nil
	}
	payload, version, ok, err := usage.LoadRuntimeSettingForTenantContext(ctx, tenantID, SettingKey)
	if err != nil || !ok {
		return settings, 0, err
	}
	if err := json.Unmarshal(payload, &settings); err != nil {
		return Defaults(), version, nil
	}
	if settings.Domains == nil {
		settings.Domains = []string{}
	}
	if settings.PlanIDs == nil {
		settings.PlanIDs = []string{}
	}
	return settings, version, nil
}

// UpdateSettings applies change on top of what is stored.
func (s *Service) UpdateSettings(ctx context.Context, tenantID string, change Change) (Settings, error) {
	if change.InviteTemplate != nil {
		row, _, err := loadRulebook(ctx, tenantID)
		if err != nil {
			return Settings{}, err
		}
		if row.pick(*change.InviteTemplate).ID != *change.InviteTemplate {
			return Settings{}, ErrTemplateNotFound
		}
	}
	return swapSetting(ctx, tenantID, SettingKey, LoadSettings, func(current Settings) (Settings, error) { return current.Apply(change) })
}
