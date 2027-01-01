package signup

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// Record is one account its user opened, and what it was given.
type Record struct {
	ID               string  `json:"id"`
	TenantID         string  `json:"-"`
	EndUserID        string  `json:"end_user_id"`
	Email            string  `json:"email"`
	EmailVerified    bool    `json:"email_verified"`
	InviteCodeID     string  `json:"invite_code_id"`
	InviteCode       string  `json:"invite_code"`
	InitialCreditUSD float64 `json:"initial_credit_usd"`
	// Inviter is whose own code it was, nil for the operator's and for none.
	Inviter *User `json:"inviter"`
	// Rewards are what the sign-up promised either side, and how far it is.
	Rewards   []RewardView `json:"rewards"`
	CreatedAt time.Time    `json:"created_at"`
	// AccountStatus is how the account stands now; "deleted" once it is gone.
	AccountStatus string `json:"account_status"`
}

func insertRecordTx(ctx context.Context, tx *sql.Tx, record Record, emailKey string) error {
	// The unique index allows a mailbox one use of a code. ON CONFLICT instead of
	// reading the violation: the transaction stays usable on Postgres.
	res, err := tx.ExecContext(ctx, `INSERT INTO signup_records
		(id, tenant_id, end_user_id, email, email_key, email_verified, invite_code_id, invite_code, initial_credit_usd, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		record.ID, record.TenantID, record.EndUserID, record.Email, emailKey, record.EmailVerified,
		record.InviteCodeID, record.InviteCode, record.InitialCreditUSD, record.CreatedAt)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrInviteRepeated
	}
	return nil
}

// RecordFilter narrows the list of sign-ups.
type RecordFilter struct {
	InviteCodeID string
	Query        string
	Page         Page
}

// Records lists the accounts people opened themselves, newest first.
func (s *Service) Records(ctx context.Context, tenantID string, filter RecordFilter) ([]Record, int, error) {
	if !s.usable() {
		return nil, 0, ErrUnavailable
	}
	where, args := ` WHERE r.tenant_id = ?`, []any{tenantID}
	if id := strings.TrimSpace(filter.InviteCodeID); id != "" {
		where, args = where+` AND r.invite_code_id = ?`, append(args, id)
	}
	if query := strings.ToLower(strings.TrimSpace(filter.Query)); query != "" {
		where += ` AND (r.email LIKE ? ESCAPE '\' OR LOWER(r.invite_code) LIKE ? ESCAPE '\')`
		args = append(args, likePattern(query), likePattern(query))
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM signup_records r`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	page := filter.Page.bounded()
	// end_users.id is a uuid on Postgres, the record keeps it as text.
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, r.tenant_id, r.end_user_id, r.email, r.email_verified, r.invite_code_id, r.invite_code,
		r.initial_credit_usd, r.created_at, COALESCE(u.status, 'deleted'),
		COALESCE(i.owner_id, ''), COALESCE(o.username, ''), COALESCE(o.status, 'deleted')
		FROM signup_records r
		LEFT JOIN end_users u ON CAST(u.id AS TEXT) = r.end_user_id AND u.tenant_id = r.tenant_id
		LEFT JOIN signup_invite_codes i ON i.id = r.invite_code_id AND i.tenant_id = r.tenant_id
		LEFT JOIN end_users o ON CAST(o.id AS TEXT) = i.owner_id AND o.tenant_id = r.tenant_id`+where+`
		ORDER BY r.created_at DESC, r.id LIMIT ? OFFSET ?`, append(args, page.Limit, page.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	out, ids := make([]Record, 0), make([]string, 0)
	for rows.Next() {
		var item Record
		var inviter User
		if err := rows.Scan(&item.ID, &item.TenantID, &item.EndUserID, &item.Email, &item.EmailVerified, &item.InviteCodeID, &item.InviteCode,
			&item.InitialCreditUSD, &item.CreatedAt, &item.AccountStatus, &inviter.ID, &inviter.Username, &inviter.Status); err != nil {
			return nil, 0, err
		}
		if inviter.ID != "" {
			item.Inviter = &inviter
		}
		out, ids = append(out, item), append(ids, item.ID)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, 0, err
	}
	rewards, err := s.rewardsOf(ctx, tenantID, ids, "")
	if err != nil {
		return nil, 0, err
	}
	for i := range out {
		if out[i].Rewards = rewards[out[i].ID]; out[i].Rewards == nil {
			out[i].Rewards = []RewardView{}
		}
	}
	return out, total, nil
}

// Stats is the summary above the lists.
type Stats struct {
	Today      int `json:"today"`
	Total      int `json:"total"`
	WithInvite int `json:"with_invite"`
	// RewardUSD is what invites gave either side so far.
	RewardUSD float64 `json:"reward_usd"`
	CreditUSD float64 `json:"credit_usd"`
	// ActiveInvites counts the operator's codes that work.
	ActiveInvites int `json:"active_invites"`
}

// Stats counts the tenant's sign-ups and what they were given.
func (s *Service) Stats(ctx context.Context, tenantID string) (Stats, error) {
	var out Stats
	if !s.usable() {
		return out, nil
	}
	now := s.clock()
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN created_at >= ? THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN invite_code_id <> '' THEN 1 ELSE 0 END), 0), COALESCE(SUM(initial_credit_usd), 0)
		FROM signup_records WHERE tenant_id = ?`, usage.DayStartUTC(now), tenantID).Scan(&out.Total, &out.Today, &out.WithInvite, &out.CreditUSD); err != nil {
		return Stats{}, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(amount_usd), 0) FROM signup_rewards WHERE tenant_id = ? AND status = ?`,
		tenantID, string(RewardGranted)).Scan(&out.RewardUSD); err != nil {
		return Stats{}, err
	}
	_, active, err := s.Invites(ctx, tenantID, InviteFilter{Kind: InviteIssued, Status: InviteActive, Page: Page{Limit: 1}})
	out.ActiveInvites = active
	return out, err
}
