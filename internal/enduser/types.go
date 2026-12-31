package enduser

import (
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
)

type User struct {
	ID                 string     `json:"id"`
	TenantID           string     `json:"tenant_id"`
	Username           string     `json:"username"`
	DisplayName        string     `json:"display_name"`
	Status             string     `json:"status"`
	MustChangePassword bool       `json:"must_change_password"`
	LastLoginAt        *time.Time `json:"last_login_at,omitempty"`
	FailedLoginCount   int        `json:"failed_login_count"`
	LockStage          int        `json:"lock_stage"`
	LockedUntil        *time.Time `json:"locked_until,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
	Version            int64      `json:"version"`
	// APIKeyCount is filled on list; 0 means unknown/none.
	APIKeyCount int `json:"api_key_count,omitempty"`
	// DailySpendingUsed is the account-level effective spend for the current project day.
	DailySpendingUsed    float64 `json:"daily-spending-used"`
	LifetimeSpendingUsed float64 `json:"lifetime-spending-used"`
	// RealSpending is what the account's requests cost before its billing rate;
	// absent when they were all billed at cost. Console only.
	RealSpending   *quota.RealSpending    `json:"real-spending,omitempty"`
	PeriodSpending []quota.PeriodSpending `json:"period-spending"`
	CappedKeys     []quota.CappedKey      `json:"capped-keys,omitempty"`
	// DailySpendingResetCount is the number of persisted manual reset events.
	DailySpendingResetCount int `json:"daily-spending-reset-count"`

	// Account-level quota/permissions: shared by every API key under this user.
	PermissionProfileID string `json:"permission-profile-id,omitempty"`
	DailyLimit          int    `json:"daily-limit,omitempty"`
	TotalQuota          int    `json:"total-quota,omitempty"`
	// SpendingLimit 是账号自己的总额度；ProfileSpendingLimit 是绑定的模板给的那部分。
	// 生效的是两者之和。QuotaLimits.Cost.Lifetime 与 SpendingLimit 一致：绑定模板后账号
	// 仍可改自己的这一份，读出来的值必须能原样写回去。
	SpendingLimit        float64 `json:"spending-limit,omitempty"`
	ProfileSpendingLimit float64 `json:"profile-spending-limit,omitempty"`
	// Bonus 是单独加给账号的请求次数与 Token（加油包、手动加的额度），已经算进 TotalQuota
	// 与 QuotaLimits 的累计一列；绑着模板时面板靠它分清哪部分是模板给的。
	Bonus                quota.Bonus                `json:"bonus-quota,omitzero"`
	DailySpendingLimit   float64                    `json:"daily-spending-limit,omitempty"`
	PeriodSpendingLimits quota.PeriodSpendingLimits `json:"period-spending-limits"`
	ConcurrencyLimit     int                        `json:"concurrency-limit,omitempty"`
	RPMLimit             int                        `json:"rpm-limit,omitempty"`
	TPMLimit             int                        `json:"tpm-limit,omitempty"`
	AllowedModels        []string                   `json:"allowed-models,omitempty"`
	AllowedChannels      []string                   `json:"allowed-channels,omitempty"`
	AllowedChannelGroups []string                   `json:"allowed-channel-groups,omitempty"`
	SystemPrompt         string                     `json:"system-prompt,omitempty"`

	// QuotaLimits 是完整的总额度矩阵（花费/请求/Token × 5h/日/周/月/累计），
	// ModelRules / ModelRoutes 是按模型规则与模型路由。列表与详情返回模板覆盖后的
	// 生效值：绑定模板时就是模板的值，未绑定时就是账号自己的值。
	QuotaLimits quota.Matrix       `json:"quota-limits"`
	ModelRules  []quota.ModelRule  `json:"model-rules"`
	ModelRoutes []quota.ModelRoute `json:"model-routes"`
	// Pricing 是账号自己的计费倍率；ProfilePricing 是绑定的模板的，账号没设到的模型
	// 用它。两者都只给管理端：门户只看折后的金额（见 handlers 的 portalUser）。
	Pricing        quota.Pricing `json:"pricing,omitzero"`
	ProfilePricing quota.Pricing `json:"profile-pricing,omitzero"`
	// QuotaUsage 是总额度各格与每条规则当前的用量，只在列表等需要展示进度的接口填充。
	QuotaUsage *quota.UsageView `json:"quota-usage,omitempty"`
	// CappedCells 是本次修改连带压低的 Key 额度格子（CappedKeys 只含其中美元周期部分）。
	CappedCells []quota.CappedCell `json:"capped-cells,omitempty"`
	// ExpiresAt 是付费订阅到期时间，未设置表示无期限限制。
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// QuotaPatch updates account-level limits. Nil field = leave unchanged.
// Pointer to empty profile id or zero limit clears that field.
type QuotaPatch struct {
	PermissionProfileID  *string                          `json:"permission-profile-id,omitempty"`
	DailyLimit           *int                             `json:"daily-limit,omitempty"`
	TotalQuota           *int                             `json:"total-quota,omitempty"`
	SpendingLimit        *float64                         `json:"spending-limit,omitempty"`
	DailySpendingLimit   *float64                         `json:"daily-spending-limit,omitempty"`
	PeriodSpendingLimits *quota.PeriodSpendingLimitsPatch `json:"period-spending-limits,omitempty"`
	ConcurrencyLimit     *int                             `json:"concurrency-limit,omitempty"`
	RPMLimit             *int                             `json:"rpm-limit,omitempty"`
	TPMLimit             *int                             `json:"tpm-limit,omitempty"`
	AllowedModels        *[]string                        `json:"allowed-models,omitempty"`
	AllowedChannels      *[]string                        `json:"allowed-channels,omitempty"`
	AllowedChannelGroups *[]string                        `json:"allowed-channel-groups,omitempty"`
	SystemPrompt         *string                          `json:"system-prompt,omitempty"`
	// QuotaLimits 是矩阵的局部修改；与上面的旧字段（daily-limit 等）指向同一格时
	// 二者必须一致，否则返回 ErrQuotaLegacyConflict。
	QuotaLimits *quota.MatrixPatch `json:"quota-limits,omitempty"`
	// Bonus 改写单独加给账号的请求次数与 Token，只用于绑着模板的账号：没绑模板时直接改
	// QuotaLimits 的累计一列。
	Bonus *quota.BonusPatch `json:"bonus-quota,omitempty"`
	// ModelRules / ModelRoutes 非 nil 时整体替换。
	ModelRules  *[]quota.ModelRule  `json:"model-rules,omitempty"`
	ModelRoutes *[]quota.ModelRoute `json:"model-routes,omitempty"`
	// Pricing 非 nil 时整体替换计费倍率。
	Pricing *quota.Pricing `json:"pricing,omitempty"`
}

// KeyPatch 修改账号下的一把 Key。nil 字段表示不修改。
type KeyPatch struct {
	Name *string
	// Disabled 暂停或恢复 Key。暂停保留密钥，恢复后原密钥继续可用；账号至少要留一把
	// 启用的 Key（与删除的规则一致）。
	Disabled *bool
	// Period 是旧版的美元四周期子额度字段；与 QuotaLimits 指向同一格时二者必须一致。
	Period      *quota.PeriodSpendingLimitsPatch
	QuotaLimits *quota.MatrixPatch
	// ModelRules 非 nil 时整体替换 Key 的按模型规则。Key 不配置模型路由：路由决定
	// 请求实际用哪个模型，属于账号/模板层的权限，不随某一把 Key 变化。
	ModelRules *[]quota.ModelRule
	// Pricing 非 nil 时整体替换这把 Key 的计费倍率，它优先于账号与模板的倍率。
	// 只有管理员能改，门户接口不接受它。
	Pricing *quota.Pricing
	// OwnerPricing 非 nil 时整体替换门户用户给自己这把 Key 定的倍率（owner_rate.go），零值
	// 就是回到跟账号一样。只有门户接口会带它。
	OwnerPricing *quota.Pricing
	// TemplateID 让 Key 跟着账号自己的一个 Key 权限模板（KeyTemplate）：子额度、按模型规则
	// 与自己定的倍率换成模板的，以后随模板变；不能与它们一起提交。空串表示不再跟随，保留
	// 现在的值。没带它却改了其中一样的，也不再跟随。
	TemplateID *string
}

type APIKey struct {
	ID                      string                     `json:"id"`
	TenantID                string                     `json:"tenant_id"`
	EndUserID               string                     `json:"end_user_id"`
	Key                     string                     `json:"key,omitempty"`
	KeyMasked               string                     `json:"key_masked,omitempty"`
	Name                    string                     `json:"name"`
	Disabled                bool                       `json:"disabled"`
	IsDefault               bool                       `json:"is_default"`
	CreatedAt               string                     `json:"created_at,omitempty"`
	UpdatedAt               string                     `json:"updated_at,omitempty"`
	DailySpendingLimit      float64                    `json:"daily-spending-limit"`
	PeriodSpendingLimits    quota.PeriodSpendingLimits `json:"period-spending-limits"`
	PeriodSpending          []quota.PeriodSpending     `json:"period-spending"`
	DailySpendingUsed       float64                    `json:"daily-spending-used"`
	LifetimeSpendingUsed    float64                    `json:"lifetime-spending-used"`
	DailySpendingResetCount int                        `json:"daily-spending-reset-count"`
	// QuotaLimits 是 Key 的子额度矩阵（每格不超过账号同一格），ModelRules 是 Key
	// 自己的按模型规则；QuotaUsage 是二者当前的用量。
	QuotaLimits quota.Matrix      `json:"quota-limits"`
	ModelRules  []quota.ModelRule `json:"model-rules"`
	QuotaUsage  *quota.UsageView  `json:"quota-usage,omitempty"`
	// TemplateID 与 TemplateName 是它跟着的 Key 权限模板，没有跟随时为空。
	TemplateID   string `json:"template_id,omitempty"`
	TemplateName string `json:"template_name,omitempty"`
	// Pricing 是管理员给这把 Key 设的计费倍率，没设时跟随账号；只给管理端。OwnerPricing 是
	// 门户用户自己定的（owner_rate.go），门户里它以 pricing 的名字出现。
	Pricing      quota.Pricing `json:"pricing,omitzero"`
	OwnerPricing quota.Pricing `json:"owner-pricing,omitzero"`
	// RealSpending 是倍率之前的真实花费，全按原价计费时没有；只给管理端。
	RealSpending *quota.RealSpending `json:"real-spending,omitempty"`
	// AccountSpending 是这把 Key 从账号额度里扣了多少，只在和它自己的用量不同时才有。
	AccountSpending *quota.RealSpending `json:"account-spending,omitempty"`
	ExpiresAt       *time.Time          `json:"expires_at,omitempty"`
}

type LoginResult struct {
	AccessToken        string    `json:"access_token"`
	RefreshToken       string    `json:"refresh_token"`
	TokenType          string    `json:"token_type"`
	ExpiresAt          time.Time `json:"expires_at"`
	RefreshExpiresAt   time.Time `json:"refresh_expires_at"`
	User               User      `json:"user"`
	MustChangePassword bool      `json:"must_change_password"`
}

type CreateUserResult struct {
	User              User    `json:"user"`
	GeneratedPassword string  `json:"generated_password,omitempty"`
	DefaultAPIKey     *APIKey `json:"default_api_key,omitempty"`
}

type CreateKeyResult struct {
	APIKey       APIKey `json:"api_key"`
	PlaintextKey string `json:"plaintext_key,omitempty"`
}

type TenantTokenTTL struct {
	AccessSeconds  int
	RefreshSeconds int
}
