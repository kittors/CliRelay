package enduser

import (
	"context"
	"database/sql"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
)

// 门户用户给自己的 Key 定的计费倍率（quota.NormalizeOwnerPricing）：拿着这把 Key 的人看到的
// 金额、这把 Key 自己的额度都按它算，账号被扣多少不受影响。它和管理员设在 Key 上的倍率
// （api_keys.pricing）是两回事，所以另存一张表；没有行就是没有另定，跟账号一样。

// ownerPricingTx 是账号给自己这把 Key 定的倍率。
func ownerPricingTx(ctx context.Context, tx *sql.Tx, endUserID, keyID string) (quota.Pricing, error) {
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(pricing), '{}') FROM portal_key_rates WHERE key_id = ? AND end_user_id = ?`, keyID, endUserID).Scan(&raw)
	if err != nil {
		return quota.Pricing{}, err
	}
	return decodePricing("the owner's rate of api key", keyID, raw), nil
}

// setOwnerPricingTx 把倍率写给 keyIDs 里的每一把 Key，零值就是回到跟账号一样。
func setOwnerPricingTx(ctx context.Context, tx *sql.Tx, endUserID string, pricing quota.Pricing, keyIDs ...string) error {
	for _, keyID := range keyIDs {
		if _, err := tx.ExecContext(ctx, `DELETE FROM portal_key_rates WHERE key_id = ?`, keyID); err != nil {
			return err
		}
		if pricing.IsZero() {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO portal_key_rates (key_id, end_user_id, pricing) VALUES (?, ?, ?)`, keyID, endUserID, quota.EncodePricing(pricing)); err != nil {
			return err
		}
	}
	return nil
}

// ownerPricings 按 Key 的 id 给出账号给自己的 Key 定的倍率，没定的不在里面。
func (s *Service) ownerPricings(ctx context.Context, endUserID string) (map[string]quota.Pricing, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key_id, pricing FROM portal_key_rates WHERE end_user_id = ?`, endUserID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]quota.Pricing{}
	for rows.Next() {
		var keyID, raw string
		if err := rows.Scan(&keyID, &raw); err != nil {
			return nil, err
		}
		out[keyID] = decodePricing("the owner's rate of api key", keyID, raw)
	}
	return out, rows.Err()
}

// planOwnerPricing 是补丁之后的倍率；没有带上就保持不变。
func planOwnerPricing(current quota.Pricing, patch *quota.Pricing) (quota.Pricing, error) {
	if patch == nil {
		return current, nil
	}
	return quota.NormalizeOwnerPricing(*patch)
}
