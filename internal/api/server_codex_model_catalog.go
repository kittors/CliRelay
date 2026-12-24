package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	modelconfigsettings "github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/modelconfig"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/modeldiscovery"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/runtime/executor"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers/openai"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	sdkmodelcatalog "github.com/router-for-me/CLIProxyAPI/v6/sdk/modelcatalog"
)

const (
	codexCatalogCacheControl = "private, max-age=0, must-revalidate"
	codexCatalogVary         = "Authorization, X-Api-Key, X-Goog-Api-Key"
)

type codexTierMetadata struct {
	additional      []string
	service         []usage.CcSwitchCodexServiceTier
	display         string
	desc            string
	contextLen      int
	reasoningLevels []string
}

// codexModelCatalogHandler serves GET /v1/codex/model-catalog (and grouped
// /:group/v1/codex/model-catalog) in the native Codex models catalog shape so
// Codex CLI can point model_providers.<id>.model_catalog_url at CliRelay.
func (s *Server) codexModelCatalogHandler(openaiHandler *openai.OpenAIAPIHandler) gin.HandlerFunc {
	return func(c *gin.Context) {
		res := s.resolveScopedModels(c, openaiHandler, nil, true)
		if !res.isJSONList {
			status := res.statusCode
			if status == 0 {
				status = http.StatusOK
			}
			c.Writer.WriteHeader(status)
			_, _ = c.Writer.Write(res.rawBody)
			return
		}

		disabledModels := modelconfigsettings.DisabledModelIDsForTenant(res.tenantID)
		discoveryByID := codexDiscoveryIndexForTenant(res.tenantID)
		specs := make([]usage.CodexModelCatalogSpec, 0, len(res.entries))
		for _, entry := range res.entries {
			id := strings.TrimSpace(stringValue(entry.model["id"]))
			if id == "" {
				continue
			}
			sourceID := strings.TrimSpace(entry.sourceID)
			if sourceID == "" {
				sourceID = id
			}
			if modelconfigsettings.IsDisabled(sourceID, disabledModels) {
				continue
			}
			tierMeta := lookupCodexTierMetadata(res.tenantID, sourceID, discoveryByID)
			allowFast := false
			if len(tierMeta.additional) > 0 || len(tierMeta.service) > 0 {
				allowFast = s.canServeCodexFastModel(res, sourceID)
			}
			displayName := strings.TrimSpace(stringValue(entry.model["display_name"]))
			if displayName == "" {
				displayName = tierMeta.display
			}
			description := strings.TrimSpace(stringValue(entry.model["description"]))
			if description == "" {
				description = tierMeta.desc
			}
			contextWindow := intValue(entry.model["context_window"])
			if contextWindow <= 0 {
				contextWindow = tierMeta.contextLen
			}
			maxContextWindow := intValue(entry.model["max_context_window"])
			if maxContextWindow <= 0 {
				maxContextWindow = contextWindow
			}
			reasoningLevels := stringSliceValue(entry.model["supported_reasoning_levels"])
			if len(reasoningLevels) == 0 {
				reasoningLevels = tierMeta.reasoningLevels
			}
			specs = append(specs, usage.CodexModelCatalogSpec{
				Model:                id,
				TargetModel:          sourceID,
				DisplayName:          displayName,
				Description:          description,
				ContextWindow:        contextWindow,
				MaxContextWindow:     maxContextWindow,
				ReasoningLevels:      reasoningLevels,
				InputModalities:      stringSliceValue(entry.model["input_modalities"]),
				AdditionalSpeedTiers: tierMeta.additional,
				ServiceTiers:         tierMeta.service,
				AllowFast:            allowFast,
			})
		}

		slices.SortFunc(specs, func(a, b usage.CodexModelCatalogSpec) int {
			ka := strings.ToLower(strings.TrimSpace(a.Model))
			kb := strings.ToLower(strings.TrimSpace(b.Model))
			if ka != kb {
				return strings.Compare(ka, kb)
			}
			return strings.Compare(a.Model, b.Model)
		})

		catalog := usage.BuildCodexModelCatalog(specs)
		if catalog == nil {
			catalog = &usage.CcSwitchCodexModelCatalog{Models: []usage.CcSwitchCodexModelCatalogEntry{}}
		}
		payload, err := json.Marshal(catalog)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}

		etag := computeCodexCatalogETag(payload)
		c.Header("ETag", etag)
		c.Header("Cache-Control", codexCatalogCacheControl)
		c.Header("Vary", codexCatalogVary)
		if ifNoneMatchMatches(c.GetHeader("If-None-Match"), etag) {
			c.Status(http.StatusNotModified)
			return
		}
		c.Header("Content-Type", "application/json; charset=utf-8")
		c.Header("Content-Length", fmt.Sprintf("%d", len(payload)))
		c.Status(http.StatusOK)
		_, _ = c.Writer.Write(payload)
	}
}

func codexDiscoveryIndexForTenant(tenantID string) map[string]*sdkmodelcatalog.ModelInfo {
	snapshot := modeldiscovery.Snapshot(tenantID, "codex")
	if len(snapshot) == 0 {
		return nil
	}
	index := make(map[string]*sdkmodelcatalog.ModelInfo, len(snapshot))
	for _, model := range snapshot {
		if model == nil {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(model.ID))
		if key == "" {
			continue
		}
		index[key] = model
	}
	return index
}

func lookupCodexTierMetadata(tenantID, sourceID string, discoveryByID map[string]*sdkmodelcatalog.ModelInfo) codexTierMetadata {
	key := strings.ToLower(strings.TrimSpace(sourceID))
	if discoveryByID != nil {
		if info := discoveryByID[key]; info != nil {
			var levels []string
			if info.Thinking != nil && len(info.Thinking.Levels) > 0 {
				levels = append([]string(nil), info.Thinking.Levels...)
			}
			return codexTierMetadata{
				additional:      append([]string(nil), info.AdditionalSpeedTiers...),
				service:         convertCodexServiceTiers(info.ServiceTiers),
				display:         strings.TrimSpace(info.DisplayName),
				desc:            strings.TrimSpace(info.Description),
				contextLen:      info.ContextLength,
				reasoningLevels: levels,
			}
		}
	}
	// Do not fall back to the process-wide registry for non-system tenants:
	// another tenant's Codex account may have populated its speed tier metadata.
	if tenantID != identity.SystemTenantID {
		return codexTierMetadata{}
	}
	if info := registry.LookupModelInfo(sourceID, "codex"); info != nil {
		var levels []string
		if info.Thinking != nil && len(info.Thinking.Levels) > 0 {
			levels = append([]string(nil), info.Thinking.Levels...)
		}
		return codexTierMetadata{
			additional:      append([]string(nil), info.AdditionalSpeedTiers...),
			service:         convertCodexServiceTiers(info.ServiceTiers),
			display:         strings.TrimSpace(info.DisplayName),
			desc:            strings.TrimSpace(info.Description),
			contextLen:      info.ContextLength,
			reasoningLevels: levels,
		}
	}
	return codexTierMetadata{}
}

func convertCodexServiceTiers(tiers []sdkmodelcatalog.CodexServiceTier) []usage.CcSwitchCodexServiceTier {
	if len(tiers) == 0 {
		return nil
	}
	out := make([]usage.CcSwitchCodexServiceTier, 0, len(tiers))
	for _, tier := range tiers {
		out = append(out, usage.CcSwitchCodexServiceTier{
			ID:          tier.ID,
			Name:        tier.Name,
			Description: tier.Description,
		})
	}
	return out
}

func (s *Server) canServeCodexFastModel(res scopedModelResolution, modelID string) bool {
	if s.handlers == nil || s.handlers.AuthManager == nil {
		return false
	}
	return s.handlers.AuthManager.CanServeModelWithPredicateForTenantOpts(
		res.tenantID,
		modelID,
		res.allowedChannels,
		res.allowedChannelGroups,
		res.routeGroup,
		coreauth.ServeModelScopeOptions{IgnoreGroupAllowedModels: res.ignoreGroupAllowedModels},
		func(candidate *coreauth.Auth) bool {
			return candidate != nil &&
				strings.EqualFold(strings.TrimSpace(candidate.Provider), "codex") &&
				executor.CodexServiceTierPolicy(candidate) == "pass"
		},
	)
}

func computeCodexCatalogETag(payload []byte) string {
	sum := sha256.Sum256(payload)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

func ifNoneMatchMatches(headerVal, etag string) bool {
	headerVal = strings.TrimSpace(headerVal)
	if headerVal == "" || etag == "" {
		return false
	}
	target := stripWeakETagPrefix(etag)
	for _, raw := range strings.Split(headerVal, ",") {
		candidate := strings.TrimSpace(raw)
		if candidate == "*" {
			return true
		}
		if candidate != "" && stripWeakETagPrefix(candidate) == target {
			return true
		}
	}
	return false
}

func stripWeakETagPrefix(tag string) string {
	tag = strings.TrimSpace(tag)
	if strings.HasPrefix(tag, "W/") {
		return strings.TrimSpace(tag[2:])
	}
	return tag
}

func stringValue(v any) string {
	s, _ := v.(string)
	return s
}

func intValue(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	default:
		return 0
	}
}

func stringSliceValue(v any) []string {
	switch typed := v.(type) {
	case []string:
		return append([]string(nil), typed...)
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}
