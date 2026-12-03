package billing

import (
	"context"
	"database/sql"
	"strings"

	"github.com/google/uuid"
)

const (
	defaultTargetPageSize = 50
	maxTargetPageSize     = 100
	maxTargetSearchLen    = 128
	maxTargetSearchTokens = 6
)

// SearchTargets lists paginated, searchable end-user accounts or API keys scoped to tenantID.
// When filter.TargetID is set, it fetches that exact record (even if disabled) so edit modals
// can always display the currently selected target label without scanning all rows.
func (s *Store) SearchTargets(ctx context.Context, tenantID string, filter TargetFilter) (TargetListResult, error) {
	if !s.usable() {
		return TargetListResult{}, ErrUnavailable
	}
	kind := filter.Kind
	if kind == "" {
		kind = TargetKindAPIKey
	}
	if kind != TargetKindAPIKey && kind != TargetKindEndUser {
		return TargetListResult{}, fieldErr("kind", "kind must be api_key or end_user")
	}

	page := filter.Page
	if page < 1 {
		page = 1
	}
	size := filter.Size
	if size < 1 {
		size = defaultTargetPageSize
	}
	if size > maxTargetPageSize {
		size = maxTargetPageSize
	}

	targetID := strings.TrimSpace(filter.TargetID)
	if kind == TargetKindEndUser {
		return s.searchEndUserTargets(ctx, tenantID, targetID, filter.Search, page, size)
	}
	return s.searchAPIKeyTargets(ctx, tenantID, targetID, filter.Search, page, size)
}

func (s *Store) searchEndUserTargets(ctx context.Context, tenantID, targetID, search string, page, size int) (TargetListResult, error) {
	if targetID != "" {
		// end_users.id is UUID in PostgreSQL; invalid UUID syntax would raise a DB cast error.
		if _, err := uuid.Parse(targetID); err != nil {
			return TargetListResult{Items: []TargetOption{}, Total: 0, Page: 1, Size: size, HasMore: false}, nil
		}
		var id, username, displayName, status string
		err := s.db.QueryRowContext(ctx, `
			SELECT CAST(id AS TEXT), COALESCE(username, ''), COALESCE(display_name, ''), COALESCE(status, 'active')
			  FROM end_users
			 WHERE tenant_id = ? AND id = ?
		`, tenantID, targetID).Scan(&id, &username, &displayName, &status)
		if err == sql.ErrNoRows {
			return TargetListResult{Items: []TargetOption{}, Total: 0, Page: 1, Size: size, HasMore: false}, nil
		}
		if err != nil {
			return TargetListResult{}, err
		}
		item := buildEndUserTargetOption(id, username, displayName, status)
		return TargetListResult{Items: []TargetOption{item}, Total: 1, Page: 1, Size: size, HasMore: false}, nil
	}

	where := []string{"tenant_id = ?", "COALESCE(status, 'active') = 'active'"}
	args := []any{tenantID}
	for _, token := range normalizeTargetSearchTokens(search) {
		like := "%" + escapeLikeLiteral(token) + "%"
		where = append(where, `(LOWER(COALESCE(display_name, '')) LIKE ? ESCAPE '\' OR LOWER(COALESCE(username, '')) LIKE ? ESCAPE '\' OR LOWER(CAST(id AS TEXT)) LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like)
	}
	whereClause := strings.Join(where, " AND ")

	var total int64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM end_users WHERE `+whereClause, args...).Scan(&total); err != nil {
		return TargetListResult{}, err
	}

	offset := (page - 1) * size
	listArgs := append(append([]any(nil), args...), size, offset)
	rows, err := s.db.QueryContext(ctx, `
		SELECT CAST(id AS TEXT), COALESCE(username, ''), COALESCE(display_name, ''), COALESCE(status, 'active')
		  FROM end_users
		 WHERE `+whereClause+`
		 ORDER BY created_at DESC, id ASC
		 LIMIT ? OFFSET ?
	`, listArgs...)
	if err != nil {
		return TargetListResult{}, err
	}
	defer rows.Close()

	items := make([]TargetOption, 0, min(size, int(total)))
	for rows.Next() {
		var id, username, displayName, status string
		if err := rows.Scan(&id, &username, &displayName, &status); err != nil {
			return TargetListResult{}, err
		}
		items = append(items, buildEndUserTargetOption(id, username, displayName, status))
	}
	if err := rows.Err(); err != nil {
		return TargetListResult{}, err
	}

	return TargetListResult{
		Items:   items,
		Total:   total,
		Page:    page,
		Size:    size,
		HasMore: int64(offset+len(items)) < total,
	}, nil
}

func (s *Store) searchAPIKeyTargets(ctx context.Context, tenantID, targetID, search string, page, size int) (TargetListResult, error) {
	if targetID != "" {
		var id, keySecret, name string
		var disabled int
		var endUserID, ownerDisplayName, ownerUsername sql.NullString
		err := s.db.QueryRowContext(ctx, `
			SELECT CAST(k.id AS TEXT), k.key, COALESCE(k.name, ''), k.disabled,
			       CAST(k.end_user_id AS TEXT), u.display_name, u.username
			  FROM api_keys k
			  LEFT JOIN end_users u ON u.tenant_id = k.tenant_id AND u.id = k.end_user_id
			 WHERE k.tenant_id = ? AND k.id = ?
		`, tenantID, targetID).Scan(&id, &keySecret, &name, &disabled, &endUserID, &ownerDisplayName, &ownerUsername)
		if err == sql.ErrNoRows {
			return TargetListResult{Items: []TargetOption{}, Total: 0, Page: 1, Size: size, HasMore: false}, nil
		}
		if err != nil {
			return TargetListResult{}, err
		}
		item := buildAPIKeyTargetOption(id, keySecret, name, disabled, endUserID, ownerDisplayName, ownerUsername)
		return TargetListResult{Items: []TargetOption{item}, Total: 1, Page: 1, Size: size, HasMore: false}, nil
	}

	where := []string{
		"k.tenant_id = ?",
		"k.disabled = 0",
		"k.key NOT LIKE 'sk-deleted-%'",
		"k.id <> ''",
	}
	args := []any{tenantID}
	// Restrict key-secret matching strictly to visible prefix (first 5 chars) and suffix (last 4 chars)
	// so search never acts as a side-channel to probe masked middle secret characters.
	const keyTokenPredicate = `(` +
		`LOWER(COALESCE(k.name, '')) LIKE ? ESCAPE '\' OR ` +
		`LOWER(COALESCE(u.display_name, '')) LIKE ? ESCAPE '\' OR ` +
		`LOWER(COALESCE(u.username, '')) LIKE ? ESCAPE '\' OR ` +
		`LOWER(CAST(k.id AS TEXT)) LIKE ? ESCAPE '\' OR ` +
		`LOWER(SUBSTR(k.key, 1, 5)) LIKE ? ESCAPE '\' OR ` +
		`LOWER(SUBSTR(k.key, CASE WHEN LENGTH(k.key) > 4 THEN LENGTH(k.key) - 3 ELSE 1 END, 4)) LIKE ? ESCAPE '\'` +
		`)`
	for _, token := range normalizeTargetSearchTokens(search) {
		like := "%" + escapeLikeLiteral(token) + "%"
		where = append(where, keyTokenPredicate)
		args = append(args, like, like, like, like, like, like)
	}
	whereClause := strings.Join(where, " AND ")

	var total int64
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		  FROM api_keys k
		  LEFT JOIN end_users u ON u.tenant_id = k.tenant_id AND u.id = k.end_user_id
		 WHERE `+whereClause,
		args...,
	).Scan(&total); err != nil {
		return TargetListResult{}, err
	}

	offset := (page - 1) * size
	listArgs := append(append([]any(nil), args...), size, offset)
	rows, err := s.db.QueryContext(ctx, `
		SELECT CAST(k.id AS TEXT), k.key, COALESCE(k.name, ''), k.disabled,
		       CAST(k.end_user_id AS TEXT), u.display_name, u.username
		  FROM api_keys k
		  LEFT JOIN end_users u ON u.tenant_id = k.tenant_id AND u.id = k.end_user_id
		 WHERE `+whereClause+`
		 ORDER BY k.created_at DESC, k.id ASC
		 LIMIT ? OFFSET ?
	`, listArgs...)
	if err != nil {
		return TargetListResult{}, err
	}
	defer rows.Close()

	items := make([]TargetOption, 0, min(size, int(total)))
	for rows.Next() {
		var id, keySecret, name string
		var disabled int
		var endUserID, ownerDisplayName, ownerUsername sql.NullString
		if err := rows.Scan(&id, &keySecret, &name, &disabled, &endUserID, &ownerDisplayName, &ownerUsername); err != nil {
			return TargetListResult{}, err
		}
		items = append(items, buildAPIKeyTargetOption(id, keySecret, name, disabled, endUserID, ownerDisplayName, ownerUsername))
	}
	if err := rows.Err(); err != nil {
		return TargetListResult{}, err
	}

	return TargetListResult{
		Items:   items,
		Total:   total,
		Page:    page,
		Size:    size,
		HasMore: int64(offset+len(items)) < total,
	}, nil
}

func buildEndUserTargetOption(id, username, displayName, status string) TargetOption {
	u := strings.TrimSpace(username)
	d := strings.TrimSpace(displayName)
	label := d
	if label == "" {
		label = u
	}
	return TargetOption{
		TargetKind: TargetKindEndUser,
		TargetID:   strings.TrimSpace(id),
		EndUserID:  strings.TrimSpace(id),
		Label:      label,
		Subtitle:   u,
		Username:   u,
		Active:     strings.TrimSpace(status) == "active",
	}
}

func buildAPIKeyTargetOption(id, keySecret, name string, disabled int, endUserID, ownerDisplayName, ownerUsername sql.NullString) TargetOption {
	masked := maskKeyForDisplay(keySecret)
	label := strings.TrimSpace(name)
	if label == "" {
		label = masked
	}
	ownerDisplay := strings.TrimSpace(ownerDisplayName.String)
	ownerUser := strings.TrimSpace(ownerUsername.String)
	subtitle := ownerDisplay
	if subtitle == "" {
		subtitle = ownerUser
	}
	return TargetOption{
		TargetKind: TargetKindAPIKey,
		TargetID:   strings.TrimSpace(id),
		EndUserID:  strings.TrimSpace(endUserID.String),
		Label:      label,
		Subtitle:   subtitle,
		Username:   ownerUser,
		KeyMasked:  masked,
		Active:     disabled == 0 && !strings.HasPrefix(strings.TrimSpace(keySecret), "sk-deleted-"),
	}
}

// normalizeTargetSearchTokens splits a free-text query (including formatted display strings
// like "owner / key (sk-b1••••8o1)") into deduplicated lowercase tokens capped for SQL safety.
func normalizeTargetSearchTokens(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	runes := []rune(trimmed)
	if len(runes) > maxTargetSearchLen {
		trimmed = string(runes[:maxTargetSearchLen])
	}
	replacer := strings.NewReplacer(
		"/", " ",
		"(", " ",
		")", " ",
		"（", " ",
		"）", " ",
		",", " ",
		"，", " ",
	)
	fields := strings.Fields(strings.ToLower(replacer.Replace(trimmed)))
	out := make([]string, 0, len(fields))
	seen := make(map[string]struct{}, len(fields))
	appendUnique := func(tok string) {
		tok = strings.TrimSpace(tok)
		if tok == "" || len(out) >= maxTargetSearchTokens {
			return
		}
		if _, ok := seen[tok]; ok {
			return
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
	}
	for _, field := range fields {
		// Split pasted masked keys such as "sk-b1••••8o1" or "sk-b1****8o1" into prefix + suffix
		// so operators can paste a masked key straight into the search box.
		if strings.Contains(field, "••") || strings.Contains(field, "**") {
			parts := strings.FieldsFunc(field, func(r rune) bool {
				return r == '•' || r == '*'
			})
			for _, part := range parts {
				appendUnique(part)
			}
			continue
		}
		appendUnique(field)
	}
	return out
}

func escapeLikeLiteral(s string) string {
	replacer := strings.NewReplacer(
		`\`, `\\`,
		`%`, `\%`,
		`_`, `\_`,
	)
	return replacer.Replace(s)
}
