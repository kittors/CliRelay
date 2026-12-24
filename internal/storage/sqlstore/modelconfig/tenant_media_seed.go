package modelconfig

import (
	"database/sql"
	"strings"

	log "github.com/sirupsen/logrus"
)

// Per-tenant seeding for image and video models.
//
// seedDefaultModelConfigRows only ever writes the system tenant. Every other
// tenant's library was populated indirectly: pricing import created rows with
// source 'legacy-pricing', and repairMediaGenerationModelConfigRows later restamped
// them as 'seed'. That works for a model old enough to appear in a pricing feed and
// fails completely for a newly released one — nothing creates the row, so the model
// is invisible in the tenant's library, its catalog, its plaza and its channel-group
// editor, no matter that the runtime can serve it.
//
// gpt-image-2 reached every tenant only because it had been through that pricing
// path. gpt-image-2.5-flare and -sunburst had not, and landed nowhere but the
// system tenant.
//
// Only media models are seeded this way. Chat model availability legitimately
// differs per tenant, but an image model is servable by any credential of its
// provider, so withholding it from a tenant expresses nothing.

// systemTenantID is the catalog tenant every other tenant's library derives from.
const systemTenantID = "00000000-0000-0000-0000-000000000001"

// seedAndRepairModelConfigRows brings the model library up to date on startup.
//
// Order matters: the system tenant is seeded first, legacy pricing rows are folded
// in and restamped, and only then are media models broadcast to the remaining
// tenants — so a row a repair step would have fixed is not first inserted fresh.
func seedAndRepairModelConfigRows(db *sql.DB) {
	seedDefaultModelConfigRows(db)
	mergeLegacyPricingIntoModelConfigs(db)
	repairDefaultPerCallModelConfigRows(db)
	repairMediaGenerationModelConfigRows(db)
	seedMediaGenerationModelsForTenants(db)
}

type mediaFamilyRow struct {
	modelID string
	ownedBy string
}

type pendingTenantMediaRow struct {
	tenantID string
	ownedBy  string
	row      ModelConfigRow
}

// seedMediaGenerationModelsForTenants adds newly released media models to the
// tenants that already use that model family.
//
// Deliberately not "every media model into every tenant". A tenant with no xAI
// credential has no use for grok-imagine rows, and filling its library with models
// it cannot call is noise the operator then has to sift through. The narrow rule —
// only complete a family the tenant already has — covers the case this exists for
// (gpt-image-2.5 missing from tenants that have gpt-image-2) without inventing
// entries nobody asked for.
//
// Existing rows are never touched: an operator's pricing, owner and enabled state
// on a model they already have must survive this, which matters because this runs
// on every startup.
func seedMediaGenerationModelsForTenants(db *sql.DB) {
	if db == nil {
		return
	}
	defaults := defaultModelConfigRows()
	mediaRows := make([]ModelConfigRow, 0)
	for _, row := range defaults {
		if isMediaGenerationModel(row.ModelID) {
			mediaRows = append(mediaRows, row)
		}
	}
	if len(mediaRows) == 0 {
		return
	}

	tenants, existingKeys, familyRows, ok := loadTenantMediaSeedState(db)
	if !ok || len(tenants) == 0 {
		return
	}

	toInsert := make([]pendingTenantMediaRow, 0)
	for _, row := range mediaRows {
		prefix := mediaModelFamilyPrefix(row.ModelID)
		for _, tenantID := range tenants {
			if tenantID != systemTenantID {
				if prefix == "" || !hasMediaFamilySibling(familyRows[tenantID], prefix, row.ModelID) {
					continue
				}
			}
			if _, exists := existingKeys[tenantID][row.ModelID]; exists {
				continue
			}
			ownedBy := resolveMediaModelOwner(familyRows[tenantID], prefix, row.ModelID, row.OwnedBy)
			toInsert = append(toInsert, pendingTenantMediaRow{
				tenantID: tenantID,
				ownedBy:  ownedBy,
				row:      row,
			})
			if existingKeys[tenantID] == nil {
				existingKeys[tenantID] = make(map[string]struct{})
			}
			existingKeys[tenantID][row.ModelID] = struct{}{}
			if prefix != "" {
				familyRows[tenantID] = insertMediaFamilyRowDesc(familyRows[tenantID], mediaFamilyRow{
					modelID: row.ModelID,
					ownedBy: ownedBy,
				})
			}
		}
	}
	if len(toInsert) == 0 {
		return
	}
	insertTenantMediaModelBatch(db, toInsert, nowRFC3339())
}

// loadTenantMediaSeedState fetches the tenant list, existing media rows, and
// system-tenant catalog rows in a single round-trip.
//
// The tenant filter uses IS NOT NULL rather than an empty-string comparison.
// tenant_id is a uuid column on PostgreSQL, where comparing it to an empty
// string fails outright with:
//
//	ERROR: invalid input syntax for type uuid: ""
//
// Blank ids are filtered in Go below, which behaves the same on both engines.
func loadTenantMediaSeedState(db *sql.DB) ([]string, map[string]map[string]struct{}, map[string][]mediaFamilyRow, bool) {
	prefixes := mediaModelFamilyPrefixes()
	likeClauses := make([]string, len(prefixes))
	likeArgs := make([]any, len(prefixes))
	for i, prefix := range prefixes {
		likeClauses[i] = "model_id LIKE ?"
		likeArgs[i] = prefix + "%"
	}
	likeExpr := strings.Join(likeClauses, " OR ")
	query := `SELECT tenant_id, model_id, owned_by,
		 CASE WHEN ` + likeExpr + ` THEN 1 ELSE 0 END AS is_family
		 FROM model_configs
		 WHERE tenant_id IS NOT NULL
		   AND (tenant_id = '00000000-0000-0000-0000-000000000001' OR ` + likeExpr + `)
		 ORDER BY model_id DESC`
	args := make([]any, 0, len(likeArgs)*2)
	args = append(args, likeArgs...)
	args = append(args, likeArgs...)

	rows, err := db.Query(query, args...)
	if err != nil {
		log.Warnf("sqlite/modelconfig: load media seed state: %v", err)
		return nil, nil, nil, false
	}
	defer func() {
		_ = rows.Close()
	}()

	seenTenants := make(map[string]struct{}, 8)
	tenants := make([]string, 0, 8)
	existingKeys := make(map[string]map[string]struct{}, 8)
	familyRows := make(map[string][]mediaFamilyRow, 8)
	for rows.Next() {
		var tenantID, modelID, ownedBy string
		var isFamily int
		if err := rows.Scan(&tenantID, &modelID, &ownedBy, &isFamily); err != nil {
			continue
		}
		trimmedTenant := strings.TrimSpace(tenantID)
		if trimmedTenant == "" {
			continue
		}
		if _, seen := seenTenants[trimmedTenant]; !seen {
			seenTenants[trimmedTenant] = struct{}{}
			tenants = append(tenants, trimmedTenant)
		}
		if existingKeys[trimmedTenant] == nil {
			existingKeys[trimmedTenant] = make(map[string]struct{})
		}
		existingKeys[trimmedTenant][modelID] = struct{}{}
		if isFamily != 0 {
			familyRows[trimmedTenant] = append(familyRows[trimmedTenant], mediaFamilyRow{
				modelID: modelID,
				ownedBy: ownedBy,
			})
		}
	}
	if err := rows.Err(); err != nil {
		log.Warnf("sqlite/modelconfig: iterate media seed state: %v", err)
		return nil, nil, nil, false
	}
	return tenants, existingKeys, familyRows, true
}

func insertTenantMediaModelBatch(db *sql.DB, items []pendingTenantMediaRow, now string) {
	const paramsPerRow = 12
	batchSize := maxBatchParams / paramsPerRow
	const tuple = "(?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, 0, ?, ?, ?)"
	for start := 0; start < len(items); start += batchSize {
		end := start + batchSize
		if end > len(items) {
			end = len(items)
		}
		batch := items[start:end]
		var b strings.Builder
		b.WriteString(`INSERT INTO model_configs
			 (tenant_id, model_id, owned_by, display_name, description, enabled, input_modalities, output_modalities, pricing_mode, input_price_per_million, output_price_per_million, cached_price_per_million, price_per_call, source, updated_at)
			 VALUES `)
		args := make([]any, 0, len(batch)*paramsPerRow)
		for i, item := range batch {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(tuple)
			args = append(args,
				item.tenantID,
				item.row.ModelID,
				item.ownedBy,
				item.row.DisplayName,
				item.row.Description,
				boolToInt(item.row.Enabled),
				encodeModelModalities(item.row.InputModalities),
				encodeModelModalities(item.row.OutputModalities),
				NormalizePricingMode(item.row.PricingMode),
				item.row.PricePerCall,
				item.row.Source,
				now,
			)
		}
		b.WriteString(" ON CONFLICT(tenant_id, model_id) DO NOTHING")
		if _, err := db.Exec(b.String(), args...); err != nil {
			log.Warnf("sqlite/modelconfig: seed media model batch [%d:%d]: %v", start, end, err)
		}
	}
}

func hasMediaFamilySibling(rows []mediaFamilyRow, prefix, modelID string) bool {
	for _, r := range rows {
		if r.modelID != modelID && strings.HasPrefix(strings.ToLower(r.modelID), prefix) {
			return true
		}
	}
	return false
}

// resolveMediaModelOwner picks the owner a new media model should carry in a tenant
// by scanning the tenant's DESC-ordered family slice.
//
// Owner drives the console's owner-group mapping, and operators retarget it per
// tenant: on this deployment two tenants moved gpt-image-2 from "openai" to "codex"
// so it would show under their Codex credential group. A new model in the same
// family that kept the catalog default would silently land outside that group,
// leaving the operator to rediscover and repeat the change for every release.
//
// Only a sibling whose owner *differs* from the catalog default is followed, since
// that difference is the operator's decision recorded in data. Following any
// sibling would pick the wrong one: this deployment's tenant holds gpt-image-1 and
// gpt-image-1-mini on the default "openai" alongside gpt-image-2 on "codex", so the
// first sibling by id reproduces the default and misses the retarget entirely.
//
// The newest such sibling wins, on the grounds that a retarget applied to a recent
// model reflects the current intent better than one left on an older entry. A
// whitespace-only owner falls back rather than looking further, matching the
// legacy query.
func resolveMediaModelOwner(rows []mediaFamilyRow, prefix, modelID, fallback string) string {
	if prefix == "" {
		return fallback
	}
	for _, r := range rows {
		if r.modelID == modelID || !strings.HasPrefix(strings.ToLower(r.modelID), prefix) {
			continue
		}
		if r.ownedBy == "" || r.ownedBy == fallback {
			continue
		}
		if trimmed := strings.TrimSpace(r.ownedBy); trimmed != "" {
			return trimmed
		}
		return fallback
	}
	return fallback
}

func insertMediaFamilyRowDesc(rows []mediaFamilyRow, added mediaFamilyRow) []mediaFamilyRow {
	pos := len(rows)
	for i, r := range rows {
		if added.modelID > r.modelID {
			pos = i
			break
		}
	}
	rows = append(rows, mediaFamilyRow{})
	copy(rows[pos+1:], rows[pos:])
	rows[pos] = added
	return rows
}

func mediaModelFamilyPrefixes() []string {
	return []string{"gpt-image-", "grok-imagine-image", "grok-imagine-video", "sora-", "image-"}
}

// mediaModelFamilyPrefix returns the id prefix shared by a media model's family,
// used to find a sibling whose owner a new release should follow.
func mediaModelFamilyPrefix(modelID string) string {
	normalized := strings.ToLower(strings.TrimSpace(modelID))
	for _, prefix := range mediaModelFamilyPrefixes() {
		if strings.HasPrefix(normalized, prefix) {
			return prefix
		}
	}
	return ""
}
