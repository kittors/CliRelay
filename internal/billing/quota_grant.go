package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	sqlapikey "github.com/router-for-me/CLIProxyAPI/v6/internal/storage/sqlstore/apikey"
)

// QuotaGrant is what to add to the lifetime limits of a portal account or an API
// key, bought or given by an administrator.
type QuotaGrant struct {
	CostUSD  float64
	Requests int64
	Tokens   int64
}

// MaxGrantUSD, MaxGrantRequests and MaxGrantTokens bound one grant. Requests are
// counted against an INTEGER column.
const (
	MaxGrantUSD      = 10_000_000
	MaxGrantRequests = 1_000_000_000
	MaxGrantTokens   = 1_000_000_000_000_000
)

// Validate refuses a grant that adds nothing, takes something away or is beyond
// what the limits can hold.
func (g QuotaGrant) Validate() error {
	switch {
	case math.IsNaN(g.CostUSD) || g.CostUSD < 0 || g.CostUSD > MaxGrantUSD:
		return fieldErr("cost", fmt.Sprintf("must be between 0 and %d", MaxGrantUSD))
	case g.Requests < 0 || g.Requests > MaxGrantRequests:
		return fieldErr("requests", fmt.Sprintf("must be between 0 and %d", MaxGrantRequests))
	case g.Tokens < 0 || g.Tokens > MaxGrantTokens:
		return fieldErr("tokens", fmt.Sprintf("must be between 0 and %d", int64(MaxGrantTokens)))
	case g.CostUSD == 0 && g.Requests == 0 && g.Tokens == 0:
		return fieldErr("cost", "say how much to add")
	}
	return nil
}

// GrantQuota adds g to the lifetime limits of the target, as buying a quota pack
// does. It adds to whatever is stored at that moment, so two grants at once both
// count.
func (s *Service) GrantQuota(ctx context.Context, tenantID string, kind TargetKind, targetID string, g QuotaGrant) error {
	db := s.store.DB()
	if db == nil {
		return ErrUnavailable
	}
	if err := g.Validate(); err != nil {
		return err
	}
	// Read before the transaction: a SQLite store has a single connection.
	var used quota.Matrix
	if s.lifetimeUsage != nil {
		var err error
		if used, err = s.lifetimeUsage(tenantID, kind, targetID); err != nil {
			return fmt.Errorf("read what the target has used: %w", err)
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := addQuotaTx(ctx, tx, tenantID, kind, targetID, used, g, time.Now().UTC()); err != nil {
		return err
	}
	if err := commitQuotaChange(ctx, tx, tenantID); err != nil {
		return err
	}
	if s.onQuotaChanged != nil {
		_ = s.onQuotaChanged()
	}
	return nil
}

// addQuotaTx adds a grant to the lifetime limits of an account or a key.
func addQuotaTx(ctx context.Context, tx *sql.Tx, tenantID string, kind TargetKind, targetID string, used quota.Matrix, g QuotaGrant, now time.Time) error {
	switch kind {
	case TargetKindEndUser:
		return addEndUserQuotaTx(ctx, tx, tenantID, targetID, used, g, now)
	case TargetKindAPIKey:
		return addAPIKeyQuotaTx(ctx, tx, tenantID, targetID, used, g, now)
	default:
		return fmt.Errorf("invalid target_kind %q", kind)
	}
}

func raisedUSD(limit, used, delta float64) float64 {
	return math.Round(quota.RaisedLimit(limit, used, delta)*100) / 100
}

// raisedBonus is the bonus on top of a template's limit after delta more. A
// template without that limit leaves only the bonus, which then has to start
// from what was used (quota.RaisedLimit).
func raisedBonus(templateLimit, bonus, used, delta float64) float64 {
	if templateLimit > 0 {
		used = 0
	}
	return math.Ceil(quota.RaisedLimit(bonus, used, delta))
}

// lifetimeRow is where the lifetime limits of an account or of a key without one
// are stored. A template's limits replace those of the row, except that spend and
// bonus are added to them.
type lifetimeRow struct {
	spend    float64
	requests int64
	policy   quota.AccessPolicy
	bonus    quota.Bonus
	// template is what the permission profile gives, zero without one.
	template quota.Matrix
	bound    bool
}

// limits are the lifetime limits in force.
func (r lifetimeRow) limits() quota.Matrix {
	var m quota.Matrix
	if r.bound {
		m = r.template
	} else {
		m.Requests.Lifetime = float64(r.requests)
		m.Tokens.Lifetime = r.policy.Limits.Tokens.Lifetime
	}
	m.Cost.Lifetime += r.spend
	return r.bonus.AddTo(m)
}

const (
	accountLifetimeSQL = `
	SELECT COALESCE(t.spending_limit, 0), COALESCE(t.total_quota, 0), COALESCE(t.access_policy, '{}'),
	       COALESCE(t.bonus_requests, 0), COALESCE(t.bonus_tokens, 0),
	       p.id, COALESCE(p.total_quota, 0), COALESCE(p.access_policy, '{}')
	  FROM end_users t
	  LEFT JOIN api_key_permission_profiles p ON p.tenant_id = t.tenant_id AND p.id = t.permission_profile_id
	 WHERE t.tenant_id = ? AND t.id = ?`
	keyLifetimeSQL = `
	SELECT COALESCE(t.spending_limit, 0), COALESCE(t.total_quota, 0), COALESCE(t.access_policy, '{}'),
	       COALESCE(t.bonus_requests, 0), COALESCE(t.bonus_tokens, 0),
	       p.id, COALESCE(p.total_quota, 0), COALESCE(p.access_policy, '{}')
	  FROM api_keys t
	  LEFT JOIN api_key_permission_profiles p ON p.tenant_id = t.tenant_id AND p.id = t.permission_profile_id
	 WHERE t.tenant_id = ? AND t.id = ?`
)

func lifetimeRowOf(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, query, tenantID, id string) (lifetimeRow, error) {
	var row lifetimeRow
	var policyJSON, templateJSON string
	var templateID sql.NullString
	var templateRequests float64
	err := q.QueryRowContext(ctx, query, tenantID, id).Scan(&row.spend, &row.requests, &policyJSON,
		&row.bonus.Requests, &row.bonus.Tokens, &templateID, &templateRequests, &templateJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return row, ErrNotFound
	}
	if err != nil {
		return row, err
	}
	row.policy, _ = quota.DecodeAccessPolicy(policyJSON)
	if row.bound = strings.TrimSpace(templateID.String) != ""; row.bound {
		policy, _ := quota.DecodeAccessPolicy(templateJSON)
		row.template.Cost.Lifetime = policy.Limits.Cost.Lifetime
		row.template.Requests.Lifetime = templateRequests
		row.template.Tokens.Lifetime = policy.Limits.Tokens.Lifetime
	}
	return row, nil
}

// lockAccountTx and lockKeyTx make another grant to the same row wait until this
// one is committed: both read the limits and write them back raised. SQLite has
// no FOR UPDATE, an update that changes nothing locks on both.
func lockAccountTx(ctx context.Context, tx *sql.Tx, tenantID, id string) error {
	_, err := tx.ExecContext(ctx, `UPDATE end_users SET version = version WHERE tenant_id = ? AND id = ?`, tenantID, id)
	return err
}

func lockKeyTx(ctx context.Context, tx *sql.Tx, tenantID, id string) error {
	_, err := tx.ExecContext(ctx, `UPDATE api_keys SET updated_at = updated_at WHERE tenant_id = ? AND id = ?`, tenantID, id)
	return err
}

func addEndUserQuotaTx(ctx context.Context, tx *sql.Tx, tenantID, userID string, used quota.Matrix, g QuotaGrant, now time.Time) error {
	if err := lockAccountTx(ctx, tx, tenantID, userID); err != nil {
		return err
	}
	row, err := lifetimeRowOf(ctx, tx, accountLifetimeSQL, tenantID, userID)
	if err != nil {
		return err
	}
	if !row.bound {
		// Without a limit there is nothing to add to yet: it starts from what was used.
		if g.Requests > 0 && float64(row.requests)+row.bonus.Requests <= 0 {
			row.requests = int64(math.Ceil(used.Requests.Lifetime))
		}
		if g.Tokens > 0 && row.policy.Limits.Tokens.Lifetime+row.bonus.Tokens <= 0 {
			row.policy.Limits.Tokens.Lifetime = math.Ceil(used.Tokens.Lifetime)
		}
		row.bonus.Requests += float64(g.Requests)
		row.bonus.Tokens += float64(g.Tokens)
	} else {
		row.bonus.Requests = raisedBonus(row.template.Requests.Lifetime, row.bonus.Requests, used.Requests.Lifetime, float64(g.Requests))
		row.bonus.Tokens = raisedBonus(row.template.Tokens.Lifetime, row.bonus.Tokens, used.Tokens.Lifetime, float64(g.Tokens))
	}
	if row.template.Cost.Lifetime > 0 {
		// The account's own total comes on top of the profile's, which is a limit
		// already.
		used.Cost.Lifetime = 0
	}
	row.spend = raisedUSD(row.spend, used.Cost.Lifetime, g.CostUSD)
	return storeAccountLifetimeTx(ctx, tx, tenantID, userID, row, now)
}

func storeAccountLifetimeTx(ctx context.Context, tx *sql.Tx, tenantID, userID string, row lifetimeRow, now time.Time) error {
	res, err := tx.ExecContext(ctx, `
		UPDATE end_users
		   SET spending_limit = ?, total_quota = ?, access_policy = ?, bonus_requests = ?, bonus_tokens = ?,
		       updated_at = ?, version = version + 1
		 WHERE tenant_id = ? AND id = ?
	`, row.spend, row.requests, quota.EncodeAccessPolicy(row.policy), int64(row.bonus.Requests), int64(row.bonus.Tokens),
		now.UTC(), tenantID, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func addAPIKeyQuotaTx(ctx context.Context, tx *sql.Tx, tenantID, keyID string, used quota.Matrix, g QuotaGrant, now time.Time) error {
	if err := lockKeyTx(ctx, tx, tenantID, keyID); err != nil {
		return err
	}
	var endUserID sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT end_user_id FROM api_keys WHERE tenant_id = ? AND id = ?`, tenantID, keyID).Scan(&endUserID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	row, err := lifetimeRowOf(ctx, tx, keyLifetimeSQL, tenantID, keyID)
	if err != nil {
		return err
	}
	if ownerID := strings.TrimSpace(endUserID.String); ownerID != "" {
		return addOwnedKeyQuotaTx(ctx, tx, tenantID, ownerID, keyID, row.policy, used, g, now)
	}

	// A key without an account stores its lifetime limits on its own columns. A
	// template replaces the requests and tokens there, so those go into the bonus.
	if row.bound {
		row.bonus.Requests = raisedBonus(row.template.Requests.Lifetime, row.bonus.Requests, used.Requests.Lifetime, float64(g.Requests))
		row.bonus.Tokens = raisedBonus(row.template.Tokens.Lifetime, row.bonus.Tokens, used.Tokens.Lifetime, float64(g.Tokens))
	} else {
		row.requests = int64(math.Ceil(quota.RaisedLimit(float64(row.requests), used.Requests.Lifetime, float64(g.Requests))))
		row.policy.Limits.Tokens.Lifetime = math.Ceil(quota.RaisedLimit(row.policy.Limits.Tokens.Lifetime, used.Tokens.Lifetime, float64(g.Tokens)))
	}
	if row.template.Cost.Lifetime > 0 {
		used.Cost.Lifetime = 0
	}
	row.spend = raisedUSD(row.spend, used.Cost.Lifetime, g.CostUSD)
	_, err = tx.ExecContext(ctx, `
		UPDATE api_keys
		   SET spending_limit = ?, total_quota = ?, access_policy = ?, bonus_requests = ?, bonus_tokens = ?, updated_at = ?
		 WHERE tenant_id = ? AND id = ?
	`, row.spend, row.requests, quota.EncodeAccessPolicy(row.policy), int64(row.bonus.Requests), int64(row.bonus.Tokens),
		now.UTC().Format(time.RFC3339), tenantID, keyID)
	return err
}

// addOwnedKeyQuotaTx raises the limits of a key of an account, which are its
// share of the account's (quota.OwnedKeyColumnLayout). The account's own limits
// go up by the same amount where it has any, so that they do not hold back what
// was just added.
func addOwnedKeyQuotaTx(ctx context.Context, tx *sql.Tx, tenantID, ownerID, keyID string, policy quota.AccessPolicy, used quota.Matrix, g QuotaGrant, now time.Time) error {
	limits := &policy.Limits
	limits.Cost.Lifetime = raisedUSD(limits.Cost.Lifetime, used.Cost.Lifetime, g.CostUSD)
	limits.Requests.Lifetime = math.Ceil(quota.RaisedLimit(limits.Requests.Lifetime, used.Requests.Lifetime, float64(g.Requests)))
	limits.Tokens.Lifetime = math.Ceil(quota.RaisedLimit(limits.Tokens.Lifetime, used.Tokens.Lifetime, float64(g.Tokens)))
	if _, err := tx.ExecContext(ctx, `UPDATE api_keys SET access_policy = ?, updated_at = ? WHERE tenant_id = ? AND id = ?`,
		quota.EncodeAccessPolicy(policy), now.UTC().Format(time.RFC3339), tenantID, keyID); err != nil {
		return err
	}
	// A key following one of its owner's key templates takes the template's limits
	// again with the next change of it, which would drop what was added. As with
	// any other change of the limits of one key, it stops following.
	if err := sqlapikey.UnfollowKeyTemplateTx(tx, keyID); err != nil {
		return err
	}

	if err := lockAccountTx(ctx, tx, tenantID, ownerID); err != nil {
		return err
	}
	account, err := lifetimeRowOf(ctx, tx, accountLifetimeSQL, tenantID, ownerID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	total := account.limits()
	raised := false
	if g.CostUSD > 0 && total.Cost.Lifetime > 0 {
		account.spend, raised = math.Round((account.spend+g.CostUSD)*100)/100, true
	}
	if g.Requests > 0 && total.Requests.Lifetime > 0 {
		account.bonus.Requests, raised = account.bonus.Requests+float64(g.Requests), true
	}
	if g.Tokens > 0 && total.Tokens.Lifetime > 0 {
		account.bonus.Tokens, raised = account.bonus.Tokens+float64(g.Tokens), true
	}
	if !raised {
		return nil
	}
	return storeAccountLifetimeTx(ctx, tx, tenantID, ownerID, account, now)
}

// lifetimeCostLimit is the total spending limit in force for an account or a key
// without one; 0 is none.
func lifetimeCostLimit(ctx context.Context, db *sql.DB, query, tenantID, id string) float64 {
	row, err := lifetimeRowOf(ctx, db, query, tenantID, id)
	if err != nil {
		return 0
	}
	return row.limits().Cost.Lifetime
}
