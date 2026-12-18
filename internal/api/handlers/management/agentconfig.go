package management

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/agentconfig"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/api/bodyutil"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	apikeysettings "github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/apikey"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

const agentConfigProvider = "clirelay"

type agentConfigRequest struct {
	APIKey   string   `json:"api_key"`
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	BaseURL  string   `json:"base_url"`
	Models   []string `json:"models"`
	Password string   `json:"password"`
}

type agentConfigResponse struct {
	Status       string          `json:"status,omitempty"`
	OK           bool            `json:"ok"`
	Provider     string          `json:"provider"`
	Found        bool            `json:"found"`
	APIKey       string          `json:"api_key,omitempty"`
	APIKeyMasked string          `json:"api_key_masked,omitempty"`
	Label        string          `json:"label"`
	Endpoint     string          `json:"endpoint"`
	Models       []string        `json:"models"`
	URL          string          `json:"url"`
	Link         string          `json:"link"`
	Bundle       json.RawMessage `json:"bundle,omitempty"`
	BundleBase64 string          `json:"bundle_base64,omitempty"`
	ErrorCode    string          `json:"error_code,omitempty"`
	ErrorMessage string          `json:"error_message,omitempty"`
}

func (h *Handler) agentConfigForEntry(c *gin.Context, entry *usage.APIKeyRow, label, baseURL string, models []string, password string) (agentConfigResponse, error) {
	if baseURL == "" {
		baseURL = billingBaseURLFromRequest(c)
	}
	effectiveModels := models
	if entry != nil && len(entry.AllowedModels) > 0 {
		effectiveModels = entry.AllowedModels
	}
	if label == "" && entry != nil {
		label = entry.Name
	}
	if label == "" {
		label = "CliRelay"
	}
	options := agentconfig.Options{
		Provider: agentConfigProvider,
		Source:   agentConfigProvider,
		Label:    label,
		BaseURL:  baseURL,
		Models:   effectiveModels,
		Password: password,
	}
	if password != "" && entry != nil {
		options.APIKey = entry.Key
	}
	result, err := agentconfig.Build(options)
	if err != nil {
		return agentConfigResponse{}, err
	}
	modelsOut := result.Models
	if modelsOut == nil {
		modelsOut = []string{}
	}
	return agentConfigResponse{
		Status:       "ok",
		OK:           true,
		Provider:     agentConfigProvider,
		Found:        true,
		Label:        result.Label,
		Endpoint:     result.Endpoint,
		Models:       modelsOut,
		URL:          result.Link,
		Link:         result.Link,
		Bundle:       json.RawMessage(result.Bundle),
		BundleBase64: base64.RawURLEncoding.EncodeToString(result.Bundle),
	}, nil
}

func writeAgentConfigError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, agentconfig.ErrMissingBaseURL):
		c.JSON(http.StatusBadRequest, gin.H{
			"ok":            false,
			"error":         "invalid_agentconfig_request",
			"error_code":    "invalid_agentconfig_request",
			"error_message": "Gateway address is missing",
		})
	case errors.Is(err, agentconfig.ErrMissingPassword):
		c.JSON(http.StatusBadRequest, gin.H{
			"ok":            false,
			"error":         "agentconfig_password_required",
			"error_code":    "agentconfig_password_required",
			"error_message": "A password is required to export credentials",
		})
	case errors.Is(err, agentconfig.ErrTooLarge):
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{
			"ok":            false,
			"error":         "agentconfig_bundle_too_large",
			"error_code":    "agentconfig_bundle_too_large",
			"error_message": "Bundle is too large for an agentconfig deep link",
		})
	default:
		writeInternalError(c, "构建 AgentConfig", err)
	}
}

// GetAgentConfigLink returns a shared AgentConfig deep link and .acfg bundle
// for one management API key entry.
func (h *Handler) GetAgentConfigLink(c *gin.Context) {
	var req agentConfigRequest
	if c.Request.Method == http.MethodPost {
		body, err := bodyutil.ReadRequestBody(c, publicLookupBodyLimit)
		if err != nil {
			if bodyutil.IsTooLarge(err) {
				writeAgentConfigError(c, agentconfig.ErrTooLarge)
				return
			}
			writeError(c, http.StatusBadRequest, "invalid_body", "读取请求体失败")
			return
		}
		if len(strings.TrimSpace(string(body))) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				writeError(c, http.StatusBadRequest, "invalid_body", "请求体不是合法 JSON")
				return
			}
		}
	}
	req.APIKey = strings.TrimSpace(req.APIKey)
	req.ID = strings.TrimSpace(req.ID)
	if req.APIKey == "" && req.ID == "" {
		writeMissingFieldError(c, "api_key", "必须提供 api_key 或 id")
		return
	}
	tenantID := effectiveTenantID(c)
	var entry *usage.APIKeyRow
	if req.ID != "" {
		entry = usage.GetAPIKeyByIDForTenant(tenantID, req.ID)
	} else {
		entry = apikeysettings.NewService(nil, apikeysettings.WithTenantID(tenantID)).GetRow(req.APIKey)
	}
	if entry == nil {
		writeNotFoundError(c, "API Key 条目", "")
		return
	}
	profiles := usage.ListAPIKeyPermissionProfilesForTenant(tenantID)
	effective := usage.EffectiveAPIKeyRowWithProfiles(*entry, profiles)
	response, err := h.agentConfigForEntry(c, &effective, req.Label, req.BaseURL, req.Models, req.Password)
	if err != nil {
		writeAgentConfigError(c, err)
		return
	}
	if req.APIKey != "" {
		response.APIKey = maskKey(req.APIKey)
		response.APIKeyMasked = response.APIKey
	} else {
		response.APIKey = maskKey(effective.Key)
		response.APIKeyMasked = response.APIKey
	}
	c.JSON(http.StatusOK, response)
}

// GetPublicAgentConfigLink returns the same AgentConfig link for an end user
// who proves ownership with their API key in the POST body.
func (h *Handler) GetPublicAgentConfigLink(c *gin.Context) {
	if c.Request.Method != http.MethodPost {
		c.JSON(http.StatusMethodNotAllowed, gin.H{"ok": false, "error": "method_not_allowed"})
		return
	}
	body, err := bodyutil.ReadRequestBody(c, publicLookupBodyLimit)
	if err != nil {
		if bodyutil.IsTooLarge(err) {
			writeAgentConfigError(c, agentconfig.ErrTooLarge)
			return
		}
		writePublicLookupError(c, http.StatusBadRequest, "读取查询请求体失败，可能是连接已中断，请重试")
		return
	}
	var req agentConfigRequest
	if trimmed := strings.TrimSpace(string(body)); trimmed != "" {
		if err := json.Unmarshal(body, &req); err != nil {
			writePublicLookupError(c, http.StatusBadRequest, "查询请求体 JSON 格式有误，请检查提交参数是否为合法 JSON 对象")
			return
		}
	}
	req.APIKey = strings.TrimSpace(req.APIKey)
	if req.APIKey == "" {
		writePublicLookupError(c, http.StatusBadRequest, "缺少必填参数 api_key（api_key parameter is required），请在请求体中提供 API Key")
		return
	}
	tenantID := usage.ResolveAPIKeyTenant(req.APIKey)
	row := apikeysettings.NewService(nil, apikeysettings.WithTenantID(tenantID)).GetRow(req.APIKey)
	maskedAPIKey := maskKey(req.APIKey)
	if row == nil || config.IsPlaceholderAPIKey(req.APIKey) {
		c.JSON(http.StatusOK, agentConfigResponse{
			OK:           false,
			Provider:     agentConfigProvider,
			Found:        false,
			APIKey:       maskedAPIKey,
			APIKeyMasked: maskedAPIKey,
			Models:       []string{},
		})
		return
	}
	profiles := usage.ListAPIKeyPermissionProfilesForTenant(tenantID)
	effective := usage.EffectiveAPIKeyRowWithProfiles(*row, profiles)
	if effective.Disabled {
		c.JSON(http.StatusOK, agentConfigResponse{
			OK:           false,
			Provider:     agentConfigProvider,
			Found:        false,
			APIKey:       maskedAPIKey,
			APIKeyMasked: maskedAPIKey,
			Models:       []string{},
		})
		return
	}
	response, err := h.agentConfigForEntry(c, &effective, req.Label, req.BaseURL, req.Models, req.Password)
	if err != nil {
		writeAgentConfigError(c, err)
		return
	}
	response.APIKey = maskedAPIKey
	response.APIKeyMasked = maskedAPIKey
	c.JSON(http.StatusOK, response)
}
