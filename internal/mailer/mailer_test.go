package mailer

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

// smtpServer is a mail server with one account. It records what it accepts.
type smtpServer struct {
	t        *testing.T
	listener net.Listener
	tls      *tls.Config
	// implicit starts with TLS; otherwise STARTTLS is offered when upgrade is set.
	implicit, upgrade bool
	// mechanisms is what AUTH offers.
	mechanisms string
	// refuse answers a command ("MAIL", "RCPT", "DATA") with a fixed reply.
	refuse map[string]string

	mail, rcpt string
	data       []byte
	authed     bool
	secured    bool
	done       chan struct{}
}

func startSMTP(t *testing.T, configure func(*smtpServer)) (*smtpServer, *x509.CertPool) {
	t.Helper()
	// httptest already has a certificate for 127.0.0.1 and example.com.
	issuer := httptest.NewUnstartedServer(nil)
	issuer.StartTLS()
	t.Cleanup(issuer.Close)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server := &smtpServer{t: t, listener: listener, tls: &tls.Config{Certificates: issuer.TLS.Certificates}, mechanisms: "PLAIN LOGIN", refuse: map[string]string{}, done: make(chan struct{})}
	configure(server)
	pool := x509.NewCertPool()
	pool.AddCert(issuer.Certificate())
	go server.serve()
	return server, pool
}

func (s *smtpServer) serve() {
	defer close(s.done)
	conn, err := s.listener.Accept()
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if s.implicit {
		conn, s.secured = tls.Server(conn, s.tls), true
	}
	reader := bufio.NewReader(conn)
	reply := func(text string) { _, _ = io.WriteString(conn, text+"\r\n") }
	line := func() string {
		text, _ := reader.ReadString('\n')
		return strings.TrimRight(text, "\r\n")
	}
	decode := func(text string) string {
		raw, _ := base64.StdEncoding.DecodeString(text)
		return string(raw)
	}
	reply("220 test ESMTP")
	for {
		command := line()
		verb, rest, _ := strings.Cut(command, " ")
		verb = strings.ToUpper(verb)
		if fixed, ok := s.refuse[verb]; ok {
			reply(fixed)
			continue
		}
		switch verb {
		case "EHLO", "HELO":
			reply("250-test")
			if s.upgrade && !s.secured {
				reply("250-STARTTLS")
			}
			reply("250 AUTH " + s.mechanisms)
		case "STARTTLS":
			reply("220 go ahead")
			conn, s.secured = tls.Server(conn, s.tls), true
			reader = bufio.NewReader(conn)
		case "AUTH":
			method, initial, _ := strings.Cut(rest, " ")
			if method == "PLAIN" {
				s.authed = decode(initial) == "\x00relay\x00s3cret"
			} else {
				reply("334 " + base64.StdEncoding.EncodeToString([]byte("Username:")))
				user := decode(line())
				reply("334 " + base64.StdEncoding.EncodeToString([]byte("Password:")))
				s.authed = user == "relay" && decode(line()) == "s3cret"
			}
			if s.authed {
				reply("235 ok")
			} else {
				reply("535 5.7.8 wrong user name or password")
			}
		case "MAIL":
			s.mail = rest
			reply("250 ok")
		case "RCPT":
			s.rcpt = rest
			reply("250 ok")
		case "DATA":
			reply("354 go on")
			for text := line(); text != "."; text = line() {
				s.data = append(s.data, text+"\r\n"...)
			}
			reply("250 queued")
		case "QUIT":
			reply("221 bye")
			return
		case "":
			return
		default:
			reply("250 ok")
		}
	}
}

func (s *smtpServer) settings() Settings {
	address := s.listener.Addr().(*net.TCPAddr)
	settings := Settings{Provider: ProviderSMTP, FromAddress: "no-reply@relay.example", FromName: "\u4e2d\u8f6c\u7ad9", SMTPHost: "127.0.0.1", SMTPPort: address.Port, SMTPSecurity: SecurityNone, SMTPUsername: "relay", SMTPPassword: "s3cret"}
	if s.implicit {
		settings.SMTPSecurity = SecurityTLS
	} else if s.upgrade {
		settings.SMTPSecurity = SecurityStartTLS
	}
	return settings
}

var sample = Message{To: "alice@example.test", Subject: "123456 \u662f\u4f60\u7684\u9a8c\u8bc1\u7801", Text: "\u9a8c\u8bc1\u7801\n\n123456\n.\n..two dots\n", HTML: "<p>\u9a8c\u8bc1\u7801 <b>123456</b></p>" + strings.Repeat("x", 300)}

func TestSMTPDelivers(t *testing.T) {
	for name, configure := range map[string]func(*smtpServer){
		"implicit TLS": func(s *smtpServer) { s.implicit = true },
		"STARTTLS":     func(s *smtpServer) { s.upgrade = true },
		"LOGIN only":   func(s *smtpServer) { s.implicit, s.mechanisms = true, "LOGIN" },
		"in the clear": func(*smtpServer) {},
	} {
		t.Run(name, func(t *testing.T) {
			server, pool := startSMTP(t, configure)
			sender := &Sender{rootCAs: pool, limit: 5 * time.Second}
			if err := sender.Send(context.Background(), server.settings(), sample); err != nil {
				t.Fatalf("Send: %v", err)
			}
			<-server.done
			if !server.authed || server.secured != (name != "in the clear") || server.mail != "FROM:<no-reply@relay.example>" || server.rcpt != "TO:<alice@example.test>" {
				t.Fatalf("envelope: authed %v, secured %v, %q, %q", server.authed, server.secured, server.mail, server.rcpt)
			}
			got, err := mail.ReadMessage(strings.NewReader(string(server.data)))
			if err != nil {
				t.Fatalf("the message does not parse: %v\n%s", err, server.data)
			}
			subject, _ := new(mime.WordDecoder).DecodeHeader(got.Header.Get("Subject"))
			from, err := got.Header.AddressList("From")
			if err != nil || subject != sample.Subject || from[0].Name != "\u4e2d\u8f6c\u7ad9" || from[0].Address != "no-reply@relay.example" {
				t.Fatalf("headers: %q, %+v, %v", subject, from, err)
			}
			_, params, _ := mime.ParseMediaType(got.Header.Get("Content-Type"))
			parts := multipart.NewReader(got.Body, params["boundary"])
			for _, want := range []string{sample.Text, sample.HTML} {
				part, err := parts.NextPart()
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, part))
				if err != nil || string(body) != want {
					t.Fatalf("part = %q, %v, want %q", body, err, want)
				}
			}
		})
	}
}

func TestSMTPFailuresSayWhy(t *testing.T) {
	for name, test := range map[string]struct {
		configure func(*smtpServer)
		change    func(*Settings)
		want      string
	}{
		"wrong password":     {func(s *smtpServer) { s.implicit = true }, func(s *Settings) { s.SMTPPassword = "nope" }, ReasonAuth},
		"sender refused":     {func(s *smtpServer) { s.implicit, s.refuse["MAIL"] = true, "550 domain not verified" }, nil, ReasonSender},
		"recipient refused":  {func(s *smtpServer) { s.implicit, s.refuse["RCPT"] = true, "550 no such user" }, nil, ReasonRecipient},
		"server busy":        {func(s *smtpServer) { s.implicit, s.refuse["RCPT"] = true, "451 try later" }, nil, ReasonTemporary},
		"content refused":    {func(s *smtpServer) { s.implicit, s.refuse["DATA"] = true, "554 spam" }, nil, ReasonRejected},
		"STARTTLS withdrawn": {func(*smtpServer) {}, func(s *Settings) { s.SMTPSecurity = SecurityStartTLS }, ReasonTLS},
		"TLS to a plain one": {func(*smtpServer) {}, func(s *Settings) { s.SMTPSecurity = SecurityTLS }, ReasonTLS},
	} {
		t.Run(name, func(t *testing.T) {
			server, pool := startSMTP(t, test.configure)
			settings := server.settings()
			if test.change != nil {
				test.change(&settings)
			}
			err := (&Sender{rootCAs: pool, limit: 5 * time.Second}).Send(context.Background(), settings, sample)
			var failure *SendError
			if !errors.As(err, &failure) || failure.Reason != test.want {
				t.Fatalf("Send = %v, want %s", err, test.want)
			}
			if strings.Contains(err.Error(), settings.SMTPPassword) {
				t.Fatalf("the password is in the error: %v", err)
			}
		})
	}
}

// A server with somebody else's certificate never gets the password.
func TestSMTPChecksTheCertificate(t *testing.T) {
	server, _ := startSMTP(t, func(s *smtpServer) { s.implicit = true })
	err := (&Sender{limit: 5 * time.Second}).Send(context.Background(), server.settings(), sample)
	if got := AsSendError(err).Reason; got != ReasonTLS || server.authed {
		t.Fatalf("Send = %v", err)
	}
}

// A tenant's admin may not use the form to reach into the gateway's network.
func TestSMTPRefusesPrivateAddresses(t *testing.T) {
	server, pool := startSMTP(t, func(s *smtpServer) { s.implicit = true })
	sender := NewSender(false)
	sender.rootCAs = pool
	if got := AsSendError(sender.Send(context.Background(), server.settings(), sample)).Reason; got != ReasonBlockedAddress {
		t.Fatalf("reason = %q, want %q", got, ReasonBlockedAddress)
	}
}

func TestSMTPGivesUpInTime(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	silent := &smtpServer{listener: listener, implicit: true}
	started := time.Now()
	err = (&Sender{limit: 200 * time.Millisecond}).Send(context.Background(), silent.settings(), sample)
	if err == nil || time.Since(started) > 3*time.Second {
		t.Fatalf("a silent server held the sender for %s: %v", time.Since(started), err)
	}
}

func TestCloudflare(t *testing.T) {
	account := strings.Repeat("a1", 16)
	settings := Settings{Provider: ProviderCloudflare, FromAddress: "no-reply@relay.example", FromName: "Relay", CloudflareAccountID: account, CloudflareAPIToken: "cf-token"}
	status, answer := http.StatusOK, `{"success":true,"errors":[],"result":{"delivered":["alice@example.test"],"permanent_bounces":[],"queued":[]}}`
	var seen map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/accounts/"+account+"/email/sending/send" || r.Header.Get("Authorization") != "Bearer cf-token" {
			t.Errorf("request to %s with %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		seen = nil
		_ = json.NewDecoder(r.Body).Decode(&seen)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(server.Close)
	sender := &Sender{cloudflareBase: server.URL}
	if err := sender.Send(context.Background(), settings, sample); err != nil {
		t.Fatalf("Send: %v", err)
	}
	from, _ := seen["from"].(map[string]any)
	if seen["to"] != sample.To || seen["subject"] != sample.Subject || seen["text"] != sample.Text || seen["html"] != sample.HTML || from["address"] != settings.FromAddress || from["name"] != "Relay" {
		t.Fatalf("payload = %+v", seen)
	}
	for _, test := range []struct {
		status int
		answer string
		want   string
	}{
		{401, `{"success":false,"errors":[{"code":10101,"message":"unauthorized"}]}`, ReasonAuth},
		{403, `{"success":false,"errors":[{"code":10000,"message":"Authentication error"}]}`, ReasonAuth},
		{403, `{"success":false,"errors":[{"code":10204,"message":"sender not configured"}]}`, ReasonSender},
		{403, `{"success":false,"errors":[{"code":10208,"message":"recipient plan restricted"}]}`, ReasonRecipientPlan},
		{429, `{"success":false,"errors":[{"code":10004,"message":"throttled"}]}`, ReasonRateLimited},
		{500, `{"success":false,"errors":[{"code":10002,"message":"internal"}]}`, ReasonTemporary},
		{200, `{"success":true,"result":{"permanent_bounces":["alice@example.test"]}}`, ReasonRecipient},
		{502, `<html>bad gateway</html>`, ReasonUnexpectedFailure},
	} {
		status, answer = test.status, test.answer
		if got := AsSendError(sender.Send(context.Background(), settings, sample)); got == nil || got.Reason != test.want {
			t.Errorf("%d %s = %v, want %s", test.status, test.answer, got, test.want)
		}
	}
}

func TestMessageRefusesInjection(t *testing.T) {
	settings := Settings{Provider: ProviderSMTP, FromAddress: "a@b.example", SMTPHost: "127.0.0.1", SMTPPort: 1, SMTPSecurity: SecurityNone}
	for _, msg := range []Message{
		{To: "alice@example.test\r\nBcc: bob@example.test", Subject: "x"},
		{To: "alice@example.test", Subject: "x\r\nBcc: bob@example.test"},
		{To: "Alice <alice@example.test>", Subject: "x"},
	} {
		if got := AsSendError(new(Sender).Send(context.Background(), settings, msg)); got == nil || got.Reason == ReasonConnect {
			t.Errorf("%+v got as far as the server: %v", msg, got)
		}
	}
}

func TestStoreKeepsSecretsAndForgetsTests(t *testing.T) {
	db, err := sql.Open("sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := InitSQLiteTable(db); err != nil {
		t.Fatal(err)
	}
	ctx, store, tenant := context.Background(), NewStore(db), uuid.NewString()
	if empty, err := store.Load(ctx, tenant); err != nil || empty.Configured() || empty.Ready() {
		t.Fatalf("a tenant without settings = %+v, %v", empty, err)
	}
	password := "s3cret"
	input := Input{Provider: ProviderSMTP, FromAddress: "no-reply@relay.example", SMTPHost: "smtp.relay.example", SMTPUsername: "relay", SMTPPassword: &password}
	saved, err := store.Save(ctx, tenant, input, "admin")
	if err != nil || saved.SMTPPort != 465 || saved.SMTPSecurity != SecurityTLS || !saved.Configured() || saved.Ready() {
		t.Fatalf("Save = %+v, %v", saved, err)
	}
	if view := saved.View(); view.SMTPPassword == "" || strings.Contains(view.SMTPPassword, "s3") {
		t.Fatalf("the view shows %q", view.SMTPPassword)
	}
	if err := store.RecordSent(ctx, tenant, saved.Version+1, true); err != nil {
		t.Fatal(err)
	}
	if loaded, _ := store.Load(ctx, tenant); loaded.Ready() {
		t.Fatal("a test of another version made these settings ready")
	}
	if err := store.RecordSent(ctx, tenant, saved.Version, true); err != nil {
		t.Fatal(err)
	}

	// The masked password comes back with the form, and the display name does not
	// undo the test.
	mask := saved.View().SMTPPassword
	input.SMTPPassword, input.FromName = &mask, "Relay"
	saved, err = store.Save(ctx, tenant, input, "admin")
	if err != nil || saved.SMTPPassword != password || !saved.Ready() {
		t.Fatalf("after renaming the sender: %+v, %v", saved, err)
	}
	input.FromAddress = "hello@relay.example"
	if saved, err = store.Save(ctx, tenant, input, "admin"); err != nil || saved.Ready() {
		t.Fatalf("after changing the sender: ready %v, %v", saved.Ready(), err)
	}
	// The stored password is not handed to another server.
	input.SMTPHost = "smtp.attacker.example"
	var field *FieldError
	if _, err = store.Save(ctx, tenant, input, "admin"); !errors.As(err, &field) || field.Field != "smtp_password" {
		t.Fatalf("another host with the old password = %v", err)
	}
	if err := store.RecordFailure(ctx, tenant, saved.Version, &SendError{Reason: ReasonAuth, Detail: "bad\x00\xff" + strings.Repeat("y", 2000)}); err != nil {
		t.Fatal(err)
	}
	if loaded, err := store.Load(ctx, tenant); err != nil || len(loaded.LastError) > maxStoredError || loaded.LastErrorAt == nil || strings.Contains(loaded.LastError, "\x00") {
		t.Fatalf("last error = %q, %v", loaded.LastError, err)
	}
	// Switching mail off keeps the setup.
	input.SMTPHost, input.Provider = "smtp.relay.example", ProviderNone
	if saved, err = store.Save(ctx, tenant, input, "admin"); err != nil || saved.Configured() || saved.SMTPPassword != password {
		t.Fatalf("switched off = %+v, %v", saved, err)
	}
}
