package signup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/configsync"
	log "github.com/sirupsen/logrus"
)

// RewardStatus is how far a promised reward is.
type RewardStatus string

const (
	// RewardPending: its moment has not come, or an account it needs is paused.
	RewardPending RewardStatus = "pending"
	RewardGranted RewardStatus = "granted"
	// RewardSkipped: its moment came and there was a reason not to give it.
	RewardSkipped RewardStatus = "skipped"
	// RewardCancelled: its moment cannot come any more.
	RewardCancelled RewardStatus = "cancelled"
)

// RewardReason says why a reward was not given, or what a pending one waits for
// besides its moment.
type RewardReason string

const (
	ReasonNone RewardReason = ""
	// ReasonUnlimited: the account has no total limit to raise.
	ReasonUnlimited         RewardReason = "unlimited"
	ReasonCapPeople         RewardReason = "cap_people"
	ReasonCapUSD            RewardReason = "cap_usd"
	ReasonRecipientDisabled RewardReason = "recipient_disabled"
	ReasonRecipientDeleted  RewardReason = "recipient_deleted"
	ReasonInviteeDisabled   RewardReason = "invitee_disabled"
	ReasonInviteeDeleted    RewardReason = "invitee_deleted"
)

// Progress is how far somebody is from the moment a reward waits for.
type Progress struct {
	Have float64 `json:"have"`
	Need float64 `json:"need"`
}

// RewardView is one promised reward as people look at it.
type RewardView struct {
	ID        string       `json:"id"`
	Rule      Rule         `json:"rule"`
	Status    RewardStatus `json:"status"`
	Reason    RewardReason `json:"reason"`
	AmountUSD float64      `json:"amount_usd"`
	CreatedAt time.Time    `json:"created_at"`
	SettledAt *time.Time   `json:"settled_at,omitempty"`
	Progress  *Progress    `json:"progress,omitempty"`
}

// reward is a row of signup_rewards: one rule of one sign-up, as it read on that
// day. Later changes of the template or the code do not reach it.
type reward struct {
	RewardView
	TenantID  string
	RecordID  string
	UserID    string
	InviteeID string
	MaxPeople int
	MaxUSD    float64
	CheckedAt time.Time
}

const rewardColumns = `r.id, r.tenant_id, r.record_id, r.user_id, r.invitee_id, r.rule, r.max_people, r.max_usd,
	r.amount_usd, r.status, r.reason, r.created_at, r.checked_at, r.settled_at`

func scanReward(row interface{ Scan(...any) error }, more ...any) (reward, error) {
	var out reward
	var rule string
	var settled sql.NullTime
	dest := []any{&out.ID, &out.TenantID, &out.RecordID, &out.UserID, &out.InviteeID, &rule, &out.MaxPeople, &out.MaxUSD,
		&out.AmountUSD, &out.Status, &out.Reason, &out.CreatedAt, &out.CheckedAt, &settled}
	if err := row.Scan(append(dest, more...)...); err != nil {
		return reward{}, err
	}
	if err := json.Unmarshal([]byte(rule), &out.Rule); err != nil {
		return reward{}, err
	}
	if settled.Valid {
		out.SettledAt = &settled.Time
	}
	return out, nil
}

// promiseTx writes down what the sign-up promises and gives at once what is due
// at once. It returns how much the new user got.
//
// Without an inviter, which is the case for the operator's own codes, only the
// new user's rules count.
func (s *Service) promiseTx(ctx context.Context, tx *sql.Tx, record Record, inviterID string, terms Terms) (float64, error) {
	given := 0.0
	for i, rule := range terms.Rules {
		userID := record.EndUserID
		if rule.To == Inviter {
			if userID = inviterID; userID == "" {
				continue
			}
		}
		row := reward{
			RewardView: RewardView{ID: uuid.NewString(), Rule: rule, Status: RewardPending, AmountUSD: s.catalog.usd(rule), CreatedAt: record.CreatedAt},
			TenantID:   record.TenantID, RecordID: record.ID, UserID: userID, InviteeID: record.EndUserID,
			MaxPeople: terms.MaxPeople, MaxUSD: terms.MaxUSD, CheckedAt: record.CreatedAt,
		}
		ruleJSON, err := json.Marshal(rule)
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO signup_rewards
			(id, tenant_id, record_id, rule_index, recipient, user_id, invitee_id, rule, max_people, max_usd, amount_usd, status, reason, created_at, checked_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?)`,
			row.ID, row.TenantID, row.RecordID, i, string(rule.To), row.UserID, row.InviteeID, string(ruleJSON), row.MaxPeople, row.MaxUSD,
			row.AmountUSD, string(row.Status), row.CreatedAt, row.CheckedAt); err != nil {
			return 0, err
		}
		if trigger := s.catalog.trigger(rule.When); trigger == nil || trigger.Progress != nil {
			continue
		}
		status, err := s.settleTx(ctx, tx, row)
		if err != nil {
			return 0, err
		}
		if status == RewardGranted && rule.To == Invitee {
			given += row.AmountUSD
		}
	}
	return given, nil
}

// settleTx gives a reward whose moment has come, or writes down why not.
//
// The first statement takes the row and only works while it is pending, so a
// reward is given once however many try; the second holds the account, so two
// rewards of one inviter are counted against the caps one after the other. Every
// caller locks in this order.
func (s *Service) settleTx(ctx context.Context, tx *sql.Tx, row reward) (RewardStatus, error) {
	now := s.clock()
	res, err := tx.ExecContext(ctx, `UPDATE signup_rewards SET checked_at = ? WHERE id = ? AND status = ?`, now, row.ID, string(RewardPending))
	if err != nil {
		return "", err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return "", err
	}
	status, reason, err := s.giveTx(ctx, tx, row, now)
	if err != nil {
		return "", err
	}
	var settled any
	if status != RewardPending {
		settled = now
	}
	_, err = tx.ExecContext(ctx, `UPDATE signup_rewards SET status = ?, reason = ?, settled_at = ? WHERE id = ?`, string(status), string(reason), settled, row.ID)
	return status, err
}

func (s *Service) giveTx(ctx context.Context, tx *sql.Tx, row reward, now time.Time) (RewardStatus, RewardReason, error) {
	kind := s.catalog.reward(row.Rule.Give)
	if kind == nil {
		// Promised by a newer version; it may be back tomorrow.
		return RewardPending, ReasonNone, nil
	}
	var account string
	err := tx.QueryRowContext(ctx, `UPDATE end_users SET version = version WHERE tenant_id = ? AND id = ? RETURNING status`, row.TenantID, row.UserID).Scan(&account)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return RewardCancelled, ReasonRecipientDeleted, nil
	case err != nil:
		return "", "", err
	case account != "active":
		// Kept, not lost: a paused account may turn out to be fine.
		return RewardPending, ReasonRecipientDisabled, nil
	}
	if row.Rule.To == Inviter && (row.MaxPeople > 0 || row.MaxUSD > 0) {
		var people int
		var usd float64
		// Somebody this inviter was rewarded for already does not count twice.
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(DISTINCT CASE WHEN record_id <> ? THEN record_id END), COALESCE(SUM(amount_usd), 0)
			FROM signup_rewards WHERE tenant_id = ? AND user_id = ? AND recipient = ? AND status = ?`,
			row.RecordID, row.TenantID, row.UserID, string(Inviter), string(RewardGranted)).Scan(&people, &usd); err != nil {
			return "", "", err
		}
		if row.MaxPeople > 0 && people >= row.MaxPeople {
			return RewardSkipped, ReasonCapPeople, nil
		}
		if row.MaxUSD > 0 && cents(usd+row.AmountUSD) > cents(row.MaxUSD) {
			return RewardSkipped, ReasonCapUSD, nil
		}
	}
	applied, err := kind.Grant(ctx, tx, row.TenantID, row.UserID, row.Rule.GiveParams, now)
	switch {
	case err != nil:
		return "", "", err
	case !applied:
		return RewardSkipped, ReasonUnlimited, nil
	}
	return RewardGranted, ReasonNone, nil
}

func cents(usd float64) int64 { return int64(math.Round(usd * 100)) }

// settleBatch bounds one round of SettleDue. Who was looked at longest ago comes
// first, so a tenant with many idle users does not keep the others waiting.
const settleBatch = 500

// SettleDue gives every reward whose moment has come since the last call and
// returns how many. It reads the same totals the limits are checked with, away
// from the request path: a reward a minute late hurts nobody.
func (s *Service) SettleDue(ctx context.Context) (int, error) {
	if !s.usable() {
		return 0, nil
	}
	due, err := s.pendingRewards(ctx)
	if err != nil || len(due) == 0 {
		return 0, err
	}
	rows := make([]reward, len(due))
	for i := range due {
		rows[i] = due[i].reward
	}
	if err := s.measure(ctx, rows); err != nil {
		return 0, err
	}
	granted := 0
	waiting := make(map[RewardReason][]string)
	for i, row := range rows {
		reached := row.Progress != nil && row.Progress.Have+1e-9 >= row.Progress.Need
		switch invitee := due[i].invitee; {
		case invitee == "" && !reached:
			err = s.cancel(ctx, row, ReasonInviteeDeleted)
		case invitee != "" && invitee != "active":
			waiting[ReasonInviteeDisabled] = append(waiting[ReasonInviteeDisabled], row.ID)
		case reached:
			var given bool
			if given, err = s.settleOne(ctx, row); given {
				granted++
			}
		default:
			waiting[ReasonNone] = append(waiting[ReasonNone], row.ID)
		}
		if err != nil {
			// One that cannot be given must not hold up the rest. It stays pending and
			// goes to the back of the line.
			log.WithError(err).WithFields(log.Fields{"tenant": row.TenantID, "reward": row.ID}).Warn("invite reward: could not settle")
			waiting[row.Reason] = append(waiting[row.Reason], row.ID)
			err = nil
		}
	}
	for reason, ids := range waiting {
		args := []any{s.clock(), string(reason), string(RewardPending)}
		for _, id := range ids {
			args = append(args, id)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE signup_rewards SET checked_at = ?, reason = ? WHERE status = ? AND id IN (`+marks(len(ids))+`)`, args...); err != nil {
			return granted, err
		}
	}
	return granted, nil
}

type pendingReward struct {
	reward
	// invitee is the status of the new user's account, "" once it is gone.
	invitee string
}

func (s *Service) pendingRewards(ctx context.Context) ([]pendingReward, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+rewardColumns+`, COALESCE(u.status, '')
		FROM signup_rewards r LEFT JOIN end_users u ON CAST(u.id AS TEXT) = r.invitee_id AND u.tenant_id = r.tenant_id
		WHERE r.status = ? ORDER BY r.checked_at, r.id LIMIT ?`, string(RewardPending), settleBatch)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []pendingReward
	for rows.Next() {
		var item pendingReward
		if item.reward, err = scanReward(rows, &item.invitee); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// measure fills in how far the pending rewards are, asking once per tenant and
// moment.
func (s *Service) measure(ctx context.Context, rows []reward) error {
	type group struct{ tenantID, when string }
	users := make(map[group][]string)
	for _, row := range rows {
		if row.Status == RewardPending {
			key := group{row.TenantID, row.Rule.When}
			if !slices.Contains(users[key], row.InviteeID) {
				users[key] = append(users[key], row.InviteeID)
			}
		}
	}
	have := make(map[group]map[string]float64, len(users))
	for key, ids := range users {
		trigger := s.catalog.trigger(key.when)
		if trigger == nil || trigger.Progress == nil {
			continue
		}
		values, err := trigger.Progress(ctx, key.tenantID, ids)
		if err != nil {
			return err
		}
		have[key] = values
	}
	for i := range rows {
		row := &rows[i]
		trigger := s.catalog.trigger(row.Rule.When)
		if row.Status != RewardPending || trigger == nil {
			continue
		}
		if trigger.Progress == nil {
			// Signing up was all it took; something else holds it back.
			row.Progress = &Progress{Have: 1, Need: 1}
			continue
		}
		need := trigger.Target(row.Rule.WhenParams)
		row.Progress = &Progress{Have: min(have[group{row.TenantID, row.Rule.When}][row.InviteeID], need), Need: need}
	}
	return nil
}

func (s *Service) settleOne(ctx context.Context, row reward) (granted bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	status, err := s.settleTx(ctx, tx, row)
	if err != nil {
		return false, err
	}
	if status != RewardGranted {
		return false, tx.Commit()
	}
	// A limit went up: every node has to hear about it, as after a purchase.
	if err := configsync.BumpAndCommit(ctx, tx, configsync.DomainAPIKeys, row.TenantID, configsync.Event(configsync.DomainEndUsers, row.TenantID)); err != nil {
		return false, err
	}
	if s.onChanged != nil {
		s.onChanged()
	}
	return true, nil
}

func (s *Service) cancel(ctx context.Context, row reward, reason RewardReason) error {
	now := s.clock()
	_, err := s.db.ExecContext(ctx, `UPDATE signup_rewards SET status = ?, reason = ?, checked_at = ?, settled_at = ? WHERE id = ? AND status = ?`,
		string(RewardCancelled), string(reason), now, now, row.ID, string(RewardPending))
	return err
}

// rewardsOf reads the rewards of some sign-ups by record, in the order of the
// rules, with how far the pending ones are. An empty recipient reads both sides.
func (s *Service) rewardsOf(ctx context.Context, tenantID string, recordIDs []string, recipient Party) (map[string][]RewardView, error) {
	out := make(map[string][]RewardView, len(recordIDs))
	if len(recordIDs) == 0 {
		return out, nil
	}
	where, args := ` WHERE r.tenant_id = ? AND r.record_id IN (`+marks(len(recordIDs))+`)`, []any{tenantID}
	for _, id := range recordIDs {
		args = append(args, id)
	}
	if recipient != "" {
		where, args = where+` AND r.recipient = ?`, append(args, string(recipient))
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+rewardColumns+` FROM signup_rewards r`+where+` ORDER BY r.record_id, r.rule_index`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var found []reward
	for rows.Next() {
		row, err := scanReward(rows)
		if err != nil {
			return nil, err
		}
		found = append(found, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := s.measure(ctx, found); err != nil {
		return nil, err
	}
	for _, row := range found {
		out[row.RecordID] = append(out[row.RecordID], row.RewardView)
	}
	return out, nil
}
