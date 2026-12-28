package cliproxy

import (
	"strings"

	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
)

// configForAuth returns the configuration of the tenant that owns auth, which is
// where its channel, model aliases and exclusions are defined. The platform's
// configuration holds only the platform's channels: looking a tenant's channel
// up there either finds nothing (its models are never registered) or finds an
// unrelated platform channel of the same name. A credential the platform shares
// with a tenant still belongs to the platform. It is nil when the owning
// tenant's configuration is not loaded; callers must not fall back to s.cfg.
func (s *Service) configForAuth(auth *coreauth.Auth) *config.Config {
	if s == nil {
		return nil
	}
	if auth == nil || coreauth.NormalizedTenantID(auth.TenantID) == coreauth.NormalizedTenantID("") {
		return s.cfg
	}
	return s.coreManager.TenantConfig(auth.TenantID)
}

func (s *Service) resolveConfigClaudeKey(auth *coreauth.Auth) *config.ClaudeKey {
	cfg := s.configForAuth(auth)
	if auth == nil || cfg == nil {
		return nil
	}
	var attrKey, attrBase string
	if auth.Attributes != nil {
		attrKey = strings.TrimSpace(auth.Attributes["api_key"])
		attrBase = strings.TrimSpace(auth.Attributes["base_url"])
	}
	for i := range cfg.ClaudeKey {
		entry := &cfg.ClaudeKey[i]
		cfgKey := strings.TrimSpace(entry.APIKey)
		cfgBase := strings.TrimSpace(entry.BaseURL)
		if attrKey != "" && attrBase != "" {
			if strings.EqualFold(cfgKey, attrKey) && strings.EqualFold(cfgBase, attrBase) {
				return entry
			}
			continue
		}
		if attrKey != "" && strings.EqualFold(cfgKey, attrKey) {
			if cfgBase == "" || strings.EqualFold(cfgBase, attrBase) {
				return entry
			}
		}
		if attrKey == "" && attrBase != "" && strings.EqualFold(cfgBase, attrBase) {
			return entry
		}
	}
	if attrKey != "" {
		for i := range cfg.ClaudeKey {
			entry := &cfg.ClaudeKey[i]
			if strings.EqualFold(strings.TrimSpace(entry.APIKey), attrKey) {
				return entry
			}
		}
	}
	return nil
}

func (s *Service) resolveConfigGeminiKey(auth *coreauth.Auth) *config.GeminiKey {
	cfg := s.configForAuth(auth)
	if auth == nil || cfg == nil {
		return nil
	}
	var attrKey, attrBase string
	if auth.Attributes != nil {
		attrKey = strings.TrimSpace(auth.Attributes["api_key"])
		attrBase = strings.TrimSpace(auth.Attributes["base_url"])
	}
	for i := range cfg.GeminiKey {
		entry := &cfg.GeminiKey[i]
		cfgKey := strings.TrimSpace(entry.APIKey)
		cfgBase := strings.TrimSpace(entry.BaseURL)
		if attrKey != "" && strings.EqualFold(cfgKey, attrKey) {
			if cfgBase == "" || strings.EqualFold(cfgBase, attrBase) {
				return entry
			}
			continue
		}
		if attrKey == "" && attrBase != "" && strings.EqualFold(cfgBase, attrBase) {
			return entry
		}
	}
	return nil
}

func (s *Service) resolveConfigBedrockKey(auth *coreauth.Auth) *config.BedrockKey {
	cfg := s.configForAuth(auth)
	if auth == nil || cfg == nil {
		return nil
	}
	var attrKey, attrAccessKeyID, attrBase, attrRegion, attrMode string
	if auth.Attributes != nil {
		attrKey = strings.TrimSpace(auth.Attributes["api_key"])
		attrAccessKeyID = strings.TrimSpace(auth.Attributes["access_key_id"])
		attrBase = strings.TrimSpace(auth.Attributes["base_url"])
		attrRegion = strings.TrimSpace(auth.Attributes["region"])
		attrMode = strings.ToLower(strings.TrimSpace(auth.Attributes["auth_mode"]))
	}
	if attrMode == "apikey" || attrMode == "api_key" {
		attrMode = "api-key"
	}
	for i := range cfg.BedrockKey {
		entry := &cfg.BedrockKey[i]
		cfgMode := strings.ToLower(strings.TrimSpace(entry.AuthMode))
		if cfgMode == "" {
			cfgMode = "sigv4"
		}
		if cfgMode == "apikey" || cfgMode == "api_key" {
			cfgMode = "api-key"
		}
		if attrMode != "" && cfgMode != attrMode {
			continue
		}
		cfgBase := strings.TrimSpace(entry.BaseURL)
		if attrBase != "" && !strings.EqualFold(cfgBase, attrBase) {
			continue
		}
		cfgRegion := strings.TrimSpace(entry.Region)
		if cfgRegion == "" {
			cfgRegion = config.DefaultBedrockRegion
		}
		if attrRegion != "" && !strings.EqualFold(cfgRegion, attrRegion) {
			continue
		}
		if cfgMode == "api-key" {
			if attrKey != "" && strings.EqualFold(strings.TrimSpace(entry.APIKey), attrKey) {
				return entry
			}
			continue
		}
		cfgAccessKeyID := strings.TrimSpace(entry.AccessKeyID)
		if attrAccessKeyID != "" && strings.EqualFold(cfgAccessKeyID, attrAccessKeyID) {
			return entry
		}
		if attrKey != "" && strings.EqualFold(cfgAccessKeyID, attrKey) {
			return entry
		}
	}
	return nil
}

func (s *Service) resolveConfigOpenCodeGoKey(auth *coreauth.Auth) *config.OpenCodeGoKey {
	cfg := s.configForAuth(auth)
	if auth == nil || cfg == nil {
		return nil
	}
	var attrKey string
	if auth.Attributes != nil {
		attrKey = strings.TrimSpace(auth.Attributes["api_key"])
	}
	for i := range cfg.OpenCodeGoKey {
		entry := &cfg.OpenCodeGoKey[i]
		if attrKey != "" && strings.EqualFold(strings.TrimSpace(entry.APIKey), attrKey) {
			return entry
		}
	}
	return nil
}

func (s *Service) resolveConfigClineKey(auth *coreauth.Auth) *config.ClineKey {
	cfg := s.configForAuth(auth)
	if auth == nil || cfg == nil {
		return nil
	}
	var attrKey, attrBase string
	if auth.Attributes != nil {
		attrKey = strings.TrimSpace(auth.Attributes["api_key"])
		attrBase = strings.TrimSpace(auth.Attributes["base_url"])
	}
	for i := range cfg.ClineKey {
		entry := &cfg.ClineKey[i]
		cfgKey := strings.TrimSpace(entry.APIKey)
		cfgBase := strings.TrimSpace(entry.BaseURL)
		if cfgBase == "" {
			cfgBase = config.DefaultClineBaseURL
		}
		if attrKey != "" && strings.EqualFold(cfgKey, attrKey) {
			if attrBase == "" || strings.EqualFold(cfgBase, attrBase) {
				return entry
			}
			continue
		}
		if attrKey == "" && attrBase != "" && strings.EqualFold(cfgBase, attrBase) {
			return entry
		}
	}
	return nil
}

func (s *Service) resolveConfigOllamaCloudKey(auth *coreauth.Auth) *config.OllamaCloudKey {
	cfg := s.configForAuth(auth)
	if auth == nil || cfg == nil {
		return nil
	}
	var attrKey, attrBase string
	if auth.Attributes != nil {
		attrKey = strings.TrimSpace(auth.Attributes["api_key"])
		attrBase = strings.TrimSpace(auth.Attributes["base_url"])
	}
	for i := range cfg.OllamaCloudKey {
		entry := &cfg.OllamaCloudKey[i]
		cfgKey := strings.TrimSpace(entry.APIKey)
		cfgBase := strings.TrimSpace(entry.BaseURL)
		if cfgBase == "" {
			cfgBase = config.DefaultOllamaCloudBaseURL
		}
		if attrKey != "" && strings.EqualFold(cfgKey, attrKey) {
			if attrBase == "" || strings.EqualFold(cfgBase, attrBase) {
				return entry
			}
			continue
		}
		if attrKey == "" && attrBase != "" && strings.EqualFold(cfgBase, attrBase) {
			return entry
		}
	}
	return nil
}

func (s *Service) resolveConfigCommandCodeKey(auth *coreauth.Auth) *config.CommandCodeKey {
	cfg := s.configForAuth(auth)
	if auth == nil || cfg == nil {
		return nil
	}
	var attrKey, attrBase string
	if auth.Attributes != nil {
		attrKey = strings.TrimSpace(auth.Attributes["api_key"])
		attrBase = strings.TrimSpace(auth.Attributes["base_url"])
	}
	for i := range cfg.CommandCodeKey {
		entry := &cfg.CommandCodeKey[i]
		cfgKey := strings.TrimSpace(entry.APIKey)
		cfgBase := strings.TrimSpace(entry.BaseURL)
		if cfgBase == "" {
			cfgBase = config.DefaultCommandCodeBaseURL
		}
		if attrKey != "" && strings.EqualFold(cfgKey, attrKey) {
			if attrBase == "" || strings.EqualFold(cfgBase, attrBase) {
				return entry
			}
			continue
		}
		if attrKey == "" && attrBase != "" && strings.EqualFold(cfgBase, attrBase) {
			return entry
		}
	}
	return nil
}

func (s *Service) resolveConfigVertexCompatKey(auth *coreauth.Auth) *config.VertexCompatKey {
	cfg := s.configForAuth(auth)
	if auth == nil || cfg == nil {
		return nil
	}
	var attrKey, attrBase string
	if auth.Attributes != nil {
		attrKey = strings.TrimSpace(auth.Attributes["api_key"])
		attrBase = strings.TrimSpace(auth.Attributes["base_url"])
	}
	for i := range cfg.VertexCompatAPIKey {
		entry := &cfg.VertexCompatAPIKey[i]
		cfgKey := strings.TrimSpace(entry.APIKey)
		cfgBase := strings.TrimSpace(entry.BaseURL)
		if attrKey != "" && strings.EqualFold(cfgKey, attrKey) {
			if cfgBase == "" || strings.EqualFold(cfgBase, attrBase) {
				return entry
			}
			continue
		}
		if attrKey == "" && attrBase != "" && strings.EqualFold(cfgBase, attrBase) {
			return entry
		}
	}
	if attrKey != "" {
		for i := range cfg.VertexCompatAPIKey {
			entry := &cfg.VertexCompatAPIKey[i]
			if strings.EqualFold(strings.TrimSpace(entry.APIKey), attrKey) {
				return entry
			}
		}
	}
	return nil
}

func (s *Service) resolveConfigCodexKey(auth *coreauth.Auth) *config.CodexKey {
	cfg := s.configForAuth(auth)
	if auth == nil || cfg == nil {
		return nil
	}
	var attrKey, attrBase string
	if auth.Attributes != nil {
		attrKey = strings.TrimSpace(auth.Attributes["api_key"])
		attrBase = strings.TrimSpace(auth.Attributes["base_url"])
	}
	for i := range cfg.CodexKey {
		entry := &cfg.CodexKey[i]
		cfgKey := strings.TrimSpace(entry.APIKey)
		cfgBase := strings.TrimSpace(entry.BaseURL)
		if attrKey != "" && strings.EqualFold(cfgKey, attrKey) {
			if cfgBase == "" || strings.EqualFold(cfgBase, attrBase) {
				return entry
			}
			continue
		}
		if attrKey == "" && attrBase != "" && strings.EqualFold(cfgBase, attrBase) {
			return entry
		}
	}
	return nil
}

func oauthExcludedModels(cfg *config.Config, provider, authKind string) []string {
	if cfg == nil {
		return nil
	}
	authKindKey := strings.ToLower(strings.TrimSpace(authKind))
	providerKey := strings.ToLower(strings.TrimSpace(provider))
	if authKindKey == "apikey" {
		return nil
	}
	return cfg.OAuthExcludedModels[providerKey]
}
