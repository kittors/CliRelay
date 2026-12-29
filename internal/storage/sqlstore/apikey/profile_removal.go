package apikey

import (
	"database/sql"
	"errors"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
)

// 模板的大部分内容在绑定时就快照到了账号行上，删掉模板后账号仍按快照执行。总额度与
// 计费倍率没有快照：它们和账号自己的那份分开存。删除前在这里并进账号与独立 Key，否则
// 删掉模板等于放开这些账号的总额度，并让它们悄悄恢复原价。

type removedProfile struct {
	id      string
	total   float64
	pricing quota.Pricing
}

func foldRemovedProfilesTx(tx *sql.Tx, tenantID string, next []PermissionProfileRow) error {
	removed, err := removedProfilesTx(tx, tenantID, next)
	if err != nil {
		return err
	}
	for _, profile := range removed {
		if profile.total > 0 {
			if err := execIgnoringMissingTable(tx, `UPDATE end_users SET spending_limit = COALESCE(spending_limit,0) + ?, version = version + 1
				WHERE tenant_id = ? AND permission_profile_id = ?`, profile.total, tenantID, profile.id); err != nil {
				return err
			}
			if err := execIgnoringMissingTable(tx, `UPDATE api_keys SET spending_limit = COALESCE(spending_limit,0) + ?
				WHERE tenant_id = ? AND permission_profile_id = ? AND COALESCE(CAST(end_user_id AS TEXT),'') = ''`, profile.total, tenantID, profile.id); err != nil {
				return err
			}
		}
		if !profile.pricing.IsZero() {
			for _, target := range []struct{ table, where string }{{"end_users", ""}, {"api_keys", " AND COALESCE(CAST(end_user_id AS TEXT),'') = ''"}} {
				if err := foldPricingTx(tx, target.table, target.where, tenantID, profile); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// removedProfilesTx 列出整表替换后不再存在、且带有总额度或倍率的模板。
func removedProfilesTx(tx *sql.Tx, tenantID string, next []PermissionProfileRow) ([]removedProfile, error) {
	kept := make(map[string]struct{}, len(next))
	for _, profile := range next {
		kept[profile.ID] = struct{}{}
	}
	rows, err := tx.Query(`SELECT id, COALESCE(access_policy,'{}'), COALESCE(pricing,'{}')
		FROM api_key_permission_profiles WHERE tenant_id = ? ORDER BY id ASC`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []removedProfile
	for rows.Next() {
		var id, policyJSON, pricingJSON string
		if err := rows.Scan(&id, &policyJSON, &pricingJSON); err != nil {
			return nil, err
		}
		if _, ok := kept[strings.TrimSpace(id)]; ok {
			continue
		}
		// 读不懂的列本来就没有在生效，没有内容可并。
		policy, _ := quota.DecodeAccessPolicy(policyJSON)
		item := removedProfile{id: id, total: policy.Limits.Cost.Lifetime, pricing: decodePricingColumn("permission profile", id, pricingJSON)}
		if item.total > 0 || !item.pricing.IsZero() {
			out = append(out, item)
		}
	}
	return out, rows.Err()
}

func foldPricingTx(tx *sql.Tx, table, where, tenantID string, profile removedProfile) error {
	rows, err := tx.Query(`SELECT id, COALESCE(pricing,'{}') FROM `+table+` WHERE tenant_id = ? AND permission_profile_id = ?`+where, tenantID, profile.id)
	if err != nil {
		if isMissingTableError(err) {
			return nil
		}
		return err
	}
	merged := make(map[string]string)
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			_ = rows.Close()
			return err
		}
		merged[id] = quota.EncodePricing(decodePricingColumn(table, id, raw).Over(profile.pricing))
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for id, raw := range merged {
		if _, err := tx.Exec(`UPDATE `+table+` SET pricing = ? WHERE tenant_id = ? AND id = ?`, raw, tenantID, id); err != nil {
			return err
		}
	}
	return nil
}

func execIgnoringMissingTable(tx *sql.Tx, query string, args ...any) error {
	if _, err := tx.Exec(query, args...); err != nil && !isMissingTableError(err) {
		return err
	}
	return nil
}

func isMissingTableError(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "no such table")
}
