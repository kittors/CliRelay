package modelconfig

import (
	"database/sql"
	"sort"
	"strings"

	log "github.com/sirupsen/logrus"
)

// maxBatchParams stays below SQLite's historical 999 bind-parameter limit while
// remaining well under PostgreSQL's 65535 limit, so both engines share one path.
const maxBatchParams = 900

type caseStringPair struct {
	modelID string
	value   string
}

type caseFloatPair struct {
	modelID string
	value   float64
}

func buildStringCaseSQL(column string, pairs []caseStringPair) (string, []any) {
	var b strings.Builder
	args := make([]any, 0, len(pairs)*2)
	b.WriteString("CASE model_id")
	for _, p := range pairs {
		b.WriteString(" WHEN ? THEN ?")
		args = append(args, p.modelID, p.value)
	}
	b.WriteString(" ELSE ")
	b.WriteString(column)
	b.WriteString(" END")
	return b.String(), args
}

func buildFloatCaseSQL(column string, pairs []caseFloatPair) (string, []any) {
	var b strings.Builder
	args := make([]any, 0, len(pairs)*2)
	b.WriteString("CASE model_id")
	for _, p := range pairs {
		b.WriteString(" WHEN ? THEN ?")
		args = append(args, p.modelID, p.value)
	}
	b.WriteString(" ELSE ")
	b.WriteString(column)
	b.WriteString(" END")
	return b.String(), args
}

func buildPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("?,", n-1) + "?"
}

func seedDefaultModelConfigRows(db *sql.DB) {
	now := nowRFC3339()
	defaults := defaultModelConfigRows()
	insertDefaultModelConfigBatch(db, defaults, now)

	presetValues := make([]string, 0, len(defaultOwnerLabels))
	for value := range defaultOwnerLabels {
		presetValues = append(presetValues, value)
	}
	sort.Strings(presetValues)

	defaultPresets := make([]ModelOwnerPresetRow, 0, len(presetValues))
	for _, value := range presetValues {
		defaultPresets = append(defaultPresets, ModelOwnerPresetRow{
			Value: value,
			Label: defaultOwnerLabels[value],
		})
	}
	seededDefaults := insertOwnerPresetBatch(db, defaultPresets, now) == nil

	rows, err := db.Query("SELECT DISTINCT owned_by FROM model_configs WHERE tenant_id = '00000000-0000-0000-0000-000000000001' AND owned_by != ''")
	if err != nil {
		log.Warnf("sqlite/modelconfig: seed owner presets from model configs: %v", err)
		return
	}
	var owners []string
	for rows.Next() {
		var owner string
		if err := rows.Scan(&owner); err != nil {
			continue
		}
		owners = append(owners, owner)
	}
	_ = rows.Close()

	seen := make(map[string]struct{}, len(owners))
	extraPresets := make([]ModelOwnerPresetRow, 0)
	for _, owner := range owners {
		value := NormalizeModelOwnerValue(owner)
		if value == "" {
			continue
		}
		if seededDefaults && defaultOwnerLabels[value] != "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		label := defaultOwnerLabels[value]
		if label == "" {
			label = owner
		}
		extraPresets = append(extraPresets, ModelOwnerPresetRow{
			Value: value,
			Label: label,
		})
	}
	if len(extraPresets) > 0 {
		_ = insertOwnerPresetBatch(db, extraPresets, now)
	}
}

func insertDefaultModelConfigBatch(db *sql.DB, rows []ModelConfigRow, now string) {
	const paramsPerRow = 14
	batchSize := maxBatchParams / paramsPerRow
	const tuple = "(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"
	for start := 0; start < len(rows); start += batchSize {
		end := start + batchSize
		if end > len(rows) {
			end = len(rows)
		}
		batch := rows[start:end]
		var b strings.Builder
		b.WriteString(`INSERT INTO model_configs
			 (tenant_id, model_id, owned_by, description, enabled, input_modalities, output_modalities, pricing_mode, input_price_per_million, output_price_per_million, cached_price_per_million, price_per_call, source, updated_at)
			 VALUES `)
		args := make([]any, 0, len(batch)*paramsPerRow)
		for i, row := range batch {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(tuple)
			args = append(args,
				systemTenantID,
				row.ModelID,
				row.OwnedBy,
				row.Description,
				boolToInt(row.Enabled),
				encodeModelModalities(row.InputModalities),
				encodeModelModalities(row.OutputModalities),
				NormalizePricingMode(row.PricingMode),
				row.InputPricePerMillion,
				row.OutputPricePerMillion,
				row.CachedPricePerMillion,
				row.PricePerCall,
				row.Source,
				now,
			)
		}
		b.WriteString(" ON CONFLICT(tenant_id, model_id) DO NOTHING")
		if _, err := db.Exec(b.String(), args...); err != nil {
			log.Warnf("sqlite/modelconfig: seed model config batch [%d:%d]: %v", start, end, err)
		}
	}
}

func insertOwnerPresetBatch(db *sql.DB, presets []ModelOwnerPresetRow, now string) error {
	if len(presets) == 0 {
		return nil
	}
	const paramsPerRow = 4
	batchSize := maxBatchParams / paramsPerRow
	const tuple = "(?, ?, ?, '', 1, ?)"
	var firstErr error
	for start := 0; start < len(presets); start += batchSize {
		end := start + batchSize
		if end > len(presets) {
			end = len(presets)
		}
		batch := presets[start:end]
		var b strings.Builder
		b.WriteString(`INSERT INTO model_owner_presets (tenant_id, value, label, description, enabled, updated_at) VALUES `)
		args := make([]any, 0, len(batch)*paramsPerRow)
		for i, preset := range batch {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(tuple)
			args = append(args, systemTenantID, preset.Value, preset.Label, now)
		}
		b.WriteString(" ON CONFLICT(tenant_id, value) DO NOTHING")
		if _, err := db.Exec(b.String(), args...); err != nil {
			log.Warnf("sqlite/modelconfig: seed owner preset batch [%d:%d]: %v", start, end, err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

type legacyPricingRow struct {
	modelID, tenantID     string
	input, output, cached float64
}

// mergeLegacyPricingIntoModelConfigs folds the legacy price table into the
// system catalog on startup. The system tenant's legacy rows are its own prices
// and update its rows. Another tenant's legacy row only seeds a model the system
// catalog lacks: it used to overwrite the system price on every start, which made
// one tenant's own price the price of every tenant inheriting the system catalog.
func mergeLegacyPricingIntoModelConfigs(db *sql.DB) {
	rows, err := db.Query("SELECT model_id, input_price_per_million, output_price_per_million, cached_price_per_million, CAST(tenant_id AS TEXT) FROM model_pricing")
	if err != nil {
		log.Warnf("sqlite/modelconfig: load legacy pricing: %v", err)
		return
	}

	systemRows := make([]legacyPricingRow, 0)
	systemIndex := make(map[string]int)
	nonSystemRows := make([]legacyPricingRow, 0)
	nonSystemSeen := make(map[string]struct{})
	for rows.Next() {
		var row legacyPricingRow
		if err := rows.Scan(&row.modelID, &row.input, &row.output, &row.cached, &row.tenantID); err != nil {
			continue
		}
		row.modelID = strings.TrimSpace(row.modelID)
		if row.modelID == "" {
			continue
		}
		// Match the legacy row-by-row semantics without ORDER BY: system rows ran
		// DO UPDATE (last seen wins) and non-system rows ran DO NOTHING (first seen wins).
		// Deduplicating in Go also avoids PostgreSQL's "cannot affect row a second time".
		if strings.TrimSpace(row.tenantID) == systemTenantID {
			if idx, ok := systemIndex[row.modelID]; ok {
				systemRows[idx] = row
			} else {
				systemIndex[row.modelID] = len(systemRows)
				systemRows = append(systemRows, row)
			}
			continue
		}
		if _, ok := nonSystemSeen[row.modelID]; ok {
			continue
		}
		nonSystemSeen[row.modelID] = struct{}{}
		nonSystemRows = append(nonSystemRows, row)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		log.Warnf("sqlite/modelconfig: iterate legacy pricing: %v", err)
		return
	}
	_ = rows.Close()

	now := nowRFC3339()
	insertLegacyPricingBatch(db, systemRows, now, true)
	insertLegacyPricingBatch(db, nonSystemRows, now, false)
}

func insertLegacyPricingBatch(db *sql.DB, rows []legacyPricingRow, now string, updateOnConflict bool) {
	if len(rows) == 0 {
		return
	}
	const paramsPerRow = 6
	batchSize := maxBatchParams / paramsPerRow
	const tuple = "(?, ?, '', '', 1, 'token', ?, ?, ?, 0, 'legacy-pricing', ?)"
	conflictSQL := " ON CONFLICT(tenant_id, model_id) DO NOTHING"
	kind := "non-system"
	if updateOnConflict {
		conflictSQL = ` ON CONFLICT(tenant_id, model_id) DO UPDATE SET
		   pricing_mode = 'token',
		   input_price_per_million = excluded.input_price_per_million,
		   output_price_per_million = excluded.output_price_per_million,
		   cached_price_per_million = excluded.cached_price_per_million,
		   updated_at = excluded.updated_at`
		kind = "system"
	}
	for start := 0; start < len(rows); start += batchSize {
		end := start + batchSize
		if end > len(rows) {
			end = len(rows)
		}
		batch := rows[start:end]
		var b strings.Builder
		b.WriteString(`INSERT INTO model_configs
			 (tenant_id, model_id, owned_by, description, enabled, pricing_mode, input_price_per_million, output_price_per_million, cached_price_per_million, price_per_call, source, updated_at)
			 VALUES `)
		args := make([]any, 0, len(batch)*paramsPerRow)
		for i, row := range batch {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(tuple)
			args = append(args, systemTenantID, row.modelID, row.input, row.output, row.cached, now)
		}
		b.WriteString(conflictSQL)
		if _, err := db.Exec(b.String(), args...); err != nil {
			log.Warnf("sqlite/modelconfig: merge legacy pricing (%s) batch [%d:%d]: %v", kind, start, end, err)
		}
	}
}

func repairDefaultPerCallModelConfigRows(db *sql.DB) {
	defaults := defaultModelConfigRows()
	targets := make([]ModelConfigRow, 0)
	for _, row := range defaults {
		if NormalizePricingMode(row.PricingMode) != "call" || row.PricePerCall <= 0 {
			continue
		}
		targets = append(targets, row)
	}
	if len(targets) == 0 {
		return
	}
	now := nowRFC3339()
	// 11 bind parameters per model (3 SET CASE + 1 IN + 2 WHERE CASE, 2 each except IN) + 1 updated_at.
	batchSize := (maxBatchParams - 1) / 11
	for start := 0; start < len(targets); start += batchSize {
		end := start + batchSize
		if end > len(targets) {
			end = len(targets)
		}
		batch := targets[start:end]
		inPairs := make([]caseStringPair, 0, len(batch))
		outPairs := make([]caseStringPair, 0, len(batch))
		pricePairs := make([]caseFloatPair, 0, len(batch))
		ids := make([]any, 0, len(batch))
		for _, row := range batch {
			inPairs = append(inPairs, caseStringPair{modelID: row.ModelID, value: encodeModelModalities(row.InputModalities)})
			outPairs = append(outPairs, caseStringPair{modelID: row.ModelID, value: encodeModelModalities(row.OutputModalities)})
			pricePairs = append(pricePairs, caseFloatPair{modelID: row.ModelID, value: row.PricePerCall})
			ids = append(ids, row.ModelID)
		}
		setInSQL, setInArgs := buildStringCaseSQL("input_modalities", inPairs)
		setOutSQL, setOutArgs := buildStringCaseSQL("output_modalities", outPairs)
		setPriceSQL, setPriceArgs := buildFloatCaseSQL("price_per_call", pricePairs)
		whereInSQL, whereInArgs := buildStringCaseSQL("input_modalities", inPairs)
		whereOutSQL, whereOutArgs := buildStringCaseSQL("output_modalities", outPairs)

		query := `UPDATE model_configs
			 SET input_modalities = ` + setInSQL + `,
			     output_modalities = ` + setOutSQL + `,
			     pricing_mode = 'call',
			     input_price_per_million = 0,
			     output_price_per_million = 0,
			     cached_price_per_million = 0,
			     cache_read_price_per_million = 0,
			     cache_write_price_per_million = 0,
			     price_per_call = ` + setPriceSQL + `,
			     updated_at = ?
			 WHERE tenant_id = '00000000-0000-0000-0000-000000000001'
			   AND model_id IN (` + buildPlaceholders(len(batch)) + `)
			   AND source IN ('seed', 'openrouter', 'legacy-pricing')
			   AND (
			     pricing_mode != 'call'
			     OR input_price_per_million != 0
			     OR output_price_per_million != 0
			     OR cached_price_per_million != 0
			     OR cache_read_price_per_million != 0
			     OR cache_write_price_per_million != 0
			     OR price_per_call <= 0
			     OR input_modalities != ` + whereInSQL + `
			     OR output_modalities != ` + whereOutSQL + `
			   )`
		args := make([]any, 0, len(batch)*11+1)
		args = append(args, setInArgs...)
		args = append(args, setOutArgs...)
		args = append(args, setPriceArgs...)
		args = append(args, now)
		args = append(args, ids...)
		args = append(args, whereInArgs...)
		args = append(args, whereOutArgs...)
		if _, err := db.Exec(query, args...); err != nil {
			log.Warnf("sqlite/modelconfig: repair default per-call model config batch [%d:%d]: %v", start, end, err)
		}
	}
}
