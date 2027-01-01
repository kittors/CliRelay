package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// BindNewAccountTx offers plans to an account that is being opened, in its
// transaction. Without a binding the account would see no plan at all, and an
// operator would have to find it and add one by hand. No plans, no binding.
//
// Plans that were deleted or switched off since are harmless here: a binding is
// resolved against the plans on offer whenever it is read.
func BindNewAccountTx(ctx context.Context, tx *sql.Tx, tenantID, endUserID string, planIDs []string) error {
	planIDs = dedupeTrimmed(planIDs)
	if len(planIDs) == 0 {
		return nil
	}
	plans, err := json.Marshal(planIDs)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO billing_bindings (
			id, tenant_id, target_kind, target_id, end_user_id, enabled,
			plan_ids_json, price_overrides_json, public_code, allow_public_pay,
			note, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, '{}', '', ?, '', ?, ?)
		ON CONFLICT (tenant_id, target_kind, target_id) DO NOTHING
	`, uuid.NewString(), tenantID, string(TargetKindEndUser), endUserID, endUserID, true, string(plans), false, now, now)
	return err
}
