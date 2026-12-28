package identity

import (
	"context"
	"database/sql"
	"encoding/json"
)

// menuOverrides is what an admin changed on a system menu, kept next to the
// row. Every start writes the catalog over the row, so that a page moved or
// renamed in a new version lands there; the overrides are put back on top.
// Storing the values rather than a "was edited" mark also survives a start of
// an older version, which resets the row and knows nothing of them.
type menuOverrides struct {
	ParentCode     *string `json:"parent_code,omitempty"`
	LabelKey       *string `json:"label_key,omitempty"`
	Icon           *string `json:"icon,omitempty"`
	PermissionCode *string `json:"permission_code,omitempty"`
	SortOrder      *int    `json:"sort_order,omitempty"`
}

// menuOverridesFor returns where an edited menu differs from its catalog entry.
// Setting a value back to the catalog's therefore drops the override. A menu of
// an admin's own has no catalog entry and no overrides.
func menuOverridesFor(input MenuInput) menuOverrides {
	var changed menuOverrides
	for _, seed := range MenuCatalog {
		if seed.Code != input.Code {
			continue
		}
		if input.ParentCode != seed.ParentCode {
			changed.ParentCode = &input.ParentCode
		}
		if input.LabelKey != seed.LabelKey {
			changed.LabelKey = &input.LabelKey
		}
		if input.Icon != seed.Icon {
			changed.Icon = &input.Icon
		}
		if input.PermissionCode != seed.PermissionCode {
			changed.PermissionCode = &input.PermissionCode
		}
		if input.SortOrder != seed.SortOrder {
			changed.SortOrder = &input.SortOrder
		}
		break
	}
	return changed
}

func (o menuOverrides) encode() string {
	encoded, err := json.Marshal(o)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

func (o menuOverrides) apply(seed MenuSeed) MenuSeed {
	if o.ParentCode != nil {
		seed.ParentCode = *o.ParentCode
	}
	if o.LabelKey != nil {
		seed.LabelKey = *o.LabelKey
	}
	if o.Icon != nil {
		seed.Icon = *o.Icon
	}
	if o.PermissionCode != nil {
		seed.PermissionCode = *o.PermissionCode
	}
	if o.SortOrder != nil {
		seed.SortOrder = *o.SortOrder
	}
	return seed
}

// loadMenuOverrides reads the overrides of every menu, leaving out a parent or
// a permission that no longer exists: writing one would break its foreign key
// and stop the server from starting.
func loadMenuOverrides(ctx context.Context, tx *sql.Tx) (map[string]menuOverrides, error) {
	menus, err := loadCodes(ctx, tx, `SELECT code FROM menus`)
	if err != nil {
		return nil, err
	}
	// Groups the catalog adds are seeded before the menus in them.
	for _, seed := range MenuCatalog {
		if seed.Type == "directory" {
			menus[seed.Code] = true
		}
	}
	for _, code := range retiredMenuCodes {
		delete(menus, code)
	}
	permissions, err := loadCodes(ctx, tx, `SELECT code FROM permissions`)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT code, overrides FROM menus WHERE overrides <> '{}'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]menuOverrides)
	for rows.Next() {
		var code, raw string
		if err = rows.Scan(&code, &raw); err != nil {
			return nil, err
		}
		var stored menuOverrides
		if json.Unmarshal([]byte(raw), &stored) != nil {
			continue
		}
		if stored.ParentCode != nil && *stored.ParentCode != "" && !menus[*stored.ParentCode] {
			stored.ParentCode = nil
		}
		if stored.PermissionCode != nil && *stored.PermissionCode != "" && !permissions[*stored.PermissionCode] {
			stored.PermissionCode = nil
		}
		result[code] = stored
	}
	return result, rows.Err()
}

func loadCodes(ctx context.Context, tx *sql.Tx, query string) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	codes := make(map[string]bool)
	for rows.Next() {
		var code string
		if err = rows.Scan(&code); err != nil {
			return nil, err
		}
		codes[code] = true
	}
	return codes, rows.Err()
}
