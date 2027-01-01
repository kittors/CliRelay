package signup

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/billing"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/configsync"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/enduser"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// Request is the last step of the form.
type Request struct {
	Email string
	// Ticket is what VerifyCode gave; empty while the tenant asks for no code.
	Ticket     string
	Password   string
	InviteCode string
	UserAgent  string
}

// Result is the opened account, signed in.
type Result struct {
	Session enduser.LoginResult
	// InitialCreditUSD and RewardUSD are what the account was given, apart.
	InitialCreditUSD float64
	RewardUSD        float64
}

// Register opens the account. Everything happens in one transaction: a taken
// address, a spent invite code or a full day leaves nothing behind, neither a
// used code nor half an account.
func (s *Service) Register(ctx context.Context, tenantID string, req Request) (Result, error) {
	status, err := s.open(ctx, tenantID)
	if err != nil {
		return Result{}, err
	}
	settings := status.Settings
	address, err := checkEmail(settings, req.Email)
	if err != nil {
		return Result{}, err
	}
	inviteKey := ""
	if settings.InviteField() {
		inviteKey = inviteCodeKey(req.InviteCode)
	}
	// A code that was typed is never dropped silently: whoever typed it expects
	// what it promises.
	if req.InviteCode != "" && settings.InviteField() && inviteKey == "" {
		return Result{}, ErrInviteInvalid
	}
	if inviteKey == "" && settings.InviteNeeded() {
		return Result{}, ErrInviteRequired
	}
	passwordHash, err := enduser.HashPassword(req.Password)
	if err != nil {
		return Result{}, err
	}

	// Read before the transaction: a SQLite store has a single connection.
	personalTerms, err := s.selectedTerms(ctx, tenantID, settings)
	if err != nil {
		return Result{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if settings.EmailVerification {
		if err := s.spendTicketTx(ctx, tx, tenantID, address, req.Ticket); err != nil {
			return Result{}, err
		}
	}
	record := Record{
		ID: uuid.NewString(), TenantID: tenantID, Email: address.Email,
		EmailVerified: settings.EmailVerification, InitialCreditUSD: settings.InitialCreditUSD, CreatedAt: s.clock(),
	}
	inviterID, terms := "", Terms{}
	if inviteKey != "" {
		invite, err := s.redeemTx(ctx, tx, tenantID, inviteKey, settings)
		if err != nil {
			return Result{}, err
		}
		record.InviteCodeID, record.InviteCode, terms = invite.ID, invite.Code, invite.Terms
		if invite.Owner != nil {
			inviterID, terms = invite.Owner.ID, personalTerms
		}
	}
	userID, taken, err := s.users.CreateSelfSignupTx(ctx, tx, enduser.SelfSignup{
		TenantID: tenantID, Email: address.Email, EmailKey: address.Key, EmailVerified: settings.EmailVerification,
		PasswordHash: passwordHash, ProfileID: settings.PermissionProfileID, CreditUSD: record.InitialCreditUSD,
	})
	if err != nil {
		return Result{}, err
	}
	if taken {
		return Result{}, ErrEmailTaken
	}
	record.EndUserID = userID
	if err := insertRecordTx(ctx, tx, record, address.Key); err != nil {
		return Result{}, err
	}
	if err := s.checkDailyLimitTx(ctx, tx, tenantID, settings.DailyLimit, record.CreatedAt); err != nil {
		return Result{}, err
	}
	rewardUSD, err := s.promiseTx(ctx, tx, record, inviterID, terms)
	if err != nil {
		return Result{}, err
	}
	if _, err := s.newOwnInviteTx(ctx, tx, tenantID, userID); err != nil {
		return Result{}, err
	}
	if err := billing.BindNewAccountTx(ctx, tx, tenantID, userID, settings.PlanIDs); err != nil {
		return Result{}, err
	}
	pending, err := s.users.OpenSessionTx(ctx, tx, tenantID, userID, req.UserAgent)
	if err != nil {
		return Result{}, err
	}
	// The account brought an API key: every node has to hear about it.
	if err := configsync.BumpAndCommit(ctx, tx, configsync.DomainAPIKeys, tenantID, configsync.Event(configsync.DomainEndUsers, tenantID)); err != nil {
		return Result{}, err
	}
	if s.onChanged != nil {
		s.onChanged()
	}
	session, err := s.users.FinishSession(ctx, pending)
	if err != nil {
		return Result{}, fmt.Errorf("the account was created, but reading it back failed: %w", err)
	}
	return Result{Session: session, InitialCreditUSD: record.InitialCreditUSD, RewardUSD: rewardUSD}, nil
}

// checkDailyLimitTx counts after the new record is written. Transactions side by
// side do not see each other's records, so a rush at the very last places may
// let a few more in: the limit is there to stop floods, not to ration.
func (s *Service) checkDailyLimitTx(ctx context.Context, tx *sql.Tx, tenantID string, limit int, now time.Time) error {
	if limit <= 0 {
		return nil
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM signup_records WHERE tenant_id = ? AND created_at >= ?`, tenantID, usage.DayStartUTC(now)).Scan(&n); err != nil {
		return err
	}
	if n > limit {
		return ErrDailyLimit
	}
	return nil
}
