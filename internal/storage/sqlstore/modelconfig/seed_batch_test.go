package modelconfig

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	_ "modernc.org/sqlite"
)

// countingConnector wraps a real driver (sqlite) or returns synthetic rows so
// we can count every Exec/Query round-trip issued by seedAndRepairModelConfigRows.
type countingConnector struct {
	mu      sync.Mutex
	queries []string
	pricing []syntheticPricingRow
	tenants []string
	owners  []string
	// existingMedia controls synthetic SELECT responses for tenant_media_seed.
	existingMedia []syntheticMediaRow
}

type syntheticPricingRow struct {
	modelID               string
	input, output, cached float64
	tenantID              string
}

type syntheticMediaRow struct {
	tenantID, modelID, ownedBy string
	isFamily                   int
}

func (c *countingConnector) Connect(context.Context) (driver.Conn, error) {
	return &countingConn{parent: c}, nil
}

func (c *countingConnector) Driver() driver.Driver { return countingDriver{} }

func (c *countingConnector) record(query string) {
	c.mu.Lock()
	c.queries = append(c.queries, query)
	c.mu.Unlock()
}

func (c *countingConnector) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.queries)
}

func (c *countingConnector) reset() {
	c.mu.Lock()
	c.queries = nil
	c.mu.Unlock()
}

var errCountingLegacyCall = errors.New("unexpected legacy driver call")

type countingDriver struct{}

func (countingDriver) Open(string) (driver.Conn, error) { return nil, errCountingLegacyCall }

type countingConn struct {
	parent *countingConnector
}

func (c *countingConn) Prepare(string) (driver.Stmt, error) { return nil, errCountingLegacyCall }
func (c *countingConn) Close() error                        { return nil }
func (c *countingConn) Begin() (driver.Tx, error)           { return nil, errCountingLegacyCall }

func (c *countingConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.parent.record(query)
	return driver.RowsAffected(0), nil
}

func (c *countingConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.parent.record(query)
	q := strings.ToLower(query)
	switch {
	case strings.Contains(q, "from model_pricing"):
		rows := make([][]driver.Value, 0, len(c.parent.pricing))
		for _, r := range c.parent.pricing {
			rows = append(rows, []driver.Value{r.modelID, r.input, r.output, r.cached, r.tenantID})
		}
		return &sliceRows{
			cols: []string{"model_id", "input_price_per_million", "output_price_per_million", "cached_price_per_million", "tenant_id"},
			data: rows,
		}, nil
	case strings.Contains(q, "select distinct owned_by from model_configs"):
		rows := make([][]driver.Value, 0, len(c.parent.owners))
		for _, o := range c.parent.owners {
			rows = append(rows, []driver.Value{o})
		}
		return &sliceRows{cols: []string{"owned_by"}, data: rows}, nil
	case strings.Contains(q, "select distinct tenant_id from model_configs"):
		rows := make([][]driver.Value, 0, len(c.parent.tenants))
		for _, tid := range c.parent.tenants {
			rows = append(rows, []driver.Value{tid})
		}
		return &sliceRows{cols: []string{"tenant_id"}, data: rows}, nil
	case strings.Contains(q, "select 1 from model_configs"):
		// Legacy tenantUsesMediaModelFamily: pretend every tenant already uses the family.
		return &sliceRows{cols: []string{"one"}, data: [][]driver.Value{{int64(1)}}}, nil
	case strings.Contains(q, "select owned_by from model_configs"):
		// Legacy tenantMediaModelOwner: return empty so fallback owner is used.
		return &sliceRows{cols: []string{"owned_by"}}, nil
	case strings.Contains(q, "select tenant_id, model_id, owned_by"):
		rows := make([][]driver.Value, 0, len(c.parent.existingMedia))
		for _, r := range c.parent.existingMedia {
			rows = append(rows, []driver.Value{r.tenantID, r.modelID, r.ownedBy, int64(r.isFamily)})
		}
		return &sliceRows{cols: []string{"tenant_id", "model_id", "owned_by", "is_family"}, data: rows}, nil
	default:
		return &sliceRows{cols: []string{"id"}}, nil
	}
}

type sliceRows struct {
	cols []string
	data [][]driver.Value
	idx  int
}

func (r *sliceRows) Columns() []string { return r.cols }
func (r *sliceRows) Close() error      { return nil }
func (r *sliceRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}

// Legacy row-by-row implementations preserved verbatim for differential testing
// and before/after statement counting.
func legacySeedAndRepairModelConfigRows(db *sql.DB) {
	legacySeedDefaultModelConfigRows(db)
	legacyMergeLegacyPricingIntoModelConfigs(db)
	legacyRepairDefaultPerCallModelConfigRows(db)
	legacyRepairMediaGenerationModelConfigRows(db)
	legacySeedMediaGenerationModelsForTenants(db)
}

func legacySeedDefaultModelConfigRows(db *sql.DB) {
	now := nowRFC3339()
	for _, row := range defaultModelConfigRows() {
		_, _ = db.Exec(
			`INSERT OR IGNORE INTO model_configs
			 (tenant_id, model_id, owned_by, description, enabled, input_modalities, output_modalities, pricing_mode, input_price_per_million, output_price_per_million, cached_price_per_million, price_per_call, source, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			systemTenantID, row.ModelID, row.OwnedBy, row.Description, boolToInt(row.Enabled),
			encodeModelModalities(row.InputModalities), encodeModelModalities(row.OutputModalities),
			NormalizePricingMode(row.PricingMode), row.InputPricePerMillion, row.OutputPricePerMillion,
			row.CachedPricePerMillion, row.PricePerCall, row.Source, now,
		)
	}
	for value, label := range defaultOwnerLabels {
		_, _ = db.Exec(
			`INSERT OR IGNORE INTO model_owner_presets (tenant_id, value, label, description, enabled, updated_at)
			 VALUES (?, ?, ?, '', 1, ?)`,
			systemTenantID, value, label, now,
		)
	}
	rows, err := db.Query("SELECT DISTINCT owned_by FROM model_configs WHERE tenant_id = '00000000-0000-0000-0000-000000000001' AND owned_by != ''")
	if err != nil {
		return
	}
	var owners []string
	for rows.Next() {
		var owner string
		if rows.Scan(&owner) == nil {
			owners = append(owners, owner)
		}
	}
	_ = rows.Close()
	for _, owner := range owners {
		value := NormalizeModelOwnerValue(owner)
		if value == "" {
			continue
		}
		label := defaultOwnerLabels[value]
		if label == "" {
			label = owner
		}
		_, _ = db.Exec(
			`INSERT OR IGNORE INTO model_owner_presets (tenant_id, value, label, description, enabled, updated_at)
			 VALUES (?, ?, ?, '', 1, ?)`,
			systemTenantID, value, label, now,
		)
	}
}

func legacyMergeLegacyPricingIntoModelConfigs(db *sql.DB) {
	rows, err := db.Query("SELECT model_id, input_price_per_million, output_price_per_million, cached_price_per_million, CAST(tenant_id AS TEXT) FROM model_pricing")
	if err != nil {
		return
	}
	type legacyPricingRow struct {
		modelID, tenantID     string
		input, output, cached float64
	}
	var legacyRows []legacyPricingRow
	for rows.Next() {
		var row legacyPricingRow
		if rows.Scan(&row.modelID, &row.input, &row.output, &row.cached, &row.tenantID) != nil {
			continue
		}
		row.modelID = strings.TrimSpace(row.modelID)
		if row.modelID == "" {
			continue
		}
		legacyRows = append(legacyRows, row)
	}
	_ = rows.Close()
	now := nowRFC3339()
	for _, row := range legacyRows {
		onConflict := `DO UPDATE SET pricing_mode = 'token', input_price_per_million = excluded.input_price_per_million,
			   output_price_per_million = excluded.output_price_per_million,
			   cached_price_per_million = excluded.cached_price_per_million, updated_at = excluded.updated_at`
		if strings.TrimSpace(row.tenantID) != systemTenantID {
			onConflict = `DO NOTHING`
		}
		_, _ = db.Exec(`INSERT INTO model_configs
			 (tenant_id, model_id, owned_by, description, enabled, pricing_mode, input_price_per_million, output_price_per_million, cached_price_per_million, price_per_call, source, updated_at)
			 VALUES (?, ?, '', '', 1, 'token', ?, ?, ?, 0, 'legacy-pricing', ?)
			 ON CONFLICT(tenant_id, model_id) `+onConflict,
			systemTenantID, row.modelID, row.input, row.output, row.cached, now)
	}
}

func legacyRepairDefaultPerCallModelConfigRows(db *sql.DB) {
	now := nowRFC3339()
	for _, row := range defaultModelConfigRows() {
		if NormalizePricingMode(row.PricingMode) != "call" || row.PricePerCall <= 0 {
			continue
		}
		inputModalities := encodeModelModalities(row.InputModalities)
		outputModalities := encodeModelModalities(row.OutputModalities)
		_, _ = db.Exec(
			`UPDATE model_configs
			 SET input_modalities = ?,
			     output_modalities = ?,
			     pricing_mode = 'call',
			     input_price_per_million = 0,
			     output_price_per_million = 0,
			     cached_price_per_million = 0,
			     cache_read_price_per_million = 0,
			     cache_write_price_per_million = 0,
			     price_per_call = ?,
			     updated_at = ?
			 WHERE tenant_id = '00000000-0000-0000-0000-000000000001' AND model_id = ?
			   AND source IN ('seed', 'openrouter', 'legacy-pricing')
			   AND (
			     pricing_mode != 'call'
			     OR input_price_per_million != 0
			     OR output_price_per_million != 0
			     OR cached_price_per_million != 0
			     OR cache_read_price_per_million != 0
			     OR cache_write_price_per_million != 0
			     OR price_per_call <= 0
			     OR input_modalities != ?
			     OR output_modalities != ?
			   )`,
			inputModalities, outputModalities, row.PricePerCall, now, row.ModelID, inputModalities, outputModalities,
		)
	}
}

func legacyRepairMediaGenerationModelConfigRows(db *sql.DB) {
	now := nowRFC3339()
	for _, row := range defaultModelConfigRows() {
		if !isMediaGenerationModel(row.ModelID) {
			continue
		}
		_, _ = db.Exec(
			`UPDATE model_configs
			 SET source = 'seed',
			     pricing_mode = 'call',
			     input_modalities = ?,
			     output_modalities = ?,
			     owned_by = CASE WHEN owned_by = '' THEN ? ELSE owned_by END,
			     display_name = CASE WHEN display_name = '' THEN ? ELSE display_name END,
			     updated_at = ?
			 WHERE model_id = ? AND source = 'legacy-pricing'`,
			encodeModelModalities(row.InputModalities), encodeModelModalities(row.OutputModalities),
			row.OwnedBy, row.DisplayName, now, row.ModelID,
		)
	}
}

func legacySeedMediaGenerationModelsForTenants(db *sql.DB) {
	rows, err := db.Query(`SELECT DISTINCT tenant_id FROM model_configs WHERE tenant_id IS NOT NULL`)
	if err != nil {
		return
	}
	var tenants []string
	for rows.Next() {
		var tid string
		if rows.Scan(&tid) == nil {
			if trimmed := strings.TrimSpace(tid); trimmed != "" {
				tenants = append(tenants, trimmed)
			}
		}
	}
	_ = rows.Close()
	if len(tenants) == 0 {
		return
	}
	now := nowRFC3339()
	for _, row := range defaultModelConfigRows() {
		if !isMediaGenerationModel(row.ModelID) {
			continue
		}
		for _, tenantID := range tenants {
			if tenantID != systemTenantID {
				prefix := mediaModelFamilyPrefix(row.ModelID)
				if prefix == "" {
					continue
				}
				var present int
				if db.QueryRow(`SELECT 1 FROM model_configs WHERE tenant_id = ? AND model_id LIKE ? AND model_id != ? LIMIT 1`,
					tenantID, prefix+"%", row.ModelID).Scan(&present) != nil {
					continue
				}
			}
			ownedBy := row.OwnedBy
			if prefix := mediaModelFamilyPrefix(row.ModelID); prefix != "" {
				var custom string
				if db.QueryRow(`SELECT owned_by FROM model_configs WHERE tenant_id = ? AND model_id LIKE ? AND model_id != ? AND owned_by != '' AND owned_by != ? ORDER BY model_id DESC LIMIT 1`,
					tenantID, prefix+"%", row.ModelID, row.OwnedBy).Scan(&custom) == nil && strings.TrimSpace(custom) != "" {
					ownedBy = strings.TrimSpace(custom)
				}
			}
			_, _ = db.Exec(
				`INSERT OR IGNORE INTO model_configs
				 (tenant_id, model_id, owned_by, display_name, description, enabled, input_modalities, output_modalities, pricing_mode, input_price_per_million, output_price_per_million, cached_price_per_million, price_per_call, source, updated_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, 0, ?, ?, ?)`,
				tenantID, row.ModelID, ownedBy, row.DisplayName, row.Description,
				boolToInt(row.Enabled), encodeModelModalities(row.InputModalities), encodeModelModalities(row.OutputModalities),
				NormalizePricingMode(row.PricingMode), row.PricePerCall, row.Source, now,
			)
		}
	}
}

func makeSyntheticConnector() *countingConnector {
	tenants := []string{
		systemTenantID,
		"11111111-1111-1111-1111-111111111101",
		"11111111-1111-1111-1111-111111111102",
		"11111111-1111-1111-1111-111111111103",
		"11111111-1111-1111-1111-111111111104",
	}
	pricing := make([]syntheticPricingRow, 0, 1000)
	for i := 0; i < 1000; i++ {
		tid := systemTenantID
		if i%2 == 1 {
			tid = tenants[1+(i%4)]
		}
		pricing = append(pricing, syntheticPricingRow{
			modelID:  "legacy-model-" + string(rune('a'+(i%26))) + "-" + intToStr(i),
			input:    float64(i%10) + 0.5,
			output:   float64(i%20) + 1.5,
			cached:   float64(i%5) + 0.1,
			tenantID: tid,
		})
	}
	existingMedia := make([]syntheticMediaRow, 0, len(tenants))
	for _, tid := range tenants {
		existingMedia = append(existingMedia,
			syntheticMediaRow{tenantID: tid, modelID: "gpt-image-2", ownedBy: "codex", isFamily: 1},
			syntheticMediaRow{tenantID: tid, modelID: "grok-imagine-image", ownedBy: "grok", isFamily: 1},
			syntheticMediaRow{tenantID: tid, modelID: "image-01", ownedBy: "minimax", isFamily: 1},
		)
	}
	owners := []string{"openai", "anthropic", "google", "codex", "grok", "minimax", "custom-alpha", "custom-beta"}
	return &countingConnector{
		pricing:       pricing,
		tenants:       tenants,
		owners:        owners,
		existingMedia: existingMedia,
	}
}

func intToStr(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func TestSeedAndRepairStatementCount(t *testing.T) {
	conn := makeSyntheticConnector()
	db := sql.OpenDB(conn)
	t.Cleanup(func() { _ = db.Close() })

	defaults := defaultModelConfigRows()
	mediaCount := 0
	perCallCount := 0
	for _, r := range defaults {
		if isMediaGenerationModel(r.ModelID) {
			mediaCount++
		}
		if NormalizePricingMode(r.PricingMode) == "call" && r.PricePerCall > 0 {
			perCallCount++
		}
	}

	conn.reset()
	legacySeedAndRepairModelConfigRows(db)
	legacyCount := conn.count()

	conn.reset()
	seedAndRepairModelConfigRows(db)
	newCount := conn.count()

	t.Logf("defaults=%d perCall=%d media=%d pricing=%d tenants=%d legacyStmts=%d newStmts=%d",
		len(defaults), perCallCount, mediaCount, len(conn.pricing), len(conn.tenants), legacyCount, newCount)

	if newCount > 60 {
		t.Fatalf("seedAndRepairModelConfigRows issued %d statements, want <= 60 (legacy=%d)", newCount, legacyCount)
	}
}

type dumpedModelConfig struct {
	TenantID              string
	ModelID               string
	OwnedBy               string
	DisplayName           string
	Description           string
	Enabled               int
	InputModalities       string
	OutputModalities      string
	ContextLength         int
	MaxCompletionTokens   int
	SupportedParameters   string
	Reasoning             string
	KnowledgeCutoff       string
	PricingMode           string
	InputPricePerMillion  float64
	OutputPricePerMillion float64
	CachedPricePerMillion float64
	CacheReadPrice        float64
	CacheWritePrice       float64
	PricePerCall          float64
	Source                string
	UpdatedAt             string
}

type dumpedOwnerPreset struct {
	TenantID    string
	Value       string
	Label       string
	Description string
	Enabled     int
	UpdatedAt   string
}

func createSQLitePricingAndConfigSchema(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(createModelConfigTablesSQL); err != nil {
		t.Fatalf("create model config tables: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS model_pricing (
		tenant_id                     TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001',
		model_id                      TEXT NOT NULL,
		input_price_per_million       REAL NOT NULL DEFAULT 0,
		output_price_per_million      REAL NOT NULL DEFAULT 0,
		cached_price_per_million      REAL NOT NULL DEFAULT 0,
		cache_read_price_per_million  REAL NOT NULL DEFAULT 0,
		cache_write_price_per_million REAL NOT NULL DEFAULT 0,
		updated_at                    DATETIME NOT NULL,
		PRIMARY KEY (tenant_id, model_id)
	)`); err != nil {
		t.Fatalf("create model_pricing: %v", err)
	}
}

func seedDifferentialFixture(t *testing.T, db *sql.DB) {
	t.Helper()
	const (
		tA = "11111111-1111-1111-1111-111111111101"
		tB = "22222222-2222-2222-2222-222222222202"
		tC = "33333333-3333-3333-3333-333333333303"
		tD = "44444444-4444-4444-4444-444444444404"
		ts = "2026-01-01T00:00:00Z"
	)
	configRows := []struct {
		tenantID, modelID, ownedBy, displayName, description string
		enabled                                              int
		inMod, outMod, pricingMode                           string
		inP, outP, cachedP, crP, cwP, callP                  float64
		source                                               string
	}{
		// Admin-edited user row (must not be overwritten by repair or media seed).
		{systemTenantID, "gpt-image-2", "admin-owner", "Admin Image", "custom desc", 0, `["text"]`, `["image"]`, "token", 12, 34, 5, 1, 2, 0.99, "user"},
		// Legacy-pricing media row missing owned_by and display_name.
		{systemTenantID, "grok-imagine-image", "", "", "legacy grok", 1, "", "", "token", 1, 2, 0, 0, 0, 0, "legacy-pricing"},
		// Seed per-call row with wrong pricing_mode & stale token prices.
		{systemTenantID, "grok-imagine-video-1.5", "grok", "Grok Video", "stale", 1, "", "", "token", 3, 4, 1, 0.5, 0.25, 0, "seed"},
		// OpenRouter per-call row with zero call price.
		{systemTenantID, "gpt-image-2.5-flare", "openai", "Flare", "or", 1, `["text"]`, `["image"]`, "call", 0, 0, 0, 0, 0, 0, "openrouter"},
		// Custom owner row (should produce owner preset).
		{systemTenantID, "custom-chat-1", "My Custom Vendor", "Custom Chat", "desc", 1, `["text"]`, `["text"]`, "token", 1, 1, 0, 0, 0, 0, "user"},
		// Tenant A: retargeted gpt-image-2 to codex alongside default gpt-image-1.
		{tA, "gpt-image-1", "openai", "", "", 1, "", "", "call", 0, 0, 0, 0, 0, 0.04, "seed"},
		{tA, "gpt-image-2", "codex", "", "", 1, "", "", "call", 0, 0, 0, 0, 0, 0.08, "seed"},
		// Tenant A: operator override on gpt-image-2.5-sunburst (must survive).
		{tA, "gpt-image-2.5-sunburst", "operator-x", "My Sunburst", "kept", 0, `["text"]`, `["image"]`, "call", 0, 0, 0, 0, 0, 9.5, "user"},
		// Tenant B: uses grok-imagine-image as legacy-pricing missing owner/display_name.
		{tB, "grok-imagine-image", "", "", "tb grok", 1, "", "", "token", 2, 3, 0, 0, 0, 0, "legacy-pricing"},
		// Tenant C: only uses chat models (no media family rows should be added).
		{tC, "gpt-5.5", "openai", "GPT", "", 1, "", "", "token", 1, 2, 0, 0, 0, 0, "seed"},
		// Tenant D: uses image- family on default owner.
		{tD, "image-01", "minimax", "", "", 1, "", "", "call", 0, 0, 0, 0, 0, 0.02, "seed"},
	}
	for _, r := range configRows {
		if _, err := db.Exec(`INSERT INTO model_configs
			(tenant_id, model_id, owned_by, display_name, description, enabled, input_modalities, output_modalities, pricing_mode, input_price_per_million, output_price_per_million, cached_price_per_million, cache_read_price_per_million, cache_write_price_per_million, price_per_call, source, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.tenantID, r.modelID, r.ownedBy, r.displayName, r.description, r.enabled, r.inMod, r.outMod, r.pricingMode, r.inP, r.outP, r.cachedP, r.crP, r.cwP, r.callP, r.source, ts,
		); err != nil {
			t.Fatalf("seed model_configs %s/%s: %v", r.tenantID, r.modelID, err)
		}
	}
	if _, err := db.Exec(`INSERT INTO model_owner_presets (tenant_id, value, label, description, enabled, updated_at)
		VALUES (?, 'openai', 'Custom OpenAI Label', 'edited', 0, ?)`, systemTenantID, ts); err != nil {
		t.Fatalf("seed owner preset: %v", err)
	}
	pricingRows := []struct {
		tenantID, modelID     string
		input, output, cached float64
	}{
		// System pricing overrides existing catalog row (but keeps owner/enabled/source).
		{systemTenantID, "gpt-5.5", 7.5, 22.5, 0.75},
		// System pricing adds brand-new model.
		{systemTenantID, "legacy-sys-only", 1.25, 2.5, 0.1},
		// Non-system pricing for a model that system ALSO prices: system wins.
		{tA, "gpt-5.5", 99, 99, 99},
		// Non-system pricing for a model absent from catalog: seeds system catalog once.
		{tB, "legacy-tenant-only", 3.5, 4.5, 0.25},
		// Blank model_id must be ignored.
		{systemTenantID, "   ", 1, 1, 1},
		// Non-system pricing for an existing user model: must NOT overwrite admin price.
		{tC, "custom-chat-1", 88, 88, 88},
		// System pricing for legacy-pricing media row (before media repair promotes it).
		{systemTenantID, "grok-imagine-image", 4.0, 8.0, 0.4},
		// Duplicate trimmed model_id within system tenant (different prices, both orders).
		{systemTenantID, "trimmed-dup", 5.0, 6.0, 0.5},
		{systemTenantID, " trimmed-dup ", 7.5, 9.5, 0.75},
		{systemTenantID, " trimmed-rev ", 11.0, 12.0, 1.1},
		{systemTenantID, "trimmed-rev", 13.0, 14.0, 1.3},
		// Tab-wrapped model_id (TrimSpace trims tabs; SQL TRIM only trims ASCII spaces).
		{systemTenantID, "\ttrimmed-tab\t", 2.5, 3.5, 0.2},
		// Two non-system tenants racing on the same catalog-missing model: tB is
		// inserted first with a larger UUID than tA, so insertion order and UUID
		// order disagree.
		{tB, "legacy-race-model", 3.0, 6.0, 0.3},
		{tA, "legacy-race-model", 9.0, 18.0, 0.9},
	}
	for _, r := range pricingRows {
		if _, err := db.Exec(`INSERT INTO model_pricing
			(tenant_id, model_id, input_price_per_million, output_price_per_million, cached_price_per_million, updated_at)
			VALUES (?, ?, ?, ?, ?, ?)`,
			r.tenantID, r.modelID, r.input, r.output, r.cached, ts,
		); err != nil {
			t.Fatalf("seed model_pricing %s/%s: %v", r.tenantID, r.modelID, err)
		}
	}
}

func dumpModelConfigsAndPresets(t *testing.T, db *sql.DB, normalizeUpdatedAt bool) ([]dumpedModelConfig, []dumpedOwnerPreset) {
	t.Helper()
	rows, err := db.Query(`SELECT CAST(tenant_id AS TEXT), model_id, owned_by, display_name, description, enabled,
		input_modalities, output_modalities, context_length, max_completion_tokens, supported_parameters,
		reasoning, knowledge_cutoff, pricing_mode, input_price_per_million, output_price_per_million,
		cached_price_per_million, cache_read_price_per_million, cache_write_price_per_million,
		price_per_call, source, CAST(updated_at AS TEXT)
		FROM model_configs ORDER BY tenant_id, model_id`)
	if err != nil {
		t.Fatalf("dump model_configs: %v", err)
	}
	defer rows.Close()
	var configs []dumpedModelConfig
	for rows.Next() {
		var r dumpedModelConfig
		if err := rows.Scan(&r.TenantID, &r.ModelID, &r.OwnedBy, &r.DisplayName, &r.Description, &r.Enabled,
			&r.InputModalities, &r.OutputModalities, &r.ContextLength, &r.MaxCompletionTokens, &r.SupportedParameters,
			&r.Reasoning, &r.KnowledgeCutoff, &r.PricingMode, &r.InputPricePerMillion, &r.OutputPricePerMillion,
			&r.CachedPricePerMillion, &r.CacheReadPrice, &r.CacheWritePrice, &r.PricePerCall, &r.Source, &r.UpdatedAt); err != nil {
			t.Fatalf("scan model_configs: %v", err)
		}
		if normalizeUpdatedAt && r.UpdatedAt != "2026-01-01T00:00:00Z" && !strings.HasPrefix(r.UpdatedAt, "2026-01-01") {
			r.UpdatedAt = "<now>"
		}
		configs = append(configs, r)
	}

	pRows, err := db.Query(`SELECT CAST(tenant_id AS TEXT), value, label, description, enabled, CAST(updated_at AS TEXT)
		FROM model_owner_presets ORDER BY tenant_id, value`)
	if err != nil {
		t.Fatalf("dump model_owner_presets: %v", err)
	}
	defer pRows.Close()
	var presets []dumpedOwnerPreset
	for pRows.Next() {
		var p dumpedOwnerPreset
		if err := pRows.Scan(&p.TenantID, &p.Value, &p.Label, &p.Description, &p.Enabled, &p.UpdatedAt); err != nil {
			t.Fatalf("scan model_owner_presets: %v", err)
		}
		if normalizeUpdatedAt && p.UpdatedAt != "2026-01-01T00:00:00Z" && !strings.HasPrefix(p.UpdatedAt, "2026-01-01") {
			p.UpdatedAt = "<now>"
		}
		presets = append(presets, p)
	}
	sort.Slice(configs, func(i, j int) bool {
		if configs[i].TenantID != configs[j].TenantID {
			return configs[i].TenantID < configs[j].TenantID
		}
		return configs[i].ModelID < configs[j].ModelID
	})
	return configs, presets
}

func TestSeedAndRepairMatchesLegacySQLite(t *testing.T) {
	open := func() *sql.DB {
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		createSQLitePricingAndConfigSchema(t, db)
		seedDifferentialFixture(t, db)
		return db
	}

	legacyDB := open()
	newDB := open()

	legacySeedAndRepairModelConfigRows(legacyDB)
	seedAndRepairModelConfigRows(newDB)

	wantCfg, wantPre := dumpModelConfigsAndPresets(t, legacyDB, true)
	gotCfg, gotPre := dumpModelConfigsAndPresets(t, newDB, true)

	if !reflect.DeepEqual(gotCfg, wantCfg) {
		diffConfigs(t, wantCfg, gotCfg)
	}
	if !reflect.DeepEqual(gotPre, wantPre) {
		t.Fatalf("owner presets mismatch:\nwant (%d): %+v\ngot  (%d): %+v", len(wantPre), wantPre, len(gotPre), gotPre)
	}

	// Simulate pricing table changes and restart.
	for _, db := range []*sql.DB{legacyDB, newDB} {
		if _, err := db.Exec(`UPDATE model_pricing SET input_price_per_million = 11.25, output_price_per_million = 33.75 WHERE tenant_id = ? AND model_id = 'gpt-5.5'`, systemTenantID); err != nil {
			t.Fatalf("update pricing: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO model_pricing (tenant_id, model_id, input_price_per_million, output_price_per_million, cached_price_per_million, updated_at)
			VALUES (?, 'new-after-restart', 2.0, 4.0, 0.2, '2026-01-02T00:00:00Z')`, systemTenantID); err != nil {
			t.Fatalf("insert pricing: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO model_pricing (tenant_id, model_id, input_price_per_million, output_price_per_million, cached_price_per_million, updated_at)
			VALUES ('11111111-1111-1111-1111-111111111101', 'legacy-sys-only', 999, 999, 999, '2026-01-02T00:00:00Z')`); err != nil {
			t.Fatalf("insert tenant pricing: %v", err)
		}
	}

	legacySeedAndRepairModelConfigRows(legacyDB)
	seedAndRepairModelConfigRows(newDB)

	wantCfg, wantPre = dumpModelConfigsAndPresets(t, legacyDB, true)
	gotCfg, gotPre = dumpModelConfigsAndPresets(t, newDB, true)
	if !reflect.DeepEqual(gotCfg, wantCfg) {
		diffConfigs(t, wantCfg, gotCfg)
	}
	if !reflect.DeepEqual(gotPre, wantPre) {
		t.Fatalf("owner presets after restart mismatch:\nwant: %+v\ngot:  %+v", wantPre, gotPre)
	}

	// Idempotent restart: repeating seedAndRepairModelConfigRows leaves every business field unchanged.
	seedAndRepairModelConfigRows(newDB)
	gotCfg2, gotPre2 := dumpModelConfigsAndPresets(t, newDB, true)
	if !reflect.DeepEqual(gotCfg2, gotCfg) {
		diffConfigs(t, gotCfg, gotCfg2)
	}
	if !reflect.DeepEqual(gotPre2, gotPre) {
		t.Fatalf("owner presets after second restart changed:\nwant: %+v\ngot:  %+v", gotPre, gotPre2)
	}
}

func diffConfigs(t *testing.T, want, got []dumpedModelConfig) {
	t.Helper()
	wantMap := make(map[string]dumpedModelConfig, len(want))
	for _, r := range want {
		wantMap[r.TenantID+"|"+r.ModelID] = r
	}
	gotMap := make(map[string]dumpedModelConfig, len(got))
	for _, r := range got {
		gotMap[r.TenantID+"|"+r.ModelID] = r
	}
	for k, w := range wantMap {
		g, ok := gotMap[k]
		if !ok {
			t.Errorf("missing row %s: want %+v", k, w)
			continue
		}
		if g != w {
			t.Errorf("row %s mismatch:\nwant: %+v\ngot:  %+v", k, w, g)
		}
	}
	for k, g := range gotMap {
		if _, ok := wantMap[k]; !ok {
			t.Errorf("unexpected extra row %s: got %+v", k, g)
		}
	}
	t.FailNow()
}
