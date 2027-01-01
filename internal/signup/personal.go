package signup

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// Every portal user has an invite code of their own, for good and for any number
// of people. Accounts opened here get it on the way; the others, which an
// administrator made or which are older than this, when they first look.

// newOwnInviteTx makes the code of a user who has none.
func (s *Service) newOwnInviteTx(ctx context.Context, tx *sql.Tx, tenantID, userID string) (Invite, error) {
	now := s.clock()
	return s.insertInviteTx(ctx, tx, Invite{TenantID: tenantID, Owner: &User{ID: userID}, CreatedAt: now, UpdatedAt: now}, "")
}

func (s *Service) ownInvite(ctx context.Context, db rowQuerier, tenantID, userID string) (Invite, error) {
	invite, err := scanInvite(db.QueryRowContext(ctx, inviteSelect+` WHERE i.tenant_id = ? AND i.owner_id = ?`, tenantID, userID), s.clock())
	if errors.Is(err, sql.ErrNoRows) {
		return Invite{}, ErrNotFound
	}
	return invite, err
}

// OwnInvite returns the user's code, which they get now if they have none yet.
func (s *Service) OwnInvite(ctx context.Context, tenantID, userID string) (Invite, error) {
	invite, err := s.ownInvite(ctx, s.db, tenantID, userID)
	if !errors.Is(err, ErrNotFound) {
		return invite, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Invite{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := s.newOwnInviteTx(ctx, tx, tenantID, userID); err != nil {
		return Invite{}, err
	}
	if err := tx.Commit(); err != nil {
		return Invite{}, err
	}
	return s.ownInvite(ctx, s.db, tenantID, userID)
}

// UsersInvite reports whether the tenant's users can invite others right now:
// with sign-up closed their codes would lead nowhere.
func (s *Service) UsersInvite(ctx context.Context, tenantID string) (bool, error) {
	if !s.usable() {
		return false, nil
	}
	settings, _, err := LoadSettings(ctx, tenantID)
	// Everybody's portal asks; most tenants are done here.
	if err != nil || !settings.Enabled || !settings.UsersInvite() {
		return false, err
	}
	status, err := s.Assess(ctx, tenantID, settings)
	return status.Open, err
}

// Invited is somebody who signed up with the user's code.
type Invited struct {
	ID string `json:"id"`
	// Email is masked: enough to recognise a friend, too little to write to.
	Email    string       `json:"email"`
	JoinedAt time.Time    `json:"joined_at"`
	Rewards  []RewardView `json:"rewards"`
}

// InviteSummary adds up what a user's invites brought them.
type InviteSummary struct {
	People     int     `json:"people"`
	EarnedUSD  float64 `json:"earned_usd"`
	PendingUSD float64 `json:"pending_usd"`
}

// InvitePage is what the portal shows a user about their invites.
type InvitePage struct {
	Code       string `json:"code"`
	TenantSlug string `json:"tenant_slug"`
	Enabled    bool   `json:"enabled"`
	// Terms are those for people who sign up from now on.
	Terms Terms `json:"terms"`
	// RewardApplies is false for an account without a total limit: there is
	// nothing a reward could raise.
	RewardApplies bool          `json:"reward_applies"`
	Summary       InviteSummary `json:"summary"`
	People        []Invited     `json:"people"`
	Total         int           `json:"total"`
}

// InvitePage reads the invites of one user. limited says whether their account
// has a total limit.
func (s *Service) InvitePage(ctx context.Context, tenantID, userID string, limited bool, page Page) (InvitePage, error) {
	open, err := s.UsersInvite(ctx, tenantID)
	if err != nil {
		return InvitePage{}, err
	}
	if !open {
		return InvitePage{}, ErrInvitesClosed
	}
	invite, err := s.OwnInvite(ctx, tenantID, userID)
	if err != nil {
		return InvitePage{}, err
	}
	if err := s.fillTerms(ctx, tenantID, []*Invite{&invite}); err != nil {
		return InvitePage{}, err
	}
	out := InvitePage{Code: invite.Code, Enabled: invite.Status == InviteActive, Terms: invite.Terms, RewardApplies: limited, People: []Invited{}}
	tenant, err := s.TenantByID(ctx, tenantID)
	if err != nil {
		return InvitePage{}, err
	}
	out.TenantSlug = tenant.Slug
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM signup_records WHERE tenant_id = ? AND invite_code_id = ?`, tenantID, invite.ID).Scan(&out.Total); err != nil {
		return InvitePage{}, err
	}
	out.Summary.People = out.Total
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(CASE WHEN status = ? THEN amount_usd ELSE 0 END), 0), COALESCE(SUM(CASE WHEN status = ? THEN amount_usd ELSE 0 END), 0)
		FROM signup_rewards WHERE tenant_id = ? AND user_id = ? AND recipient = ?`,
		string(RewardGranted), string(RewardPending), tenantID, userID, string(Inviter)).Scan(&out.Summary.EarnedUSD, &out.Summary.PendingUSD); err != nil {
		return InvitePage{}, err
	}
	page = page.bounded()
	rows, err := s.db.QueryContext(ctx, `SELECT id, email, created_at FROM signup_records WHERE tenant_id = ? AND invite_code_id = ?
		ORDER BY created_at DESC, id LIMIT ? OFFSET ?`, tenantID, invite.ID, page.Limit, page.Offset)
	if err != nil {
		return InvitePage{}, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var person Invited
		if err := rows.Scan(&person.ID, &person.Email, &person.JoinedAt); err != nil {
			return InvitePage{}, err
		}
		person.Email = maskEmail(person.Email)
		out.People, ids = append(out.People, person), append(ids, person.ID)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return InvitePage{}, err
	}
	rewards, err := s.rewardsOf(ctx, tenantID, ids, Inviter)
	if err != nil {
		return InvitePage{}, err
	}
	for i := range out.People {
		if out.People[i].Rewards = rewards[out.People[i].ID]; out.People[i].Rewards == nil {
			out.People[i].Rewards = []RewardView{}
		}
	}
	return out, nil
}

// maskEmail keeps the first letter and the domain: z***@gmail.com.
func maskEmail(email string) string {
	at := strings.LastIndexByte(email, '@')
	if at <= 0 {
		return "***"
	}
	_, size := utf8.DecodeRuneInString(email)
	return email[:size] + "***" + email[at:]
}
