package cliproxy

import (
	"context"
	"testing"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
)

const registrationTenant = "00000000-0000-0000-0000-0000000000c1"

func registeredModelIDs(t *testing.T, service *Service, auth *coreauth.Auth) map[string]bool {
	t.Helper()
	if _, err := service.coreManager.Register(coreauth.WithSkipPersist(context.Background()), auth); err != nil {
		t.Fatalf("register %s: %v", auth.ID, err)
	}
	t.Cleanup(func() { GlobalModelRegistry().UnregisterClient(auth.ID) })
	service.registerModelsForAuth(context.Background(), auth)
	ids := make(map[string]bool)
	for _, model := range GlobalModelRegistry().GetModelsForClient(auth.ID) {
		ids[model.ID] = true
	}
	return ids
}

func compatAuth(id, tenantID, key string) *coreauth.Auth {
	return &coreauth.Auth{
		ID:       id,
		TenantID: tenantID,
		Provider: "vendor",
		Status:   coreauth.StatusActive,
		Attributes: map[string]string{
			"auth_kind":    "apikey",
			"api_key":      key,
			"compat_name":  "Vendor",
			"provider_key": "vendor",
			"source":       "config:Vendor[test]",
		},
	}
}

func compatChannel(key, model, alias string) []config.OpenAICompatibility {
	return []config.OpenAICompatibility{{
		Name:          "Vendor",
		APIKeyEntries: []config.OpenAICompatibilityAPIKey{{APIKey: key}},
		Models:        []config.OpenAICompatibilityModel{{Name: model, Alias: alias}},
	}}
}

// A tenant's OpenAI-compatible channel is defined in the tenant's own config.
// Registration looked it up in the platform's, found nothing, and left every
// request for its models with "unknown provider for model".
func TestTenantOpenAICompatChannelRegistersItsOwnModels(t *testing.T) {
	manager := coreauth.NewManager(nil, nil, nil)
	service := &Service{cfg: &config.Config{}, coreManager: manager}
	manager.SetConfigForTenant(registrationTenant, &config.Config{OpenAICompatibility: compatChannel("tenant-key", "vendor/large", "tenant-large")})

	ids := registeredModelIDs(t, service, compatAuth(registrationTenant+"/compat-own", registrationTenant, "tenant-key"))
	if len(ids) != 1 || !ids["tenant-large"] {
		t.Fatalf("registered models = %v, want only tenant-large", ids)
	}
}

func TestSameNamedChannelsDoNotShareModelsAcrossTenants(t *testing.T) {
	manager := coreauth.NewManager(nil, nil, nil)
	service := &Service{cfg: &config.Config{OpenAICompatibility: compatChannel("shared-key", "vendor/platform", "platform-model")}, coreManager: manager}
	tenantCfg := &config.Config{OpenAICompatibility: compatChannel("shared-key", "vendor/tenant", "tenant-model")}
	manager.SetConfigForTenant(registrationTenant, tenantCfg)

	if ids := registeredModelIDs(t, service, compatAuth("compat-platform", "", "shared-key")); len(ids) != 1 || !ids["platform-model"] {
		t.Fatalf("platform channel registered %v, want only platform-model", ids)
	}
	tenantAuth := compatAuth(registrationTenant+"/compat-same-name", registrationTenant, "shared-key")
	if ids := registeredModelIDs(t, service, tenantAuth); len(ids) != 1 || !ids["tenant-model"] {
		t.Fatalf("tenant channel registered %v, want only tenant-model", ids)
	}

	// The tenant turning its channel off must win over the platform's enabled one.
	disabled := *tenantCfg
	disabled.OpenAICompatibility = compatChannel("shared-key", "vendor/tenant", "tenant-model")
	disabled.OpenAICompatibility[0].Disabled = true
	manager.SetConfigForTenant(registrationTenant, &disabled)
	service.registerModelsForAuth(context.Background(), tenantAuth)
	if models := GlobalModelRegistry().GetModelsForClient(tenantAuth.ID); len(models) != 0 {
		t.Fatalf("disabled tenant channel still serves %d models", len(models))
	}
}

// Without the owning tenant's config there is nothing to register from; the
// platform's channel of the same name must not stand in for it.
func TestTenantChannelWithoutLoadedConfigRegistersNothing(t *testing.T) {
	service := &Service{
		cfg:         &config.Config{OpenAICompatibility: compatChannel("shared-key", "vendor/platform", "platform-model")},
		coreManager: coreauth.NewManager(nil, nil, nil),
	}
	ids := registeredModelIDs(t, service, compatAuth(registrationTenant+"/compat-unloaded", registrationTenant, "shared-key"))
	if len(ids) != 0 {
		t.Fatalf("registered models = %v, want none", ids)
	}
}

func TestTenantKeyChannelUsesItsOwnModelListAndExclusions(t *testing.T) {
	manager := coreauth.NewManager(nil, nil, nil)
	service := &Service{cfg: &config.Config{}, coreManager: manager}
	manager.SetConfigForTenant(registrationTenant, &config.Config{GeminiKey: []config.GeminiKey{{
		APIKey: "tenant-gemini-key",
		Models: []internalconfig.GeminiModel{
			{Name: "models/gemini-tenant-a", Alias: "gemini-tenant-a"},
			{Name: "models/gemini-tenant-b", Alias: "gemini-tenant-b"},
		},
		ExcludedModels: []string{"gemini-tenant-b"},
	}}})

	ids := registeredModelIDs(t, service, &coreauth.Auth{
		ID:         registrationTenant + "/gemini-key",
		TenantID:   registrationTenant,
		Provider:   "gemini",
		Status:     coreauth.StatusActive,
		Attributes: map[string]string{"api_key": "tenant-gemini-key", "auth_kind": "apikey"},
	})
	if len(ids) != 1 || !ids["gemini-tenant-a"] {
		t.Fatalf("registered models = %v, want only gemini-tenant-a", ids)
	}
}

// Requests resolve OAuth aliases with the owning tenant's table, so the names
// registered for its accounts have to come from the same table.
func TestTenantAccountUsesItsOwnAliasesAndExclusions(t *testing.T) {
	platform := &config.Config{
		OAuthModelAlias:     map[string][]config.OAuthModelAlias{"qwen": {{Name: "qwen3-coder-plus", Alias: "platform-coder"}}},
		OAuthExcludedModels: map[string][]string{"qwen": {"*"}},
	}
	manager := coreauth.NewManager(nil, nil, nil)
	service := &Service{cfg: platform, coreManager: manager}
	manager.SetConfigForTenant(registrationTenant, &config.Config{
		OAuthModelAlias: map[string][]config.OAuthModelAlias{"qwen": {{Name: "qwen3-coder-plus", Alias: "tenant-coder"}}},
	})

	ids := registeredModelIDs(t, service, &coreauth.Auth{
		ID:         registrationTenant + "/qwen-account",
		TenantID:   registrationTenant,
		Provider:   "qwen",
		Status:     coreauth.StatusActive,
		Attributes: map[string]string{"auth_kind": "oauth"},
	})
	if !ids["tenant-coder"] || ids["platform-coder"] {
		t.Fatalf("registered models = %v, want tenant-coder and not platform-coder", ids)
	}
}
