package mailer

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
)

// sendSMTP delivers one message over its own connection. Sign-up mail is rare
// enough that keeping connections open would only add ways to be disconnected.
func (s *Sender) sendSMTP(ctx context.Context, settings Settings, msg Message) error {
	from := mail.Address{Name: settings.FromName, Address: settings.FromAddress}
	data, err := msg.encode(from, time.Now())
	if err != nil {
		return err
	}
	address := net.JoinHostPort(settings.SMTPHost, strconv.Itoa(settings.SMTPPort))
	dialer := &net.Dialer{Timeout: s.timeout()}
	if s.publicOnly {
		dialer.Control = util.PublicOnlyDialControl
	}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		if errors.Is(err, util.ErrBlockedPrivateAddress) {
			return &SendError{Reason: ReasonBlockedAddress, Detail: settings.SMTPHost, Err: err}
		}
		return &SendError{Reason: ReasonConnect, Detail: err.Error(), Err: err}
	}
	defer func() { _ = conn.Close() }()
	// net/smtp knows nothing of contexts: the deadline bounds every exchange,
	// and a cancelled request closes the connection under it.
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	tlsConfig := &tls.Config{ServerName: settings.SMTPHost, MinVersion: tls.VersionTLS12, RootCAs: s.rootCAs}
	if settings.SMTPSecurity == SecurityTLS {
		secure := tls.Client(conn, tlsConfig)
		if err := secure.HandshakeContext(ctx); err != nil {
			return &SendError{Reason: ReasonTLS, Detail: err.Error(), Err: err}
		}
		conn = secure
	}
	client, err := smtp.NewClient(conn, settings.SMTPHost)
	if err != nil {
		return smtpError(ReasonConnect, err)
	}
	if err := client.Hello(heloName(settings.FromAddress)); err != nil {
		return smtpError(ReasonConnect, err)
	}
	if settings.SMTPSecurity == SecurityStartTLS {
		// Never fall back to the clear: a server that stopped offering STARTTLS
		// is what somebody in the middle looks like.
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return &SendError{Reason: ReasonTLS, Detail: "the server does not offer STARTTLS"}
		}
		if err := client.StartTLS(tlsConfig); err != nil {
			return &SendError{Reason: ReasonTLS, Detail: err.Error(), Err: err}
		}
	}
	if settings.SMTPUsername != "" {
		_, offered := client.Extension("AUTH")
		if err := client.Auth(pickAuth(settings, offered)); err != nil {
			return smtpError(ReasonAuth, err)
		}
	}
	if err := client.Mail(settings.FromAddress); err != nil {
		return smtpError(ReasonSender, err)
	}
	if err := client.Rcpt(msg.To); err != nil {
		return smtpError(ReasonRecipient, err)
	}
	body, err := client.Data()
	if err != nil {
		return smtpError(ReasonRejected, err)
	}
	if _, err := body.Write(data); err != nil {
		return smtpError(ReasonRejected, err)
	}
	if err := body.Close(); err != nil {
		return smtpError(ReasonRejected, err)
	}
	// The mail is accepted; a server that hangs up on QUIT does not undo that.
	_ = client.Quit()
	return nil
}

// heloName is the sender's domain: some relays refuse Go's default "localhost".
func heloName(from string) string {
	return from[strings.LastIndex(from, "@")+1:]
}

// smtpError keeps the stage as the reason unless the server's code says more.
func smtpError(stage string, err error) error {
	reason := stage
	var reply *textproto.Error
	if errors.As(err, &reply) {
		switch {
		case reply.Code == 421 || (reply.Code >= 450 && reply.Code <= 452):
			reason = ReasonTemporary
		case reply.Code == 530 || reply.Code == 534 || reply.Code == 535:
			reason = ReasonAuth
		}
	}
	return &SendError{Reason: reason, Detail: err.Error(), Err: err}
}

// pickAuth prefers PLAIN and falls back to LOGIN, which is all some older
// servers offer.
func pickAuth(settings Settings, offered string) smtp.Auth {
	methods := strings.Fields(strings.ToUpper(offered))
	plain, login := len(methods) == 0, false
	for _, method := range methods {
		plain = plain || method == "PLAIN"
		login = login || method == "LOGIN"
	}
	if !plain && login {
		return &loginAuth{settings: settings}
	}
	return &plainAuth{settings: settings}
}

// plainAuth is smtp.PlainAuth without its refusal to work over a connection
// that is not encrypted: an operator who picked "no encryption" for a relay on
// their own network chose that, and the form says so.
type plainAuth struct{ settings Settings }

func (a *plainAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS && a.settings.SMTPSecurity != SecurityNone {
		return "", nil, errors.New("the connection is not encrypted")
	}
	return "PLAIN", []byte("\x00" + a.settings.SMTPUsername + "\x00" + a.settings.SMTPPassword), nil
}

func (a *plainAuth) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return nil, errors.New("unexpected server challenge")
	}
	return nil, nil
}

type loginAuth struct{ settings Settings }

func (a *loginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS && a.settings.SMTPSecurity != SecurityNone {
		return "", nil, errors.New("the connection is not encrypted")
	}
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(challenge []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	switch prompt := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(string(challenge)), ":")); prompt {
	case "username", "user name":
		return []byte(a.settings.SMTPUsername), nil
	case "password":
		return []byte(a.settings.SMTPPassword), nil
	default:
		return nil, fmt.Errorf("unexpected server challenge")
	}
}
