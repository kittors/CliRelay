// Package mailer sends the mail a tenant's portal needs (sign-up codes today)
// through a channel that tenant set up itself: any SMTP server, or the REST API
// of Cloudflare Email Service for hosts that cannot open an SMTP connection.
package mailer

import (
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"
)

// Provider is how mail leaves the gateway.
type Provider string

const (
	// ProviderNone: nothing is set up yet.
	ProviderNone Provider = ""
	// ProviderSMTP speaks SMTP to any server.
	ProviderSMTP Provider = "smtp"
	// ProviderCloudflare posts to Cloudflare Email Service.
	ProviderCloudflare Provider = "cloudflare"
)

// Security is how an SMTP connection is encrypted.
type Security string

const (
	// SecurityTLS: TLS from the first byte, usually port 465.
	SecurityTLS Security = "tls"
	// SecurityStartTLS: upgraded to TLS before signing in, usually port 587.
	SecurityStartTLS Security = "starttls"
	// SecurityNone: in the clear, for a relay on the same host or network.
	SecurityNone Security = "none"
)

// maxSecretLength bounds a stored password or token.
const maxSecretLength = 4096

// Settings is one tenant's mail channel, secrets included. It never leaves the
// process as is: View is what an API may answer with.
type Settings struct {
	Provider            Provider
	FromAddress         string
	FromName            string
	SMTPHost            string
	SMTPPort            int
	SMTPSecurity        Security
	SMTPUsername        string
	SMTPPassword        string
	CloudflareAccountID string
	CloudflareAPIToken  string

	// Version counts saves, so that a test of an older version cannot vouch for
	// a newer one.
	Version int64
	// TestedAt is when a test mail last went out with these very settings. Saving
	// anything that affects delivery clears it.
	TestedAt *time.Time
	// LastError is why the latest mail could not be sent, "" once one was.
	LastError   string
	LastErrorAt *time.Time
	UpdatedAt   time.Time
}

// FieldError names the setting that is wrong, for the form to point at.
type FieldError struct {
	Field  string
	Reason string
}

func (e *FieldError) Error() string { return e.Field + ": " + e.Reason }

// Reasons of a FieldError.
const (
	ReasonRequired = "required"
	ReasonInvalid  = "invalid"
)

// Configured reports whether the settings are complete enough to try sending.
func (s Settings) Configured() bool { return s.Provider != ProviderNone && s.Validate() == nil }

// Ready reports whether mail is known to go out: complete, and a test mail was
// accepted. Opening sign-up on settings nobody tried would strand every visitor
// at the code step.
func (s Settings) Ready() bool { return s.Configured() && s.TestedAt != nil }

// Validate reports the first setting that is missing or malformed.
func (s Settings) Validate() error {
	if s.Provider != ProviderSMTP && s.Provider != ProviderCloudflare {
		return &FieldError{Field: "provider", Reason: ReasonRequired}
	}
	if s.FromAddress == "" {
		return &FieldError{Field: "from_address", Reason: ReasonRequired}
	}
	if !validAddress(s.FromAddress) {
		return &FieldError{Field: "from_address", Reason: ReasonInvalid}
	}
	if hasControl(s.FromName) || len(s.FromName) > 128 {
		return &FieldError{Field: "from_name", Reason: ReasonInvalid}
	}
	if s.Provider == ProviderCloudflare {
		return s.validateCloudflare()
	}
	return s.validateSMTP()
}

func (s Settings) validateSMTP() error {
	if s.SMTPHost == "" {
		return &FieldError{Field: "smtp_host", Reason: ReasonRequired}
	}
	if len(s.SMTPHost) > 253 || strings.ContainsAny(s.SMTPHost, " /@?#") || strings.Contains(s.SMTPHost, "://") || hasControl(s.SMTPHost) {
		return &FieldError{Field: "smtp_host", Reason: ReasonInvalid}
	}
	if s.SMTPPort < 1 || s.SMTPPort > 65535 {
		return &FieldError{Field: "smtp_port", Reason: ReasonInvalid}
	}
	switch s.SMTPSecurity {
	case SecurityTLS, SecurityStartTLS, SecurityNone:
	default:
		return &FieldError{Field: "smtp_security", Reason: ReasonInvalid}
	}
	if hasControl(s.SMTPUsername) || len(s.SMTPUsername) > 320 {
		return &FieldError{Field: "smtp_username", Reason: ReasonInvalid}
	}
	// A password without a user name would silently not be sent.
	if s.SMTPUsername == "" && s.SMTPPassword != "" {
		return &FieldError{Field: "smtp_username", Reason: ReasonRequired}
	}
	if s.SMTPUsername != "" && s.SMTPPassword == "" {
		return &FieldError{Field: "smtp_password", Reason: ReasonRequired}
	}
	if len(s.SMTPPassword) > maxSecretLength || hasControl(s.SMTPPassword) {
		return &FieldError{Field: "smtp_password", Reason: ReasonInvalid}
	}
	return nil
}

func (s Settings) validateCloudflare() error {
	if s.CloudflareAccountID == "" {
		return &FieldError{Field: "cloudflare_account_id", Reason: ReasonRequired}
	}
	// It becomes part of the request path.
	if len(s.CloudflareAccountID) != 32 || strings.Trim(strings.ToLower(s.CloudflareAccountID), "0123456789abcdef") != "" {
		return &FieldError{Field: "cloudflare_account_id", Reason: ReasonInvalid}
	}
	if s.CloudflareAPIToken == "" {
		return &FieldError{Field: "cloudflare_api_token", Reason: ReasonRequired}
	}
	if len(s.CloudflareAPIToken) > maxSecretLength || hasControl(s.CloudflareAPIToken) || strings.ContainsAny(s.CloudflareAPIToken, " \t") {
		return &FieldError{Field: "cloudflare_api_token", Reason: ReasonInvalid}
	}
	return nil
}

// validAddress accepts a bare address ("a@b.example"), never a display form.
func validAddress(address string) bool {
	if len(address) > 254 || hasControl(address) || strings.ContainsAny(address, " <>,;\"") {
		return false
	}
	parsed, err := mail.ParseAddress(address)
	return err == nil && parsed.Address == address
}

func hasControl(value string) bool {
	return strings.ContainsFunc(value, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// Input is what an operator saves. A nil secret, or the masked form the API
// showed, keeps the stored one; "" removes it.
type Input struct {
	Provider            Provider `json:"provider"`
	FromAddress         string   `json:"from_address"`
	FromName            string   `json:"from_name"`
	SMTPHost            string   `json:"smtp_host"`
	SMTPPort            int      `json:"smtp_port"`
	SMTPSecurity        Security `json:"smtp_security"`
	SMTPUsername        string   `json:"smtp_username"`
	SMTPPassword        *string  `json:"smtp_password"`
	CloudflareAccountID string   `json:"cloudflare_account_id"`
	CloudflareAPIToken  *string  `json:"cloudflare_api_token"`
}

// Apply returns current with the input on top, or why the result cannot be
// saved. Picking no provider keeps the rest, so that turning mail off does not
// throw a working setup away.
func (in Input) Apply(current Settings) (Settings, error) {
	next := current
	next.Provider = Provider(strings.TrimSpace(string(in.Provider)))
	next.FromAddress = strings.TrimSpace(in.FromAddress)
	next.FromName = strings.TrimSpace(in.FromName)
	next.SMTPHost = strings.TrimSpace(in.SMTPHost)
	next.SMTPPort = in.SMTPPort
	next.SMTPSecurity = Security(strings.TrimSpace(string(in.SMTPSecurity)))
	next.SMTPUsername = strings.TrimSpace(in.SMTPUsername)
	next.CloudflareAccountID = strings.ToLower(strings.TrimSpace(in.CloudflareAccountID))
	next.SMTPPassword = keepSecret(current.SMTPPassword, in.SMTPPassword)
	next.CloudflareAPIToken = strings.TrimSpace(keepSecret(current.CloudflareAPIToken, in.CloudflareAPIToken))
	if next.SMTPSecurity == "" {
		next.SMTPSecurity = SecurityTLS
	}
	if next.SMTPPort == 0 {
		next.SMTPPort = defaultPort(next.SMTPSecurity)
	}
	// A stored password belongs to the server it was typed for. Pointing the
	// host somewhere else must not hand it over there.
	if in.SMTPPassword == nil || isMasked(*in.SMTPPassword) {
		if current.SMTPPassword != "" && !strings.EqualFold(next.SMTPHost, current.SMTPHost) {
			next.SMTPPassword = ""
		}
	}
	if next.Provider == ProviderNone {
		return next, nil
	}
	return next, next.Validate()
}

func defaultPort(security Security) int {
	switch security {
	case SecurityStartTLS:
		return 587
	case SecurityNone:
		return 25
	default:
		return 465
	}
}

// affectsDelivery reports whether a test of a still says something about b.
// The display name does not decide whether a mail is accepted.
func affectsDelivery(a, b Settings) bool {
	if a.Provider != b.Provider || a.FromAddress != b.FromAddress {
		return true
	}
	if b.Provider == ProviderCloudflare {
		return a.CloudflareAccountID != b.CloudflareAccountID || a.CloudflareAPIToken != b.CloudflareAPIToken
	}
	return a.SMTPHost != b.SMTPHost || a.SMTPPort != b.SMTPPort || a.SMTPSecurity != b.SMTPSecurity ||
		a.SMTPUsername != b.SMTPUsername || a.SMTPPassword != b.SMTPPassword
}

// View is the settings as an API answers them: secrets masked.
type View struct {
	Provider            Provider   `json:"provider"`
	FromAddress         string     `json:"from_address"`
	FromName            string     `json:"from_name"`
	SMTPHost            string     `json:"smtp_host"`
	SMTPPort            int        `json:"smtp_port"`
	SMTPSecurity        Security   `json:"smtp_security"`
	SMTPUsername        string     `json:"smtp_username"`
	SMTPPassword        string     `json:"smtp_password"`
	CloudflareAccountID string     `json:"cloudflare_account_id"`
	CloudflareAPIToken  string     `json:"cloudflare_api_token"`
	Configured          bool       `json:"configured"`
	Ready               bool       `json:"ready"`
	TestedAt            *time.Time `json:"tested_at,omitempty"`
	LastError           string     `json:"last_error"`
	LastErrorAt         *time.Time `json:"last_error_at,omitempty"`
}

// View masks the secrets.
func (s Settings) View() View {
	view := View{
		Provider: s.Provider, FromAddress: s.FromAddress, FromName: s.FromName,
		SMTPHost: s.SMTPHost, SMTPPort: s.SMTPPort, SMTPSecurity: s.SMTPSecurity,
		SMTPUsername: s.SMTPUsername, SMTPPassword: maskSecret(s.SMTPPassword),
		CloudflareAccountID: s.CloudflareAccountID, CloudflareAPIToken: maskSecret(s.CloudflareAPIToken),
		Configured: s.Configured(), Ready: s.Ready(),
		TestedAt: s.TestedAt, LastError: s.LastError, LastErrorAt: s.LastErrorAt,
	}
	if view.SMTPSecurity == "" {
		view.SMTPSecurity = SecurityTLS
	}
	if view.SMTPPort == 0 {
		view.SMTPPort = defaultPort(view.SMTPSecurity)
	}
	return view
}

const secretMask = "********"

// maskSecret says that a secret is stored without giving any of it away.
func maskSecret(secret string) string {
	if secret == "" {
		return ""
	}
	return secretMask
}

func isMasked(value string) bool { return value == secretMask }

func keepSecret(stored string, sent *string) string {
	if sent == nil || isMasked(*sent) {
		return stored
	}
	return *sent
}

// SendError is a mail that did not go out, with a reason an operator can act on.
type SendError struct {
	// Reason is one of the Reason… send reasons below.
	Reason string
	// Detail is what the other side said, without any secret of ours.
	Detail string
	Err    error
}

func (e *SendError) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("mail not sent (%s): %s", e.Reason, e.Detail)
	}
	return fmt.Sprintf("mail not sent (%s)", e.Reason)
}

func (e *SendError) Unwrap() error { return e.Err }

// Reasons of a SendError.
const (
	ReasonNotConfigured     = "not_configured"
	ReasonConnect           = "connect_failed"
	ReasonBlockedAddress    = "address_blocked"
	ReasonTLS               = "tls_failed"
	ReasonAuth              = "auth_failed"
	ReasonSender            = "sender_rejected"
	ReasonRecipient         = "recipient_rejected"
	ReasonRecipientPlan     = "recipient_not_allowed_by_plan"
	ReasonRateLimited       = "rate_limited"
	ReasonTemporary         = "temporary_failure"
	ReasonRejected          = "rejected"
	ReasonUnexpectedFailure = "unexpected_response"
)

// AsSendError gives any error of this package a reason.
func AsSendError(err error) *SendError {
	if err == nil {
		return nil
	}
	var sendErr *SendError
	if errors.As(err, &sendErr) {
		return sendErr
	}
	return &SendError{Reason: ReasonUnexpectedFailure, Detail: err.Error(), Err: err}
}
