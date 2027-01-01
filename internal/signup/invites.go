package signup

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Invite is one invite code and how far it is used.
type Invite struct {
	ID       string `json:"id"`
	TenantID string `json:"-"`
	Code     string `json:"code"`
	Note     string `json:"note"`
	// RewardUSD is added to the total limit of the account opened with the code.
	RewardUSD float64 `json:"reward_usd"`
	// MaxUses is how many accounts it may open; 0 means any number.
	MaxUses   int          `json:"max_uses"`
	UsedCount int          `json:"used_count"`
	ExpiresAt *time.Time   `json:"expires_at,omitempty"`
	Enabled   bool         `json:"enabled"`
	Status    InviteStatus `json:"status"`
	CreatedBy string       `json:"created_by"`
	CreatedAt time.Time    `json:"created_at"`
	UpdatedAt time.Time    `json:"updated_at"`
}

// InviteStatus is whether a code works right now, and why not.
type InviteStatus string

const (
	InviteActive   InviteStatus = "active"
	InviteDisabled InviteStatus = "disabled"
	InviteExpired  InviteStatus = "expired"
	InviteUsedUp   InviteStatus = "used_up"
)

func (i Invite) statusAt(now time.Time) InviteStatus {
	switch {
	case !i.Enabled:
		return InviteDisabled
	case i.ExpiresAt != nil && !i.ExpiresAt.After(now):
		return InviteExpired
	case i.MaxUses > 0 && i.UsedCount >= i.MaxUses:
		return InviteUsedUp
	default:
		return InviteActive
	}
}

const (
	// codeAlphabet leaves out what gets misread: 0/O, 1/I/L, U/V.
	codeAlphabet   = "23456789ABCDEFGHJKMNPQRSTWXYZ"
	generatedRunes = 8
	minCodeKey     = 4
	maxCodeKey     = 32
	maxCodeLength  = 48
	maxBatch       = 500
	maxInviteUses  = 1000000
	maxNote        = 200
)

// inviteCodeKey is what a code is compared by: people copy codes with spaces,
// lower case and lost hyphens. "" means it cannot be a code.
func inviteCodeKey(code string) string {
	var key strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(code)) {
		switch {
		case r == '-' || r == '_' || r == ' ':
		case (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'):
			key.WriteRune(r)
		default:
			return ""
		}
	}
	if key.Len() < minCodeKey || key.Len() > maxCodeKey {
		return ""
	}
	return key.String()
}

func generateInviteCode() (string, error) {
	out := make([]byte, 0, generatedRunes+1)
	var raw [1]byte
	for len(out) < generatedRunes+1 {
		if len(out) == generatedRunes/2 {
			out = append(out, '-')
			continue
		}
		if _, err := rand.Read(raw[:]); err != nil {
			return "", err
		}
		// Bytes past the last full round would favour the first letters.
		if limit := 256 - 256%len(codeAlphabet); int(raw[0]) < limit {
			out = append(out, codeAlphabet[int(raw[0])%len(codeAlphabet)])
		}
	}
	return string(out), nil
}

// NewInvites is what an operator asks for: one code of their own wording, or a
// batch of generated ones.
type NewInvites struct {
	Code      string     `json:"code"`
	Count     int        `json:"count"`
	Note      string     `json:"note"`
	RewardUSD float64    `json:"reward_usd"`
	MaxUses   int        `json:"max_uses"`
	ExpiresAt *time.Time `json:"expires_at"`
}

// CreateInvites stores the codes, all or none.
func (s *Service) CreateInvites(ctx context.Context, tenantID string, in NewInvites, actor string) ([]Invite, error) {
	if !s.usable() {
		return nil, ErrUnavailable
	}
	in.Code, in.Note = strings.TrimSpace(in.Code), strings.TrimSpace(in.Note)
	if in.Count == 0 {
		in.Count = 1
	}
	if in.Count < 1 || in.Count > maxBatch {
		return nil, invalid("count", fmt.Sprintf("1 to %d", maxBatch))
	}
	if in.Code != "" {
		if in.Count != 1 {
			return nil, invalid("count", "a code of your own can only be made once")
		}
		if inviteCodeKey(in.Code) == "" || len(in.Code) > maxCodeLength {
			return nil, invalid("code", "invalid")
		}
	}
	now := s.clock()
	template := Invite{TenantID: tenantID, Note: in.Note, RewardUSD: in.RewardUSD, MaxUses: in.MaxUses, ExpiresAt: in.ExpiresAt, Enabled: true, CreatedBy: actor, CreatedAt: now, UpdatedAt: now}
	if err := s.checkInvite(ctx, tenantID, &template, now, true); err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	out := make([]Invite, 0, in.Count)
	for range in.Count {
		invite, err := insertInviteTx(ctx, tx, template, in.Code)
		if err != nil {
			return nil, err
		}
		invite.Status = invite.statusAt(now)
		out = append(out, invite)
	}
	return out, tx.Commit()
}

func insertInviteTx(ctx context.Context, tx *sql.Tx, invite Invite, code string) (Invite, error) {
	// Two random codes of 29^8 hardly ever meet; a few tries settle it.
	for range 8 {
		invite.ID, invite.Code = uuid.NewString(), strings.ToUpper(code)
		if code == "" {
			var err error
			if invite.Code, err = generateInviteCode(); err != nil {
				return Invite{}, err
			}
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO signup_invite_codes
			(id, tenant_id, code, code_key, note, reward_usd, max_uses, used_count, expires_at, enabled, created_by, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?)
			ON CONFLICT (tenant_id, code_key) DO NOTHING`,
			invite.ID, invite.TenantID, invite.Code, inviteCodeKey(invite.Code), invite.Note, invite.RewardUSD, invite.MaxUses,
			nullableTime(invite.ExpiresAt), true, invite.CreatedBy, invite.CreatedAt, invite.UpdatedAt)
		if err != nil {
			return Invite{}, err
		}
		if n, err := res.RowsAffected(); err != nil {
			return Invite{}, err
		} else if n > 0 {
			return invite, nil
		}
		if code != "" {
			return Invite{}, ErrInviteTaken
		}
	}
	return Invite{}, errors.New("could not generate an unused invite code")
}

// checkInvite validates the terms of a code. freshExpiry asks for a date in the
// future, which an edit that leaves an old date alone does not have.
func (s *Service) checkInvite(ctx context.Context, tenantID string, invite *Invite, now time.Time, freshExpiry bool) error {
	reward, err := normalizeCredit("reward_usd", invite.RewardUSD)
	if err != nil {
		return err
	}
	invite.RewardUSD = reward
	if invite.MaxUses < 0 || invite.MaxUses > maxInviteUses {
		return invalid("max_uses", fmt.Sprintf("0 to %d", maxInviteUses))
	}
	if len([]rune(invite.Note)) > maxNote {
		return invalid("note", fmt.Sprintf("at most %d characters", maxNote))
	}
	if freshExpiry && invite.ExpiresAt != nil && !invite.ExpiresAt.After(now) {
		return invalid("expires_at", "in the past")
	}
	if reward > 0 {
		status, err := s.Status(ctx, tenantID)
		if err != nil {
			return err
		}
		if !status.RewardApplies {
			return ErrRewardMeaningless
		}
	}
	return nil
}

// InvitePatch changes the terms of a code; a nil field keeps what it has.
type InvitePatch struct {
	Note      *string    `json:"note"`
	RewardUSD *float64   `json:"reward_usd"`
	MaxUses   *int       `json:"max_uses"`
	ExpiresAt *time.Time `json:"expires_at"`
	// NoExpiry removes the date; JSON cannot tell null from absent here.
	NoExpiry bool  `json:"no_expiry"`
	Enabled  *bool `json:"enabled"`
}

// UpdateInvite changes one code. The code itself stays: it is already out.
func (s *Service) UpdateInvite(ctx context.Context, tenantID, id string, patch InvitePatch) (Invite, error) {
	current, err := s.Invite(ctx, tenantID, id)
	if err != nil {
		return Invite{}, err
	}
	next := current
	if patch.Note != nil {
		next.Note = strings.TrimSpace(*patch.Note)
	}
	set(&next.RewardUSD, patch.RewardUSD)
	set(&next.MaxUses, patch.MaxUses)
	set(&next.Enabled, patch.Enabled)
	if patch.ExpiresAt != nil {
		next.ExpiresAt = patch.ExpiresAt
	}
	if patch.NoExpiry {
		next.ExpiresAt = nil
	}
	now := s.clock()
	// Pausing a code must always work, whatever became of its reward since.
	if patch.RewardUSD != nil || patch.MaxUses != nil || patch.Note != nil || patch.ExpiresAt != nil {
		checked := next
		if patch.RewardUSD == nil {
			checked.RewardUSD = 0
		}
		if err := s.checkInvite(ctx, tenantID, &checked, now, patch.ExpiresAt != nil && !patch.NoExpiry); err != nil {
			return Invite{}, err
		}
		if patch.RewardUSD != nil {
			next.RewardUSD = checked.RewardUSD
		}
	}
	// used_count is not written: a sign-up may be raising it right now.
	if _, err := s.db.ExecContext(ctx, `UPDATE signup_invite_codes SET note = ?, reward_usd = ?, max_uses = ?, expires_at = ?, enabled = ?, updated_at = ?
		WHERE tenant_id = ? AND id = ?`,
		next.Note, next.RewardUSD, next.MaxUses, nullableTime(next.ExpiresAt), next.Enabled, now, tenantID, current.ID); err != nil {
		return Invite{}, err
	}
	return s.Invite(ctx, tenantID, id)
}

// InviteAction is what can be done to several codes at once.
type InviteAction string

const (
	InviteEnable  InviteAction = "enable"
	InviteDisable InviteAction = "disable"
	InviteDelete  InviteAction = "delete"
)

// BatchInvites applies one action to the codes and returns how many it reached.
// Accounts opened with a deleted code, and the record of them, stay.
func (s *Service) BatchInvites(ctx context.Context, tenantID string, action InviteAction, ids []string) (int64, error) {
	if !s.usable() {
		return 0, ErrUnavailable
	}
	ids = tidy(ids)
	if len(ids) == 0 {
		return 0, invalid("ids", "required")
	}
	if len(ids) > maxBatch {
		return 0, invalid("ids", fmt.Sprintf("at most %d", maxBatch))
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	var query string
	var args []any
	switch action {
	case InviteEnable, InviteDisable:
		query, args = `UPDATE signup_invite_codes SET enabled = ?, updated_at = ?`, []any{action == InviteEnable, s.clock()}
	case InviteDelete:
		query = `DELETE FROM signup_invite_codes`
	default:
		return 0, invalid("action", "invalid")
	}
	args = append(args, tenantID)
	for _, id := range ids {
		args = append(args, id)
	}
	res, err := s.db.ExecContext(ctx, query+` WHERE tenant_id = ? AND id IN (`+marks+`)`, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

const inviteSelect = `SELECT id, tenant_id, code, note, reward_usd, max_uses, used_count, expires_at, enabled, created_by, created_at, updated_at FROM signup_invite_codes`

func scanInvite(row interface{ Scan(...any) error }, now time.Time) (Invite, error) {
	var out Invite
	var expires sql.NullTime
	if err := row.Scan(&out.ID, &out.TenantID, &out.Code, &out.Note, &out.RewardUSD, &out.MaxUses, &out.UsedCount, &expires,
		&out.Enabled, &out.CreatedBy, &out.CreatedAt, &out.UpdatedAt); err != nil {
		return Invite{}, err
	}
	if expires.Valid {
		out.ExpiresAt = &expires.Time
	}
	out.Status = out.statusAt(now)
	return out, nil
}

// Invite returns one code of the tenant.
func (s *Service) Invite(ctx context.Context, tenantID, id string) (Invite, error) {
	if !s.usable() {
		return Invite{}, ErrUnavailable
	}
	invite, err := scanInvite(s.db.QueryRowContext(ctx, inviteSelect+` WHERE tenant_id = ? AND id = ?`, tenantID, strings.TrimSpace(id)), s.clock())
	if errors.Is(err, sql.ErrNoRows) {
		return Invite{}, ErrNotFound
	}
	return invite, err
}

// Page is the slice of a list somebody looks at.
type Page struct {
	Limit  int
	Offset int
}

// PageOf is the page-th slice of size entries, counting from 1.
func PageOf(page, size int) Page {
	out := Page{Limit: size}.bounded()
	// Bounded as well: a page far beyond the end must not overflow.
	out.Offset = (min(max(page, 1), 1_000_000) - 1) * out.Limit
	return out
}

func (p Page) bounded() Page {
	if p.Limit <= 0 {
		p.Limit = 50
	}
	p.Limit, p.Offset = min(p.Limit, 500), max(p.Offset, 0)
	return p
}

// InviteFilter narrows the list of codes.
type InviteFilter struct {
	Status InviteStatus
	Query  string
	Page   Page
}

// Invites lists the tenant's codes, newest first, and how many match.
func (s *Service) Invites(ctx context.Context, tenantID string, filter InviteFilter) ([]Invite, int, error) {
	if !s.usable() {
		return nil, 0, ErrUnavailable
	}
	now := s.clock()
	where, args := ` WHERE tenant_id = ?`, []any{tenantID}
	const live = ` AND enabled AND (expires_at IS NULL OR expires_at > ?)`
	switch filter.Status {
	case "":
	case InviteActive:
		where, args = where+live+` AND (max_uses = 0 OR used_count < max_uses)`, append(args, now)
	case InviteUsedUp:
		where, args = where+live+` AND max_uses > 0 AND used_count >= max_uses`, append(args, now)
	case InviteExpired:
		where, args = where+` AND enabled AND expires_at <= ?`, append(args, now)
	case InviteDisabled:
		where += ` AND NOT enabled`
	default:
		return nil, 0, invalid("status", "invalid")
	}
	if query := strings.TrimSpace(filter.Query); query != "" {
		condition := `LOWER(note) LIKE ? ESCAPE '\'`
		args = append(args, likePattern(strings.ToLower(query)))
		if key := looseCodeKey(query); key != "" {
			condition += ` OR code_key LIKE ? ESCAPE '\'`
			args = append(args, likePattern(key))
		}
		where += ` AND (` + condition + `)`
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM signup_invite_codes`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	page := filter.Page.bounded()
	rows, err := s.db.QueryContext(ctx, inviteSelect+where+` ORDER BY created_at DESC, id LIMIT ? OFFSET ?`, append(args, page.Limit, page.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]Invite, 0)
	for rows.Next() {
		invite, err := scanInvite(rows, now)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, invite)
	}
	return out, total, rows.Err()
}

// looseCodeKey is inviteCodeKey for a search, which may be a part of a code.
func looseCodeKey(query string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, strings.ToUpper(query))
}

func likePattern(value string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value) + "%"
}

func nullableTime(value *time.Time) any {
	if value == nil {
		return nil
	}
	return value.UTC()
}

// PreviewInvite tells the form what a code is worth before it is sent.
func (s *Service) PreviewInvite(ctx context.Context, tenantID, code string) (rewardUSD float64, err error) {
	status, err := s.open(ctx, tenantID)
	if err != nil {
		return 0, err
	}
	if !status.Settings.InviteField() {
		return 0, ErrInviteInvalid
	}
	invite, err := s.inviteByKey(ctx, s.db, tenantID, inviteCodeKey(code))
	if err != nil {
		return 0, err
	}
	if err := invite.usable(); err != nil {
		return 0, err
	}
	if !status.RewardApplies {
		return 0, nil
	}
	return invite.RewardUSD, nil
}

func (i Invite) usable() error {
	switch i.Status {
	case InviteDisabled:
		return ErrInviteDisabled
	case InviteExpired:
		return ErrInviteExpired
	case InviteUsedUp:
		return ErrInviteUsedUp
	default:
		return nil
	}
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Service) inviteByKey(ctx context.Context, db rowQuerier, tenantID, key string) (Invite, error) {
	if key == "" {
		return Invite{}, ErrInviteInvalid
	}
	invite, err := scanInvite(db.QueryRowContext(ctx, inviteSelect+` WHERE tenant_id = ? AND code_key = ?`, tenantID, key), s.clock())
	if errors.Is(err, sql.ErrNoRows) {
		return Invite{}, ErrInviteInvalid
	}
	return invite, err
}

// redeemTx takes one use of a code. The condition and the count are one
// statement, so the last use goes to exactly one of the sign-ups that want it;
// it comes back if the transaction does not commit.
func (s *Service) redeemTx(ctx context.Context, tx *sql.Tx, tenantID, key string) (Invite, error) {
	now := s.clock()
	var invite Invite
	err := tx.QueryRowContext(ctx, `UPDATE signup_invite_codes SET used_count = used_count + 1, updated_at = ?
		WHERE tenant_id = ? AND code_key = ? AND enabled AND (expires_at IS NULL OR expires_at > ?) AND (max_uses = 0 OR used_count < max_uses)
		RETURNING id, code, reward_usd`, now, tenantID, key, now).Scan(&invite.ID, &invite.Code, &invite.RewardUSD)
	if err == nil {
		return invite, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Invite{}, err
	}
	stored, err := s.inviteByKey(ctx, tx, tenantID, key)
	if err != nil {
		return Invite{}, err
	}
	if err := stored.usable(); err != nil {
		return Invite{}, err
	}
	// It was changed between the two statements.
	return Invite{}, ErrInviteInvalid
}
