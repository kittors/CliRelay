package auth

import (
	"math"
	"strings"
	"time"

	sdkconfig "github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
)

// SetConfig updates the runtime config snapshot used by request-time helpers.
// Callers should provide the latest config on reload so per-credential alias mapping stays in sync.
func (m *Manager) SetConfig(cfg *sdkconfig.Config) {
	m.SetConfigForTenant(defaultTenantID, cfg)
}

func (m *Manager) SetConfigForTenant(tenantID string, cfg *sdkconfig.Config) {
	if m == nil {
		return
	}
	tenantID = normalizedTenantID(tenantID)
	current, _ := m.runtimeConfig.Load().(runtimeConfigSnapshotSet)
	next := make(runtimeConfigSnapshotSet, len(current)+1)
	for id, snapshot := range current {
		next[id] = snapshot
	}
	snapshot := newRuntimeConfigSnapshot(cfg)
	if tenantID != defaultTenantID {
		snapshot.source = cfg
	}
	next[tenantID] = snapshot
	m.runtimeConfig.Store(next)
	if cfg != nil {
		m.SetOAuthModelAliasForTenant(tenantID, cfg.OAuthModelAlias)
	} else {
		m.SetOAuthModelAliasForTenant(tenantID, nil)
	}
	m.rebuildAPIKeyModelAliasFromRuntimeConfig()
}

// TenantConfig returns the config last set for a tenant with SetConfigForTenant,
// or nil when none was. Callers must treat it as read-only. It is always nil for
// the default tenant: its config is live and edited in place by its owner.
func (m *Manager) TenantConfig(tenantID string) *sdkconfig.Config {
	if m == nil {
		return nil
	}
	return m.currentRuntimeConfigForTenant(tenantID).source
}

func (m *Manager) lookupAPIKeyUpstreamModel(authID, requestedModel string) string {
	if m == nil {
		return ""
	}
	authID = strings.TrimSpace(authID)
	if authID == "" {
		return ""
	}
	requestedModel = strings.TrimSpace(requestedModel)
	if requestedModel == "" {
		return ""
	}
	table, _ := m.apiKeyModelAlias.Load().(apiKeyModelAliasTable)
	if table == nil {
		return ""
	}
	byAlias := table[authID]
	if len(byAlias) == 0 {
		return ""
	}
	key := strings.ToLower(parseModelSuffix(requestedModel).ModelName)
	if key == "" {
		key = strings.ToLower(requestedModel)
	}
	resolved := strings.TrimSpace(byAlias[key])
	if resolved == "" {
		return ""
	}
	// Preserve thinking suffix from the client's requested model unless config already has one.
	requestResult := parseModelSuffix(requestedModel)
	if parseModelSuffix(resolved).HasSuffix {
		return resolved
	}
	if requestResult.HasSuffix && requestResult.RawSuffix != "" {
		return resolved + "(" + requestResult.RawSuffix + ")"
	}
	return resolved
}

func (m *Manager) rebuildAPIKeyModelAliasFromRuntimeConfig() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rebuildAPIKeyModelAliasLocked()
}

func (m *Manager) rebuildAPIKeyModelAliasLocked() {
	if m == nil {
		return
	}
	out := make(apiKeyModelAliasTable)
	for _, auth := range m.auths {
		if auth == nil {
			continue
		}
		if strings.TrimSpace(auth.ID) == "" {
			continue
		}
		kind, _ := auth.AccountInfo()
		if !strings.EqualFold(strings.TrimSpace(kind), "api_key") {
			continue
		}

		byAlias := make(map[string]string)
		cfg := m.currentRuntimeConfigForTenant(auth.TenantID)
		provider := strings.ToLower(strings.TrimSpace(auth.Provider))
		switch provider {
		case "gemini":
			if entry := resolveGeminiAPIKeyConfig(cfg, auth); entry != nil {
				compileAPIKeyModelAliasForModels(byAlias, entry.Models)
			}
		case "claude":
			if entry := resolveClaudeAPIKeyConfig(cfg, auth); entry != nil {
				compileAPIKeyModelAliasForModels(byAlias, entry.Models)
			}
		case "codex":
			if entry := resolveCodexAPIKeyConfig(cfg, auth); entry != nil {
				compileAPIKeyModelAliasForModels(byAlias, entry.Models)
			}
		case "cline":
			if entry := resolveClineAPIKeyConfig(cfg, auth); entry != nil {
				compileAPIKeyModelAliasForModels(byAlias, entry.Models)
			}
		case "ollama-cloud":
			if entry := resolveOllamaCloudAPIKeyConfig(cfg, auth); entry != nil {
				compileAPIKeyModelAliasForModels(byAlias, entry.Models)
			}
		case "commandcode":
			if entry := resolveCommandCodeAPIKeyConfig(cfg, auth); entry != nil {
				compileAPIKeyModelAliasForModels(byAlias, entry.Models)
			}
		case "bedrock":
			if entry := resolveBedrockAPIKeyConfig(cfg, auth); entry != nil {
				compileAPIKeyModelAliasForModels(byAlias, entry.Models)
			}
		case "vertex":
			if entry := resolveVertexAPIKeyConfig(cfg, auth); entry != nil {
				compileAPIKeyModelAliasForModels(byAlias, entry.Models)
			}
		default:
			// OpenAI-compat uses config selection from auth.Attributes.
			providerKey := ""
			compatName := ""
			if auth.Attributes != nil {
				providerKey = strings.TrimSpace(auth.Attributes["provider_key"])
				compatName = strings.TrimSpace(auth.Attributes["compat_name"])
			}
			if compatName != "" || strings.EqualFold(strings.TrimSpace(auth.Provider), "openai-compatibility") {
				if entry := resolveOpenAICompatConfig(cfg, providerKey, compatName, auth.Provider); entry != nil {
					compileAPIKeyModelAliasForModels(byAlias, entry.Models)
				}
			}
		}

		if len(byAlias) > 0 {
			out[auth.ID] = byAlias
		}
	}

	m.apiKeyModelAlias.Store(out)
}

func compileAPIKeyModelAliasForModels[T interface {
	GetName() string
	GetAlias() string
}](out map[string]string, models []T) {
	if out == nil {
		return
	}
	for i := range models {
		alias := strings.TrimSpace(models[i].GetAlias())
		name := strings.TrimSpace(models[i].GetName())
		if alias == "" || name == "" {
			continue
		}
		aliasKey := strings.ToLower(parseModelSuffix(alias).ModelName)
		if aliasKey == "" {
			aliasKey = strings.ToLower(alias)
		}
		// Config priority: first alias wins.
		if _, exists := out[aliasKey]; exists {
			continue
		}
		out[aliasKey] = name
		// Also allow direct lookup by upstream name (case-insensitive), so lookups on already-upstream
		// models remain a cheap no-op.
		nameKey := strings.ToLower(parseModelSuffix(name).ModelName)
		if nameKey == "" {
			nameKey = strings.ToLower(name)
		}
		if nameKey != "" {
			if _, exists := out[nameKey]; !exists {
				out[nameKey] = name
			}
		}
		// Preserve config suffix priority by seeding a base-name lookup when name already has suffix.
		nameResult := parseModelSuffix(name)
		if nameResult.HasSuffix {
			baseKey := strings.ToLower(strings.TrimSpace(nameResult.ModelName))
			if baseKey != "" {
				if _, exists := out[baseKey]; !exists {
					out[baseKey] = name
				}
			}
		}
	}
}

// SetRetryConfig updates retry attempts and cooldown wait interval.
func (m *Manager) SetRetryConfig(retry int, maxRetryInterval time.Duration) {
	if m == nil {
		return
	}
	if retry < 0 {
		retry = 0
	}
	if maxRetryInterval < 0 {
		maxRetryInterval = 0
	}
	m.requestRetry.Store(int32(retry))
	m.maxRetryInterval.Store(maxRetryInterval.Nanoseconds())
}

// SetBusyWaitConfig updates how many requests may wait for a cooling account at
// once (streaming.busy-wait-max-waiters). Zero or less takes the default; it
// never means unlimited. A lowered cap does not shorten waits already running,
// it only turns away the ones that would start while the count is above it.
func (m *Manager) SetBusyWaitConfig(maxWaiters int) {
	if m == nil {
		return
	}
	if maxWaiters <= 0 {
		maxWaiters = sdkconfig.StreamingConfig{}.BusyWaiters()
	}
	m.maxBusyWaiters.Store(int32(min(maxWaiters, math.MaxInt32)))
}

// SetAccountConcurrencyConfig updates how requests queue for accounts that are at
// their concurrency limit. A waitTimeout of 0 disables queuing and restores
// fail-fast behavior; maxQueueDepth of 0 leaves the per-account queue unbounded.
func (m *Manager) SetAccountConcurrencyConfig(waitTimeout time.Duration, maxQueueDepth int) {
	if m == nil {
		return
	}
	if waitTimeout < 0 {
		waitTimeout = 0
	}
	if maxQueueDepth < 0 {
		maxQueueDepth = 0
	}
	m.accountConcurrencyWait.Store(waitTimeout.Nanoseconds())
	m.accountConcurrencyQueueDepth.Store(int32(maxQueueDepth))
}
