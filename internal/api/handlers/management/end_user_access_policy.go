package management

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/billing"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/enduser"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota/inflight"
	sqlapikey "github.com/router-for-me/CLIProxyAPI/v6/internal/storage/sqlstore/apikey"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	log "github.com/sirupsen/logrus"
)

// writeAPIKeyCacheRefreshError logs the underlying cache refresh error and returns
// a clear, structured 500 response keeping code "cache_refresh_failed".
func writeAPIKeyCacheRefreshError(c *gin.Context, err error) {
	if err != nil {
		log.WithError(err).Error("management api key cache refresh failed")
	}
	writeError(c, http.StatusInternalServerError, "cache_refresh_failed", "变更已保存，但刷新内存中的 API Key 缓存失败，请稍后重试或查看服务端日志排查")
}

// accessPolicyCapabilities 声明本后端支持的访问策略能力。面板会自动升级到最新版本，
// 可能跑在旧后端上；它只在看到显式 true 时才展示并提交新字段——旧后端会静默丢弃
// 未知字段，保存看起来成功、实际没有生效。
func accessPolicyCapabilities() gin.H {
	return gin.H{
		// quota-limits / model-rules / model-routes 三个字段与按模型用量。
		"access-policy": true,
		// 按模型规则可配置 fallback-model（超额降级）。
		"model-fallback": true,
		// POST /end-users/batch/permission-profile。
		"batch-profile-binding": true,
		// POST /end-users 接受 permission-profile-id。
		"create-with-profile": true,
		// GET /end-users/:id/api-keys 返回已暂停的 Key，PATCH 接受 disabled，
		// GET .../:key_id/secret 按需取明文。
		"owned-key-admin": true,
		// GET/POST /end-users/access-freezes*、门户 GET /v0/portal/access-freezes：
		// 上游以内容安全为由拒绝后按上游类型冻结的记录、证据、解冻与阈值。
		"access-freezes": true,
		// 账号、模板与 Key 的 pricing（计费倍率）；模板的 quota-limits.cost.lifetime
		// 是给每个账号的总额度，与账号自己的相加。
		"billing-rates": true,
		// 倍率可以写系列（series:claude）和能力标签（tag:image），可以分时段。时段按服务器
		// 的钟点算，它和 UTC 差几分钟见 rate-utc-offset-minutes。
		"rate-schedules":          true,
		"rate-utc-offset-minutes": int(usage.BillingUTCOffset().Minutes()),
		// 门户用户能给自己的 Key 和 Key 模板定倍率（门户接口的 pricing）；管理端的 Key 列表用
		// owner-pricing 写出来。GET /v1/models 认 X-Portal-Token，见 PortalOwnsKey。
		"owned-key-rates": true,
		// PUT /end-users/:id/portal-access 与 /api-key-entries/:id/portal-access：
		// 单个账号、单把 Key 各自的门户开关。
		"portal-subjects": true,
		// GET、POST /end-users/:id/quota-grants 与 /api-key-entries/:id/quota-grants：还剩多少、再加多少
		// 总额度；账号的 bonus-quota 是加过的次数与 Token，绑着模板时可以单独改。
		"quota-grants": true,
	}
}

// decorateEndUsers 用模板覆盖后的生效值填充账号，并附上当前用量。按租户批量读取：
// 每个租户一次快照查询（6 条 SQL，与账号数无关）与一次模板读取。
func decorateEndUsers(items []enduser.User) error {
	byTenant := map[string][]int{}
	for i := range items {
		byTenant[items[i].TenantID] = append(byTenant[items[i].TenantID], i)
	}
	now := time.Now()
	for tenantID, indexes := range byTenant {
		ids := make([]string, 0, len(indexes))
		for _, i := range indexes {
			ids = append(ids, items[i].ID)
		}
		snapshots, err := usage.QueryEndUserQuotaUsageSnapshotsAt(tenantID, ids, now)
		if err != nil {
			return err
		}
		resetCounts, err := usage.ListEndUserDailySpendingResetEventCounts(tenantID, ids)
		if err != nil {
			return err
		}
		realSpending, err := usage.QueryRealSpendingByEndUsersForTenant(tenantID, ids)
		if err != nil {
			return err
		}
		profiles := usage.ListAPIKeyPermissionProfilesForTenant(tenantID)
		acctExpiries, _ := billingAccountExpiriesForTenant(tenantID)
		for _, i := range indexes {
			effective := usage.EffectiveEndUserQuotaWithProfiles(items[i].AccountQuota(), profiles)
			enduser.ApplyEffectiveQuota(&items[i], effective)
			snapshot := snapshots[items[i].ID]
			used := snapshot.PeriodSpending()
			items[i].DailySpendingUsed = used.Day
			items[i].LifetimeSpendingUsed = used.Lifetime
			if real, ok := realSpending[items[i].ID]; ok {
				items[i].RealSpending = &real
			}
			items[i].PeriodSpending = quota.BuildPeriodSpending(items[i].PeriodSpendingLimits, used)
			view := snapshot.UsageView(effective.AccessPolicy.ModelRules)
			// What the account's requests in flight on this node hold; the
			// admission checks count it as used.
			view.InFlight = inflight.Default().Held(inflight.AccountName(items[i].ID)).Usage()
			items[i].QuotaUsage = &view
			items[i].DailySpendingResetCount = resetCounts[items[i].ID]
			if exp, ok := acctExpiries[items[i].ID]; ok {
				t := exp
				items[i].ExpiresAt = &t
			}
		}
	}
	return nil
}

func decorateEndUser(user *enduser.User) error {
	items := []enduser.User{*user}
	if err := decorateEndUsers(items); err != nil {
		return err
	}
	*user = items[0]
	return nil
}

func billingAccountExpiriesForTenant(tenantID string) (map[string]time.Time, map[string]time.Time) {
	store := billing.DefaultStore()
	if store == nil {
		if db := usage.RuntimeDB(); db != nil {
			store = billing.NewStore(db)
		}
	}
	if store == nil {
		return nil, nil
	}
	accts, keys, err := store.ListEntitlementsForTenant(context.Background(), tenantID)
	if err != nil {
		return nil, nil
	}
	return accts, keys
}

func decorateEndUserKeyExpiries(tenantID string, items []enduser.APIKey) {
	if len(items) == 0 {
		return
	}
	_, keyExpiries := billingAccountExpiriesForTenant(tenantID)
	if len(keyExpiries) == 0 {
		return
	}
	for i := range items {
		if exp, ok := keyExpiries[items[i].ID]; ok {
			t := exp
			items[i].ExpiresAt = &t
		}
	}
}

// writeAccessPolicyError 把访问策略相关的校验错误映射成结构化 400，返回是否已处理。
// details 里给出出错的位置与数值，面板据此用本地化文案就地提示。
func writeAccessPolicyError(c *gin.Context, err error) bool {
	var policyErr *quota.PolicyValidationError
	var targetErr *enduser.PolicyTargetNotAllowedError
	var cellErr *quota.QuotaLimitExceedsAccountError
	var profileErr *sqlapikey.ProfilePolicyError
	switch {
	case errors.As(err, &profileErr):
		details := gin.H{"profile": profileErr.ProfileID, "index": profileErr.Index}
		if errors.As(profileErr.Err, &policyErr) {
			details["field"] = policyErr.Field
		}
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{
			"code": "access_policy_invalid", "message": err.Error(), "details": details,
		}})
	case errors.As(err, &policyErr):
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{
			"code": "access_policy_invalid", "message": policyErr.Error(), "details": gin.H{"field": policyErr.Field},
		}})
	case errors.As(err, &targetErr):
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{
			"code": "policy_target_not_allowed", "message": targetErr.Error(),
			"details": gin.H{"field": targetErr.Field, "model": targetErr.Model},
		}})
	case errors.As(err, &cellErr):
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{
			"code": "key_quota_limit_exceeds_account", "message": cellErr.Error(),
			"details": gin.H{"metric": cellErr.Metric, "period": cellErr.Window, "key_limit": cellErr.KeyLimit, "account_limit": cellErr.AccountLimit},
		}})
	case errors.Is(err, enduser.ErrQuotaLegacyConflict):
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{
			"code": "quota_limits_legacy_conflict", "message": "quota-limits conflicts with a legacy limit field: " + err.Error(),
		}})
	default:
		return false
	}
	return true
}

// keyMutationBody 是账号下 Key 的创建/修改请求体（管理端与门户共用）。
type keyMutationBody struct {
	Name                 *string                          `json:"name"`
	Disabled             *bool                            `json:"disabled"`
	DailySpendingLimit   *float64                         `json:"daily-spending-limit"`
	PeriodSpendingLimits *quota.PeriodSpendingLimitsPatch `json:"period-spending-limits"`
	QuotaLimits          *quota.MatrixPatch               `json:"quota-limits"`
	ModelRules           *[]quota.ModelRule               `json:"model-rules"`
	Pricing              *quota.Pricing                   `json:"pricing"`
	TemplateID           *string                          `json:"template_id"`
}

func (b keyMutationBody) isEmpty() bool {
	return b.Name == nil && b.Disabled == nil && b.DailySpendingLimit == nil && b.PeriodSpendingLimits == nil &&
		b.QuotaLimits == nil && b.ModelRules == nil && b.Pricing == nil && b.TemplateID == nil
}

// bindKeyMutation 解析请求体并把旧的日额度字段并入周期补丁；失败时已写好响应。
func bindKeyMutation(c *gin.Context) (keyMutationBody, enduser.KeyPatch, bool) {
	var body keyMutationBody
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return body, enduser.KeyPatch{}, false
	}
	periodPatch, err := quota.ResolveLegacyDay(body.DailySpendingLimit, body.PeriodSpendingLimits)
	if errors.Is(err, quota.ErrPeriodDayLegacyConflict) {
		endUserError(c, enduser.ErrPeriodDayLegacyConflict)
		return body, enduser.KeyPatch{}, false
	}
	if err != nil {
		endUserError(c, fmt.Errorf("%w: %v", enduser.ErrValidation, err))
		return body, enduser.KeyPatch{}, false
	}
	return body, enduser.KeyPatch{
		Name: body.Name, Disabled: body.Disabled, Period: periodPatch,
		QuotaLimits: body.QuotaLimits, ModelRules: body.ModelRules, Pricing: body.Pricing, TemplateID: body.TemplateID,
	}, true
}

// GetEndUserAPIKeySecret 按需返回账号下一把 Key 的明文，供面板「复制」使用。
// 以前面板为了复制要拉整个租户的 /api-key-entries（全部明文），现在只取一把。
func (h *Handler) GetEndUserAPIKeySecret(c *gin.Context) {
	principal, _ := principalFromContext(c)
	if !principal.Has("api_keys.reveal") {
		identityError(c, identity.ErrPermissionDenied)
		return
	}
	svc := h.endUserService()
	if svc == nil {
		writeServiceUnavailableError(c, "终端用户服务")
		return
	}
	secret, err := svc.ResolveOwnedKeySecret(c.Request.Context(), effectiveTenantID(c), c.Param("id"), c.Param("key_id"))
	if err != nil {
		endUserError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"id": c.Param("key_id"), "key": secret})
}

// PostEndUsersBatchPermissionProfile 把一批账号绑定到同一个权限模板。逐个账号设置
// 很繁琐，模板才是成批管理的入口；整批在一个事务里完成，鉴权快照只刷新一次。
func (h *Handler) PostEndUsersBatchPermissionProfile(c *gin.Context) {
	principal, _ := principalFromContext(c)
	svc := h.endUserService()
	if svc == nil {
		writeServiceUnavailableError(c, "终端用户服务")
		return
	}
	var body struct {
		IDs                 []string `json:"ids"`
		PermissionProfileID string   `json:"permission-profile-id"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	result, err := svc.BindPermissionProfile(c.Request.Context(), principal, effectiveTenantID(c), body.IDs, strings.TrimSpace(body.PermissionProfileID))
	if err != nil {
		endUserError(c, err)
		return
	}
	if err := h.refreshAPIKeyCache(); err != nil {
		writeAPIKeyCacheRefreshError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}
