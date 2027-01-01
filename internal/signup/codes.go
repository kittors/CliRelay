package signup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/mailer"
	log "github.com/sirupsen/logrus"
	"golang.org/x/crypto/bcrypt"
)

const (
	codeDigits = 6
	// CodeLifetime is how long a code can be typed.
	CodeLifetime = 10 * time.Minute
	// ResendAfter is the pause between two codes to one address.
	ResendAfter = time.Minute
	// maxCodeTries is how often one code may be got wrong: five guesses at a
	// million, and then it takes a new mail.
	maxCodeTries = 5
	// sendWindow and maxWindowSends cap the mail one address gets, whoever asks.
	sendWindow     = 24 * time.Hour
	maxWindowSends = 10
	// TicketLifetime is how long a confirmed address has to finish the form.
	TicketLifetime = 30 * time.Minute
)

// CodeSent says when another code may be asked for and how long this one works.
type CodeSent struct {
	ResendAfter time.Duration
	ExpiresIn   time.Duration
}

// CodeWrongError is ErrCodeWrong with the tries that are left.
type CodeWrongError struct{ Remaining int }

func (e *CodeWrongError) Error() string        { return ErrCodeWrong.Error() }
func (e *CodeWrongError) Is(target error) bool { return target == ErrCodeWrong }

// SendCode mails a code to an address that wants an account.
//
// Whether the address has an account already is answered in the mail, not here:
// the page would otherwise tell anyone who is registered. The row, the delay and
// the answer are the same; only the text of the mail differs.
func (s *Service) SendCode(ctx context.Context, tenantID, email, locale string) (CodeSent, error) {
	status, err := s.open(ctx, tenantID)
	if err != nil {
		return CodeSent{}, err
	}
	if !status.Settings.EmailVerification {
		return CodeSent{}, ErrClosed
	}
	address, err := checkEmail(status.Settings, email)
	if err != nil {
		return CodeSent{}, err
	}
	taken, err := s.users.EmailRegistered(ctx, address.Email, address.Key)
	if err != nil {
		return CodeSent{}, err
	}
	code, err := randomDigits(codeDigits)
	if err != nil {
		return CodeSent{}, err
	}
	hash, err := bcrypt.GenerateFromPassword(codeSubject(tenantID, address.Email, code), bcrypt.DefaultCost)
	if err != nil {
		return CodeSent{}, err
	}
	now := s.clock()
	if err := s.reserveCode(ctx, tenantID, address, string(hash), now); err != nil {
		return CodeSent{}, err
	}
	msg := codeMail(address.Email, status.Mail.FromName, locale, code)
	if taken {
		msg = takenMail(address.Email, status.Mail.FromName, locale)
	}
	if err := s.send(ctx, tenantID, status.Mail, msg); err != nil {
		s.recordFailure(ctx, tenantID, status.Mail, err)
		s.releaseCode(ctx, tenantID, address, string(hash), now)
		return CodeSent{}, mailer.AsSendError(err)
	}
	if err := s.mail.RecordSent(ctx, tenantID, status.Mail.Version, false); err != nil {
		log.Warnf("sign-up mail: could not clear the last error: %v", err)
	}
	return CodeSent{ResendAfter: ResendAfter, ExpiresIn: CodeLifetime}, nil
}

// reserveCode stores the new code unless the address has to wait. One statement
// decides and writes: two requests at the same moment send one mail.
func (s *Service) reserveCode(ctx context.Context, tenantID string, address Address, hash string, now time.Time) error {
	// Forgotten sign-ups: nothing reads them after this long.
	if _, err := s.db.ExecContext(ctx, `DELETE FROM signup_email_codes WHERE tenant_id = ? AND sent_at < ?`, tenantID, now.Add(-2*sendWindow)); err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO signup_email_codes (tenant_id, email_key, email, code_hash, attempts, sent_at, expires_at, window_started_at, window_sends, ticket_hash, ticket_expires_at)
		VALUES (?, ?, ?, ?, 0, ?, ?, ?, 1, '', NULL)
		ON CONFLICT (tenant_id, email_key) DO UPDATE SET
			email = EXCLUDED.email, code_hash = EXCLUDED.code_hash, attempts = 0,
			sent_at = EXCLUDED.sent_at, expires_at = EXCLUDED.expires_at,
			window_started_at = CASE WHEN signup_email_codes.window_started_at <= ? THEN EXCLUDED.window_started_at ELSE signup_email_codes.window_started_at END,
			window_sends = CASE WHEN signup_email_codes.window_started_at <= ? THEN 1 ELSE signup_email_codes.window_sends + 1 END,
			ticket_hash = '', ticket_expires_at = NULL
		WHERE signup_email_codes.sent_at <= ?
			AND (signup_email_codes.window_started_at <= ? OR signup_email_codes.window_sends < ?)
	`, tenantID, address.Key, address.Email, hash, now, now.Add(CodeLifetime), now,
		now.Add(-sendWindow), now.Add(-sendWindow), now.Add(-ResendAfter), now.Add(-sendWindow), maxWindowSends)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n > 0 {
		return nil
	}
	var sentAt, windowStart time.Time
	var sends int
	if err := s.db.QueryRowContext(ctx, `SELECT sent_at, window_started_at, window_sends FROM signup_email_codes WHERE tenant_id = ? AND email_key = ?`,
		tenantID, address.Key).Scan(&sentAt, &windowStart, &sends); err != nil {
		return err
	}
	if sends >= maxWindowSends && windowStart.After(now.Add(-sendWindow)) {
		return &WaitError{Wait: windowStart.Add(sendWindow).Sub(now), Daily: true}
	}
	return &WaitError{Wait: max(sentAt.Add(ResendAfter).Sub(now), time.Second)}
}

// releaseCode takes a code back that never left, so that trying again neither
// waits nor counts.
func (s *Service) releaseCode(ctx context.Context, tenantID string, address Address, hash string, now time.Time) {
	if _, err := s.db.ExecContext(context.WithoutCancel(ctx), `UPDATE signup_email_codes
		SET code_hash = '', sent_at = ?, expires_at = ?, window_sends = window_sends - 1
		WHERE tenant_id = ? AND email_key = ? AND code_hash = ?`,
		now.Add(-ResendAfter), now, tenantID, address.Key, hash); err != nil {
		log.Warnf("sign-up mail: could not take the unsent code back: %v", err)
	}
}

// VerifyCode exchanges the code for a ticket, which opens the account later.
// The code is spent here, so that a wrong invite code or a weak password on the
// next step does not cost the visitor another mail.
func (s *Service) VerifyCode(ctx context.Context, tenantID, email, code string) (ticket string, lifetime time.Duration, err error) {
	status, err := s.open(ctx, tenantID)
	if err != nil {
		return "", 0, err
	}
	address, err := checkEmail(status.Settings, email)
	if err != nil {
		return "", 0, err
	}
	now := s.clock()
	code = strings.TrimSpace(code)
	// The try is counted before the code is compared: requests side by side
	// cannot get more of them than the limit.
	var hash string
	var tries int
	err = s.db.QueryRowContext(ctx, `UPDATE signup_email_codes SET attempts = attempts + 1
		WHERE tenant_id = ? AND email_key = ? AND email = ? AND code_hash <> '' AND expires_at > ? AND attempts < ?
		RETURNING code_hash, attempts`, tenantID, address.Key, address.Email, now, maxCodeTries).Scan(&hash, &tries)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, s.whyNoCode(ctx, tenantID, address, now)
	}
	if err != nil {
		return "", 0, err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), codeSubject(tenantID, address.Email, code)) != nil {
		if tries >= maxCodeTries {
			return "", 0, ErrCodeExhausted
		}
		return "", 0, &CodeWrongError{Remaining: maxCodeTries - tries}
	}
	ticket, ticketHash, err := newTicket()
	if err != nil {
		return "", 0, err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE signup_email_codes SET code_hash = '', ticket_hash = ?, ticket_expires_at = ?
		WHERE tenant_id = ? AND email_key = ? AND code_hash = ?`, ticketHash, now.Add(TicketLifetime), tenantID, address.Key, hash)
	if err != nil {
		return "", 0, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return "", 0, err
	} else if n == 0 {
		// A new code was sent, or the same one confirmed, in the meantime.
		return "", 0, ErrCodeExpired
	}
	return ticket, TicketLifetime, nil
}

func (s *Service) whyNoCode(ctx context.Context, tenantID string, address Address, now time.Time) error {
	var hash string
	var tries int
	var expires time.Time
	err := s.db.QueryRowContext(ctx, `SELECT code_hash, attempts, expires_at FROM signup_email_codes WHERE tenant_id = ? AND email_key = ?`,
		tenantID, address.Key).Scan(&hash, &tries, &expires)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && hash != "" && tries >= maxCodeTries && expires.After(now) {
		return ErrCodeExhausted
	}
	return ErrCodeExpired
}

// spendTicketTx consumes the confirmation of an address. It is gone with the
// commit, and still there if anything else about the sign-up was wrong.
func (s *Service) spendTicketTx(ctx context.Context, tx *sql.Tx, tenantID string, address Address, ticket string) error {
	if ticket == "" {
		return ErrNotVerified
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM signup_email_codes
		WHERE tenant_id = ? AND email_key = ? AND email = ? AND ticket_hash = ? AND ticket_expires_at > ?`,
		tenantID, address.Key, address.Email, hashTicket(ticket), s.clock())
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotVerified
	}
	return nil
}

// codeSubject binds a code to the address it was sent to. Hashed first because
// bcrypt reads 72 bytes and addresses may be longer.
func codeSubject(tenantID, email, code string) []byte {
	sum := sha256.Sum256([]byte(tenantID + "\x00" + email + "\x00" + code))
	return []byte(hex.EncodeToString(sum[:]))
}

func randomDigits(n int) (string, error) {
	limit := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
	value, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%0*d", n, value.Int64()), nil
}

func newTicket() (ticket, hash string, err error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", "", err
	}
	ticket = base64.RawURLEncoding.EncodeToString(raw[:])
	return ticket, hashTicket(ticket), nil
}

func hashTicket(ticket string) string {
	sum := sha256.Sum256([]byte(ticket))
	return hex.EncodeToString(sum[:])
}
