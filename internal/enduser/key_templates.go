package enduser

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
)

// 门户用户给自己的 Key 建的权限模板：一套子额度、按模型规则与倍率，几把 Key 共用。它和管理员的
// 权限模板（api_key_permission_profiles）是两回事：那个决定账号能用多少，这个只在账号的
// 额度之内分给各把 Key。
//
// 模板的值直接写进跟随它的 Key，网关按 Key 自己的值执行，不需要知道模板的存在；改模板就在
// 同一事务里把新值写给它们。账号降额时模板和 Key 一起压低（sqlapikey.CapKeyTemplatesTx）。

const (
	// MaxKeyTemplates 是一个账号最多能有的模板数。
	MaxKeyTemplates          = 20
	maxKeyTemplateNameLength = 60
)

// KeyTemplate 是账号自己的一个 Key 权限模板。
type KeyTemplate struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	QuotaLimits quota.Matrix      `json:"quota-limits"`
	ModelRules  []quota.ModelRule `json:"model-rules"`
	// Pricing 是跟着它的 Key 的倍率（owner_rate.go），没有就是跟账号一样。
	Pricing quota.Pricing `json:"pricing,omitzero"`
	// KeyIDs 是跟着它的 Key。
	KeyIDs    []string `json:"key_ids"`
	Version   int64    `json:"version"`
	CreatedAt string   `json:"created_at"`
	UpdatedAt string   `json:"updated_at"`
}

// KeyTemplateInput 是模板的全部内容；没写的额度就是不限。
type KeyTemplateInput struct {
	Name        string
	QuotaLimits *quota.MatrixPatch
	ModelRules  []quota.ModelRule
	// Pricing 为 nil 时保持原来的：不认识倍率的旧面板不会把它清掉。
	Pricing *quota.Pricing
}

const keyTemplateColumns = `id, name, policy, pricing, version, created_at, updated_at`

func scanKeyTemplate(scan func(...any) error) (KeyTemplate, error) {
	var t KeyTemplate
	var policyJSON, pricingJSON string
	if err := scan(&t.ID, &t.Name, &policyJSON, &pricingJSON, &t.Version, &t.CreatedAt, &t.UpdatedAt); err != nil {
		return t, err
	}
	policy := decodeAccountPolicy(t.ID, policyJSON)
	t.QuotaLimits, t.ModelRules, t.KeyIDs = policy.Limits, nonNilRules(policy.ModelRules), []string{}
	t.Pricing = decodePricing("key template", t.ID, pricingJSON)
	return t, nil
}

// ListKeyTemplates 按名称列出账号的模板。
func (s *Service) ListKeyTemplates(ctx context.Context, tenantID, endUserID string) ([]KeyTemplate, error) {
	if err := errors.Join(requireUUID(tenantID), requireUUID(endUserID)); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+keyTemplateColumns+` FROM portal_key_templates
		WHERE tenant_id = ? AND end_user_id = ? ORDER BY LOWER(name), id`, tenantID, endUserID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]KeyTemplate, 0)
	at := map[string]int{}
	for rows.Next() {
		template, err := scanKeyTemplate(rows.Scan)
		if err != nil {
			return nil, err
		}
		at[template.ID] = len(out)
		out = append(out, template)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	followed, err := s.followedTemplates(ctx, tenantID, endUserID)
	if err != nil {
		return nil, err
	}
	for keyID, template := range followed {
		if i, ok := at[template.ID]; ok {
			out[i].KeyIDs = append(out[i].KeyIDs, keyID)
		}
	}
	return out, nil
}

type followedTemplate struct{ ID, Name string }

// followedTemplates 按 Key 的 id 给出它跟着的模板，没有跟随的不在里面。
func (s *Service) followedTemplates(ctx context.Context, tenantID, endUserID string) (map[string]followedTemplate, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT k.id, t.id, t.name
		FROM portal_key_templates t
		JOIN portal_key_template_keys b ON b.template_id = t.id
		JOIN api_keys k ON k.id = b.key_id AND k.tenant_id = t.tenant_id AND k.end_user_id = t.end_user_id
		WHERE t.tenant_id = ? AND t.end_user_id = ? AND k.key NOT LIKE 'sk-deleted-%'`, tenantID, endUserID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]followedTemplate{}
	for rows.Next() {
		var keyID string
		var template followedTemplate
		if err := rows.Scan(&keyID, &template.ID, &template.Name); err != nil {
			return nil, err
		}
		out[keyID] = template
	}
	return out, rows.Err()
}

// templateFollowersTx 是跟着一个模板的 Key 的 id。
func templateFollowersTx(ctx context.Context, tx *sql.Tx, tenantID, endUserID, templateID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT k.id FROM portal_key_template_keys b
		JOIN api_keys k ON k.id = b.key_id
		WHERE b.template_id = ? AND k.tenant_id = ? AND k.end_user_id = ? AND k.key NOT LIKE 'sk-deleted-%'`, templateID, tenantID, endUserID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// CreateKeyTemplate 新建一个模板，还没有 Key 跟着它。
func (s *Service) CreateKeyTemplate(ctx context.Context, tenantID, endUserID string, input KeyTemplateInput) (KeyTemplate, error) {
	return s.saveKeyTemplate(ctx, tenantID, endUserID, "", 0, input)
}

// UpdateKeyTemplate 整体替换模板的内容，并把新的值写给跟着它的 Key。version 是调用方看到
// 的版本，已经被别处改过就返回 ErrTemplateChanged。
func (s *Service) UpdateKeyTemplate(ctx context.Context, tenantID, endUserID, templateID string, version int64, input KeyTemplateInput) (KeyTemplate, error) {
	if err := requireUUID(templateID); err != nil {
		return KeyTemplate{}, err
	}
	return s.saveKeyTemplate(ctx, tenantID, endUserID, templateID, version, input)
}

func (s *Service) saveKeyTemplate(ctx context.Context, tenantID, endUserID, templateID string, version int64, input KeyTemplateInput) (KeyTemplate, error) {
	if err := errors.Join(requireUUID(tenantID), requireUUID(endUserID)); err != nil {
		return KeyTemplate{}, err
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || len([]rune(name)) > maxKeyTemplateNameLength {
		return KeyTemplate{}, fmt.Errorf("%w: a key template name has 1 to %d characters", ErrValidation, maxKeyTemplateNameLength)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return KeyTemplate{}, err
	}
	defer func() { _ = tx.Rollback() }()
	// 锁住账号行：账号降额、改 Key 与改模板都先拿这把锁，三者不会交错。
	account, err := effectiveAccountTx(ctx, tx, tenantID, endUserID, true)
	if err != nil {
		return KeyTemplate{}, err
	}
	matrix, policy, err := planKeyQuota(quota.Matrix{}, quota.AccessPolicy{}, KeyPatch{QuotaLimits: input.QuotaLimits, ModelRules: &input.ModelRules}, account)
	if err != nil {
		return KeyTemplate{}, err
	}
	var count, sameName int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN LOWER(name) = LOWER(?) AND id != ? THEN 1 ELSE 0 END), 0)
		FROM portal_key_templates WHERE tenant_id = ? AND end_user_id = ?`, name, templateID, tenantID, endUserID).Scan(&count, &sameName); err != nil {
		return KeyTemplate{}, err
	}
	if sameName > 0 {
		return KeyTemplate{}, fmt.Errorf("%w: %q", ErrDuplicateTemplateName, name)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	commit := func() error { return commitKeyChange(ctx, tx, tenantID) }
	stored := quota.EncodeAccessPolicy(quota.AccessPolicy{Limits: matrix, ModelRules: policy.ModelRules})
	if templateID == "" {
		if count >= MaxKeyTemplates {
			return KeyTemplate{}, fmt.Errorf("%w: at most %d", ErrTooManyTemplates, MaxKeyTemplates)
		}
		templateID = uuid.NewString()
		commit = tx.Commit // 还没有 Key 跟着它
		pricing, err := planOwnerPricing(quota.Pricing{}, input.Pricing)
		if err != nil {
			return KeyTemplate{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO portal_key_templates (id, tenant_id, end_user_id, name, policy, pricing, version, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?)`, templateID, tenantID, endUserID, name, stored, quota.EncodePricing(pricing), now, now); err != nil {
			return KeyTemplate{}, err
		}
	} else {
		current, err := keyTemplateTx(ctx, tx, tenantID, endUserID, templateID)
		if err != nil {
			return KeyTemplate{}, err
		}
		if current.Version != version {
			return KeyTemplate{}, ErrTemplateChanged
		}
		pricing, err := planOwnerPricing(current.Pricing, input.Pricing)
		if err != nil {
			return KeyTemplate{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE portal_key_templates SET name = ?, policy = ?, pricing = ?, version = version + 1, updated_at = ? WHERE id = ?`,
			name, stored, quota.EncodePricing(pricing), now, templateID); err != nil {
			return KeyTemplate{}, err
		}
		cols := quota.OwnedKeyColumnLayout.ColumnsFromMatrix(matrix)
		if _, err := tx.ExecContext(ctx, `UPDATE api_keys SET daily_spending_limit = ?, five_hour_spending_limit = ?,
			weekly_spending_limit = ?, monthly_spending_limit = ?, access_policy = ?, updated_at = ?
			WHERE tenant_id = ? AND end_user_id = ? AND key NOT LIKE 'sk-deleted-%'
			  AND id IN (SELECT key_id FROM portal_key_template_keys WHERE template_id = ?)`,
			cols.Period.Day, cols.Period.FiveHour, cols.Period.Week, cols.Period.Month, quota.EncodeAccessPolicy(policy), now,
			tenantID, endUserID, templateID); err != nil {
			return KeyTemplate{}, err
		}
		followers, err := templateFollowersTx(ctx, tx, tenantID, endUserID, templateID)
		if err != nil {
			return KeyTemplate{}, err
		}
		if err := setOwnerPricingTx(ctx, tx, endUserID, pricing, followers...); err != nil {
			return KeyTemplate{}, err
		}
	}
	if err := commit(); err != nil {
		return KeyTemplate{}, err
	}
	templates, err := s.ListKeyTemplates(ctx, tenantID, endUserID)
	if err != nil {
		return KeyTemplate{}, err
	}
	for _, template := range templates {
		if template.ID == templateID {
			return template, nil
		}
	}
	return KeyTemplate{}, ErrNotFound
}

// DeleteKeyTemplate 删除模板。跟着它的 Key 保留现在的值，以后单独改。
func (s *Service) DeleteKeyTemplate(ctx context.Context, tenantID, endUserID, templateID string) error {
	if err := errors.Join(requireUUID(tenantID), requireUUID(endUserID), requireUUID(templateID)); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := loadAccountQuotaTx(ctx, tx, tenantID, endUserID, true); err != nil {
		return err
	}
	if _, err := keyTemplateTx(ctx, tx, tenantID, endUserID, templateID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM portal_key_template_keys WHERE template_id = ?`, templateID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM portal_key_templates WHERE id = ?`, templateID); err != nil {
		return err
	}
	return tx.Commit()
}

func keyTemplateTx(ctx context.Context, tx *sql.Tx, tenantID, endUserID, templateID string) (KeyTemplate, error) {
	template, err := scanKeyTemplate(tx.QueryRowContext(ctx, `SELECT `+keyTemplateColumns+` FROM portal_key_templates
		WHERE tenant_id = ? AND end_user_id = ? AND id = ?`, tenantID, endUserID, templateID).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return template, ErrNotFound
	}
	return template, err
}

// templateOfPatchTx 是补丁要套用的模板；没有要求套用时返回空的 KeyTemplate。
func templateOfPatchTx(ctx context.Context, tx *sql.Tx, tenantID, endUserID string, patch KeyPatch) (KeyTemplate, error) {
	if patch.TemplateID == nil || strings.TrimSpace(*patch.TemplateID) == "" {
		return KeyTemplate{}, nil
	}
	if patch.ChangesLimits() {
		return KeyTemplate{}, fmt.Errorf("%w: template_id cannot be combined with limits, model rules or pricing", ErrValidation)
	}
	template, err := keyTemplateTx(ctx, tx, tenantID, endUserID, strings.TrimSpace(*patch.TemplateID))
	if errors.Is(err, ErrNotFound) {
		// 404 会被当成「没有这把 Key」。
		return template, fmt.Errorf("%w: this account has no such key template", ErrValidation)
	}
	return template, err
}

// followTemplateTx 让 Key 跟着 templateID，空串表示不再跟随。
func followTemplateTx(ctx context.Context, tx *sql.Tx, keyID, templateID string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM portal_key_template_keys WHERE key_id = ?`, keyID); err != nil || templateID == "" {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO portal_key_template_keys (key_id, template_id) VALUES (?, ?)`, keyID, templateID)
	return err
}

// ChangesLimits 报告补丁是否直接改了模板管的值：子额度、按模型规则或自己定的倍率。
func (p KeyPatch) ChangesLimits() bool {
	return p.Period != nil || p.QuotaLimits != nil || p.ModelRules != nil || p.OwnerPricing != nil
}
