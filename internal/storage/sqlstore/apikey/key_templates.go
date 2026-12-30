package apikey

import (
	"database/sql"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
)

// CapKeyTemplatesTx 把门户用户自己的 Key 权限模板压到账号的新额度之内，和压低 Key 用同一个
// 事务：否则模板显示的数会比跟着它的 Key 实际执行的大。endUserID 为空时处理整个租户。
//
// ceilingOf 按账号绑定的权限模板和账号自己的总额度给出新的上限，false 表示这次没动它。
func CapKeyTemplatesTx(tx *sql.Tx, tenantID, endUserID string, ceilingOf func(profileID string, own quota.Matrix) (quota.Matrix, bool), now string) error {
	query := `SELECT t.id, t.policy, COALESCE(e.permission_profile_id,''), COALESCE(e.spending_limit,0),
		COALESCE(e.bonus_requests,0), COALESCE(e.bonus_tokens,0)
		FROM portal_key_templates t JOIN end_users e ON e.id = t.end_user_id AND e.tenant_id = t.tenant_id
		WHERE t.tenant_id = ?`
	args := []any{tenantID}
	if endUserID != "" {
		query += " AND t.end_user_id = ?"
		args = append(args, endUserID)
	}
	rows, err := tx.Query(query, args...)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return nil
		}
		return err
	}
	capped := map[string]quota.AccessPolicy{}
	for rows.Next() {
		var id, policyJSON, profileID string
		var own quota.Matrix
		if err := rows.Scan(&id, &policyJSON, &profileID, &own.Cost.Lifetime, &own.Requests.Lifetime, &own.Tokens.Lifetime); err != nil {
			_ = rows.Close()
			return err
		}
		ceiling, ok := ceilingOf(strings.TrimSpace(profileID), own)
		if !ok {
			continue
		}
		policy, err := quota.DecodeAccessPolicy(policyJSON)
		if err != nil {
			continue
		}
		limits, cells := quota.CapMatrixToAccount(id, policy.Limits, ceiling)
		if len(cells) > 0 {
			policy.Limits = limits
			capped[id] = policy
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for id, policy := range capped {
		if _, err := tx.Exec(`UPDATE portal_key_templates SET policy = ?, version = version + 1, updated_at = ? WHERE id = ?`,
			quota.EncodeAccessPolicy(policy), now, id); err != nil {
			return err
		}
	}
	return nil
}

// UnfollowKeyTemplateTx stops a key from following its owner's key template; the
// limits it has now stay.
func UnfollowKeyTemplateTx(tx *sql.Tx, keyID string) error {
	_, err := tx.Exec(`DELETE FROM portal_key_template_keys WHERE key_id = ?`, keyID)
	return err
}
