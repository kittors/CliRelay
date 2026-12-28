package management

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/configsync"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/modelcatalog"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

type ModelsHandler struct {
	*Handler
}

func (h *Handler) Models() *ModelsHandler {
	if h == nil {
		return nil
	}
	return &ModelsHandler{Handler: h}
}

func (h *ModelsHandler) service(c *gin.Context) *modelcatalog.Service {
	tenantID := effectiveTenantID(c)
	if h == nil {
		return modelcatalog.NewForTenant(tenantID, nil, nil)
	}
	// Overlay the effective tenant's routing onto the process cfg so channel-group
	// allowed-models apply on plaza/catalog. Non-system tenants store routing in DB;
	// system keeps h.cfg.Routing when no DB row exists.
	cfgCopy := &config.Config{}
	if h.cfg != nil {
		copied := *h.cfg
		cfgCopy = &copied
	}
	if routing := usage.GetRoutingConfigForTenant(tenantID); routing != nil {
		cfgCopy.Routing = *routing
	} else if tenantID != "" && tenantID != identity.SystemTenantID {
		cfgCopy.Routing = config.RoutingConfig{IncludeDefaultGroup: true}
	}
	return modelcatalog.NewForTenant(tenantID, cfgCopy, h.authManager)
}

func modelConfigScope(c *gin.Context) string {
	scope := strings.ToLower(strings.TrimSpace(c.Query("scope")))
	switch scope {
	case "all", "library":
		return scope
	default:
		return "active"
	}
}

func modelConfigParamID(c *gin.Context) string {
	return strings.TrimPrefix(strings.TrimSpace(c.Param("id")), "/")
}

func queryAlias(c *gin.Context, primary, fallback string) string {
	value := strings.TrimSpace(c.Query(primary))
	if value == "" && fallback != "" {
		value = strings.TrimSpace(c.Query(fallback))
	}
	return value
}

// queryIgnoreGroupAllowedModels is set by the channel-group editor so the picker
// lists every model the group's channels can serve, not only the saved allow-list.
// Plaza/catalog omit this flag and keep AllowedModels filtering.
func queryIgnoreGroupAllowedModels(c *gin.Context) bool {
	raw := strings.TrimSpace(queryAlias(c, "ignore_group_allowed_models", "ignore-group-allowed-models"))
	if raw == "" {
		return false
	}
	switch strings.ToLower(raw) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func availabilityFilterOptionsFromQuery(c *gin.Context) modelcatalog.AvailabilityFilterOptions {
	return modelcatalog.AvailabilityFilterOptions{
		IgnoreGroupAllowedModels: queryIgnoreGroupAllowedModels(c),
	}
}

// GetConfiguredModelAvailability returns the currently configured and serviceable
// model IDs with pricing/metadata and active_metadata for owner/source filtering.
func (h *ModelsHandler) GetConfiguredModelAvailability(c *gin.Context) {
	c.JSON(http.StatusOK, h.service(c).ConfiguredAvailability(
		queryAlias(c, "allowed_channels", "allowed-channels"),
		queryAlias(c, "allowed_channel_groups", "allowed-channel-groups"),
		availabilityFilterOptionsFromQuery(c),
	))
}

// GetModels returns the list of all available models from the global registry
// along with their pricing information.
func (h *ModelsHandler) GetModels(c *gin.Context) {
	c.JSON(http.StatusOK, h.service(c).Models(
		queryAlias(c, "allowed_channels", "allowed-channels"),
		queryAlias(c, "allowed_channel_groups", "allowed-channel-groups"),
		availabilityFilterOptionsFromQuery(c),
	))
}

// GetModelPathAvailability returns client-visible model IDs with the request paths
// where those IDs can be discovered or called from the management UI.
func (h *ModelsHandler) GetModelPathAvailability(c *gin.Context) {
	c.JSON(http.StatusOK, h.service(c).PathAvailability())
}

// GetModelConfigs returns database-backed model configuration rows.
func (h *ModelsHandler) GetModelConfigs(c *gin.Context) {
	c.JSON(http.StatusOK, h.service(c).ListModelConfigs(modelConfigScope(c)))
}

// PostModelConfig creates or updates a database-backed model configuration row.
func (h *ModelsHandler) PostModelConfig(c *gin.Context) {
	var body modelConfigEditRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	tenantID := effectiveTenantID(c)
	before := pricingFingerprints(tenantID, body.ID)
	saved, err := h.service(c).UpsertModelConfig(body.ModelConfigPayload, "", modelConfigScope(c))
	if err != nil {
		if errors.Is(err, modelcatalog.ErrModelIDRequired) {
			writeMissingFieldError(c, "id", "请提供非空的模型标识（id）")
			return
		}
		writeInternalError(c, "保存模型配置", err)
		return
	}
	queuePricingResyncAfterEdit(tenantID, before, resyncModeFor(body.ResyncHistory))
	h.notifyModelConfigMutated(c)
	c.JSON(http.StatusOK, saved)
}

// PutModelConfig updates a database-backed model configuration row.
func (h *ModelsHandler) PutModelConfig(c *gin.Context) {
	var body modelConfigEditRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	tenantID := effectiveTenantID(c)
	// A rename moves the price from the old ID to the new one: both are touched.
	before := pricingFingerprints(tenantID, body.ID, modelConfigParamID(c))
	saved, err := h.service(c).UpsertModelConfig(body.ModelConfigPayload, modelConfigParamID(c), modelConfigScope(c))
	if err != nil {
		if errors.Is(err, modelcatalog.ErrModelIDRequired) {
			writeMissingFieldError(c, "id", "请提供非空的模型标识（id）")
			return
		}
		writeInternalError(c, "更新模型配置", err)
		return
	}
	queuePricingResyncAfterEdit(tenantID, before, resyncModeFor(body.ResyncHistory))
	h.notifyModelConfigMutated(c)
	c.JSON(http.StatusOK, saved)
}

// DeleteModelConfig deletes a database-backed model configuration row.
func (h *ModelsHandler) DeleteModelConfig(c *gin.Context) {
	tenantID := effectiveTenantID(c)
	before := pricingFingerprints(tenantID, modelConfigParamID(c))
	if err := h.service(c).DeleteModelConfig(modelConfigParamID(c)); err != nil {
		if errors.Is(err, modelcatalog.ErrModelIDRequired) {
			writeMissingFieldError(c, "id", "请在路径参数中指定要删除的模型 ID")
			return
		}
		writeInternalError(c, "删除模型配置", err)
		return
	}
	queuePricingResyncAfterEdit(tenantID, before, usage.PricingResyncFill)
	h.notifyModelConfigMutated(c)
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// GetModelOwnerPresets returns editable model owner presets.
func (h *ModelsHandler) GetModelOwnerPresets(c *gin.Context) {
	setVersionHeader(c, usage.ConfigCollectionVersion(configsync.DomainModelOwnerPresets, effectiveTenantID(c)))
	c.JSON(http.StatusOK, h.service(c).OwnerPresets())
}

// PutModelOwnerPresets replaces editable model owner presets.
func (h *ModelsHandler) PutModelOwnerPresets(c *gin.Context) {
	var body struct {
		Items []usage.ModelOwnerPresetRow `json:"items"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	payload, version, err := h.service(c).ReplaceOwnerPresetsExpect(c.Request.Context(), body.Items, requestExpectedVersion(c))
	if err != nil {
		writeConfigSaveError(c, "保存模型归属预设", err)
		return
	}
	setVersionHeader(c, version)
	c.JSON(http.StatusOK, payload)
}

// GetAuthGroupModelOwnerMappings returns persisted auth-group to model-owner mappings.
func (h *ModelsHandler) GetAuthGroupModelOwnerMappings(c *gin.Context) {
	c.JSON(http.StatusOK, h.service(c).AuthGroupOwnerMappings())
}

// PatchAuthGroupModelOwnerMapping upserts or deletes a persisted auth-group to model-owner mapping.
func (h *ModelsHandler) PatchAuthGroupModelOwnerMapping(c *gin.Context) {
	var body struct {
		AuthGroup string `json:"auth_group"`
		Owner     string `json:"owner"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	payload, err := h.service(c).PatchAuthGroupOwnerMapping(body.AuthGroup, body.Owner)
	if err != nil {
		if errors.Is(err, modelcatalog.ErrAuthGroupRequired) {
			writeMissingFieldError(c, "auth_group", "请指定要配置模型归属映射的认证分组名称（auth_group）")
			return
		}
		writeInternalError(c, "更新认证分组模型归属映射", err)
		return
	}
	// The mapping decides which catalog models a credential can serve, so it must
	// trigger re-registration just like editing the models themselves.
	h.notifyModelConfigMutated(c)
	c.JSON(http.StatusOK, payload)
}

// GetModelPricing returns all model pricing entries.
func (h *ModelsHandler) GetModelPricing(c *gin.Context) {
	c.JSON(http.StatusOK, h.service(c).Pricing())
}

// PutModelPricing updates or creates model pricing entries in bulk.
func (h *ModelsHandler) PutModelPricing(c *gin.Context) {
	var body struct {
		Items []modelcatalog.ModelPricingUpdateItem `json:"items"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	tenantID := effectiveTenantID(c)
	ids := make([]string, 0, len(body.Items))
	for _, item := range body.Items {
		ids = append(ids, item.ModelID)
	}
	before := pricingFingerprints(tenantID, ids...)
	payload, err := h.service(c).UpdatePricing(body.Items)
	if err != nil {
		writeInternalError(c, "批量更新模型定价", err)
		return
	}
	queuePricingResyncAfterEdit(tenantID, before, usage.PricingResyncFill)
	c.JSON(http.StatusOK, payload)
}

// GetOpenRouterModelSync returns OpenRouter model sync settings and last run status.
func (h *ModelsHandler) GetOpenRouterModelSync(c *gin.Context) {
	c.JSON(http.StatusOK, h.service(c).OpenRouterModelSyncState())
}

// PutOpenRouterModelSync updates OpenRouter model sync settings.
func (h *ModelsHandler) PutOpenRouterModelSync(c *gin.Context) {
	var body struct {
		Enabled             *bool `json:"enabled"`
		IntervalMinutes     int   `json:"interval_minutes"`
		PriceRefreshEnabled *bool `json:"price_refresh_enabled"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	service := h.service(c)
	var state usage.OpenRouterModelSyncState
	var err error
	if body.PriceRefreshEnabled != nil {
		state, err = service.SetPriceRefreshEnabled(*body.PriceRefreshEnabled)
	}
	// Without the price setting a missing "enabled" means off, as it always has.
	if err == nil && (body.Enabled != nil || body.PriceRefreshEnabled == nil) {
		state, err = service.UpdateOpenRouterModelSyncSettings(body.Enabled != nil && *body.Enabled, body.IntervalMinutes)
	}
	if err != nil {
		writeInternalError(c, "更新 OpenRouter 模型自动同步设置", err)
		return
	}
	c.JSON(http.StatusOK, state)
}

// PostOpenRouterModelSyncRun manually runs OpenRouter model sync now. With
// ?scope=prices it only checks the prices of the models already there.
func (h *ModelsHandler) PostOpenRouterModelSyncRun(c *gin.Context) {
	ctx := c.Request.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	// Detached from the request: a browser or proxy giving up on a slow sync used
	// to cancel it halfway ("context canceled") and answer 502.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()

	if c.Query("scope") == "prices" {
		h.runModelPriceRefresh(ctx, c)
		return
	}
	result, state, err := h.service(c).RunOpenRouterModelSync(ctx)
	if err != nil {
		code, msg := describeUpstreamNetworkError(err)
		c.JSON(http.StatusBadGateway, gin.H{
			"error": gin.H{
				"code":    code,
				"message": "同步 OpenRouter 模型目录失败：" + msg,
			},
			"state": state,
		})
		return
	}
	h.notifyModelConfigMutated(c)
	c.JSON(http.StatusOK, gin.H{"status": "ok", "result": result, "state": state})
}

func (h *ModelsHandler) runModelPriceRefresh(ctx context.Context, c *gin.Context) {
	changed, state, err := h.service(c).RefreshPrices(ctx)
	if errors.Is(err, usage.ErrModelPriceRefreshRunning) {
		c.JSON(http.StatusConflict, gin.H{
			"error": gin.H{"code": "price_refresh_running", "message": "正在检查模型价格，请稍后再试"},
			"state": state,
		})
		return
	}
	if err != nil {
		code, msg := describeUpstreamNetworkError(err)
		c.JSON(http.StatusBadGateway, gin.H{
			"error": gin.H{"code": code, "message": "检查模型价格失败：" + msg},
			"state": state,
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "changed": changed, "state": state})
}

// notifyModelConfigMutated asks the runtime to re-register credential models for
// the tenant whose catalog just changed. It used to fire for the system tenant
// only, which matched registration reading just that tenant's library; now that
// registration is tenant-scoped, every tenant must be able to trigger it, or a
// newly added model id would stay unroutable until the next refresh cycle.
func (h *ModelsHandler) notifyModelConfigMutated(c *gin.Context) {
	if h == nil || h.Handler == nil {
		return
	}
	h.notifyModelsChanged(effectiveTenantID(c))
}

// notifyModelsChanged asks the runtime to re-register the models of one tenant's
// credentials after a change that shapes them.
func (h *Handler) notifyModelsChanged(tenantID string) {
	if h == nil || h.onModelConfigMutated == nil {
		return
	}
	h.onModelConfigMutated(tenantID)
}
