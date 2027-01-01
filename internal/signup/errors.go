package signup

import (
	"errors"
	"time"
)

var (
	// ErrClosed: the tenant takes no sign-ups right now.
	ErrClosed = errors.New("registration is closed")
	// ErrEmailInvalid: what was typed is not an email address.
	ErrEmailInvalid = errors.New("invalid email address")
	// ErrEmailDomain: the tenant does not take addresses of this domain.
	ErrEmailDomain = errors.New("email domain not accepted")
	// ErrEmailTaken: the mailbox already has an account.
	ErrEmailTaken = errors.New("email already registered")
	// ErrCodeWrong: the code is not the one that was sent.
	ErrCodeWrong = errors.New("wrong verification code")
	// ErrCodeExpired: there is no code to compare with any more.
	ErrCodeExpired = errors.New("verification code expired")
	// ErrCodeExhausted: too many wrong tries; only a new code helps.
	ErrCodeExhausted = errors.New("too many wrong verification codes")
	// ErrNotVerified: the address was not confirmed, or too long ago.
	ErrNotVerified = errors.New("email not verified")
	// ErrDailyLimit: today's accounts are all taken.
	ErrDailyLimit = errors.New("daily registration limit reached")

	ErrInviteRequired = errors.New("invite code required")
	ErrInviteInvalid  = errors.New("invalid invite code")
	ErrInviteDisabled = errors.New("invite code disabled")
	ErrInviteExpired  = errors.New("invite code expired")
	ErrInviteUsedUp   = errors.New("invite code used up")
	// ErrInviteRepeated: this mailbox already used this code.
	ErrInviteRepeated = errors.New("invite code already used by this email")
	// ErrInviteTaken: another code of the tenant reads the same.
	ErrInviteTaken = errors.New("invite code already exists")
	// ErrRewardMeaningless: new accounts have no total limit a reward could
	// raise, and setting one would take away instead of give.
	ErrRewardMeaningless = errors.New("new accounts have no total limit to add a reward to")

	// ErrInvitePersonal: a user's own code can be paused, not deleted or given
	// terms of its own.
	ErrInvitePersonal = errors.New("the code belongs to a user")
	// ErrInvitesClosed: users cannot invite others right now.
	ErrInvitesClosed = errors.New("invites are closed")

	ErrTemplateNotFound = errors.New("invite rules not found")
	// ErrTemplateInUse: the users' codes go by this template.
	ErrTemplateInUse = errors.New("invite rules are in use")

	ErrNotFound    = errors.New("invite code not found")
	ErrUnavailable = errors.New("registration storage is unavailable")
)

// WaitError says how long until another code may be sent.
type WaitError struct {
	Wait time.Duration
	// Daily tells the daily allowance of one address from the pause between two
	// codes.
	Daily bool
}

func (e *WaitError) Error() string { return "wait before asking for another code" }
