package enduser

import "context"

// UserBrief names a portal account and nothing more: what another part of the
// panel needs to list a tenant's accounts next to its own settings for them
// (the sensitive-word permissions, for one) without reading their quotas.
type UserBrief struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Status      string `json:"status"`
}

// ListUserBriefs lists the portal accounts of a tenant, newest first. It checks
// no permission of its own: the caller's route already decided the caller may
// manage something about these accounts, and names are all it hands out.
func (s *Service) ListUserBriefs(ctx context.Context, tenantID string) ([]UserBrief, error) {
	if err := requireUUID(tenantID); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, username, COALESCE(display_name, ''), COALESCE(status, 'active') FROM end_users WHERE tenant_id = ? ORDER BY created_at DESC`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]UserBrief, 0)
	for rows.Next() {
		var brief UserBrief
		if err := rows.Scan(&brief.ID, &brief.Username, &brief.DisplayName, &brief.Status); err != nil {
			return nil, err
		}
		out = append(out, brief)
	}
	return out, rows.Err()
}

// ListKeyIDs lists the ids of the keys an account has. Like ListUserBriefs it
// checks no permission of its own.
func (s *Service) ListKeyIDs(ctx context.Context, tenantID, endUserID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM api_keys WHERE tenant_id = ? AND end_user_id = ? AND key NOT LIKE 'sk-deleted-%'`, tenantID, endUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// CountUsersByProfile returns how many portal accounts of a tenant are bound to
// each permission profile; "" counts the ones bound to none.
func (s *Service) CountUsersByProfile(ctx context.Context, tenantID string) (map[string]int, error) {
	if err := requireUUID(tenantID); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT COALESCE(permission_profile_id, ''), COUNT(*) FROM end_users WHERE tenant_id = ? GROUP BY COALESCE(permission_profile_id, '')`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var profileID string
		var accounts int
		if err := rows.Scan(&profileID, &accounts); err != nil {
			return nil, err
		}
		out[profileID] += accounts
	}
	return out, rows.Err()
}
