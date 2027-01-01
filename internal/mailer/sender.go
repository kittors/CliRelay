package mailer

import (
	"context"
	"crypto/x509"
	"net/http"
	"time"
)

// defaultTimeout bounds one delivery: a visitor is looking at the button.
const defaultTimeout = 20 * time.Second

// Sender delivers mail through a tenant's channel.
type Sender struct {
	// publicOnly refuses SMTP servers on private addresses. Only the operator of
	// the gateway may reach into its network; a tenant's admin may not use the
	// SMTP form to probe it.
	publicOnly     bool
	rootCAs        *x509.CertPool
	httpClient     *http.Client
	cloudflareBase string
	limit          time.Duration
}

// NewSender returns a sender. allowPrivate lets it reach SMTP servers on
// private addresses.
func NewSender(allowPrivate bool) *Sender { return &Sender{publicOnly: !allowPrivate} }

func (s *Sender) timeout() time.Duration {
	if s.limit > 0 {
		return s.limit
	}
	return defaultTimeout
}

// Send delivers one message, or returns a *SendError saying why not.
func (s *Sender) Send(ctx context.Context, settings Settings, msg Message) error {
	if !settings.Configured() {
		return &SendError{Reason: ReasonNotConfigured}
	}
	if err := msg.validate(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	var err error
	if settings.Provider == ProviderCloudflare {
		err = s.sendCloudflare(ctx, settings, msg)
	} else {
		err = s.sendSMTP(ctx, settings, msg)
	}
	if err != nil {
		return AsSendError(err)
	}
	return nil
}
