package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gin-gonic/gin"
	proxyconfig "github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	modelconfigsettings "github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/modelconfig"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/modeldiscovery"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	internalrouting "github.com/router-for-me/CLIProxyAPI/v6/internal/routing"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	sdkaccess "github.com/router-for-me/CLIProxyAPI/v6/sdk/access"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers/openai"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
	sdkmodelcatalog "github.com/router-for-me/CLIProxyAPI/v6/sdk/modelcatalog"
)

type codexCatalogTestResponse struct {
	Models []usage.CcSwitchCodexModelCatalogEntry `json:"models"`
}

func (s *Server) newTestOpenAIHandler() *openai.OpenAIAPIHandler {
	return openai.NewOpenAIAPIHandler(s.handlers)
}

func codexCatalogBySlug(entries []usage.CcSwitchCodexModelCatalogEntry) map[string]usage.CcSwitchCodexModelCatalogEntry {
	out := make(map[string]usage.CcSwitchCodexModelCatalogEntry, len(entries))
	for _, entry := range entries {
		out[entry.Slug] = entry
	}
	return out
}

func TestCodexModelCatalogRouteAuthScopingFastETagAndUnlisting(t *testing.T) {
	gin.SetMode(gin.TestMode)
	modeldiscovery.ResetForTest()
	t.Cleanup(modeldiscovery.ResetForTest)

	const (
		authPassID      = "codex-catalog-pass-auth"
		authDropID      = "codex-catalog-drop-auth"
		authPriorityID  = "codex-catalog-priority-auth"
		modelFast       = "gpt-codex-cat-fast"
		modelNoTier     = "gpt-codex-cat-plain"
		modelGroupOnly  = "gpt-codex-cat-group-only"
		modelDropOnly   = "gpt-codex-cat-drop-only"
		modelForcedOnly = "gpt-codex-cat-forced-only"
	)

	cfg := &proxyconfig.Config{
		SDKConfig: sdkconfig.SDKConfig{APIKeys: []string{"sk-catalog-valid"}},
		AuthDir:   t.TempDir(),
	}
	cfg.Routing.IncludeDefaultGroup = true
	cfg.Routing.ChannelGroups = []proxyconfig.RoutingChannelGroup{
		{
			Name:  "team-pass",
			Match: proxyconfig.ChannelGroupMatch{Channels: []string{"Pass Channel"}},
		},
		{
			Name:  "team-drop",
			Match: proxyconfig.ChannelGroupMatch{Channels: []string{"Drop Channel"}},
		},
	}
	cfg.SanitizeRouting()

	manager := auth.NewManager(nil, nil, nil)
	manager.SetConfig(cfg)

	registerAuth := func(id, label, tier string, models []*registry.ModelInfo) {
		attrs := map[string]string{}
		if tier != "" {
			attrs["codex_service_tier"] = tier
		}
		a := &auth.Auth{
			ID:         id,
			Label:      label,
			Provider:   "codex",
			Status:     auth.StatusActive,
			Attributes: attrs,
			Metadata:   map[string]any{"access_token": "tok-" + id},
		}
		if _, err := manager.Register(context.Background(), a); err != nil {
			t.Fatalf("register %s: %v", id, err)
		}
		reg := registry.GetGlobalRegistry()
		reg.RegisterClient(id, "codex", models)
		t.Cleanup(func() { reg.UnregisterClient(id) })
	}

	registerAuth(authPassID, "Pass Channel", "pass", []*registry.ModelInfo{
		{ID: modelFast, Object: "model", OwnedBy: "openai", Type: "codex"},
		{ID: modelNoTier, Object: "model", OwnedBy: "openai", Type: "codex"},
		{ID: modelGroupOnly, Object: "model", OwnedBy: "openai", Type: "codex"},
	})
	registerAuth(authDropID, "Drop Channel", "drop", []*registry.ModelInfo{
		{ID: modelFast, Object: "model", OwnedBy: "openai", Type: "codex"},
		{ID: modelDropOnly, Object: "model", OwnedBy: "openai", Type: "codex"},
	})
	registerAuth(authPriorityID, "Priority Channel", "priority", []*registry.ModelInfo{
		{ID: modelForcedOnly, Object: "model", OwnedBy: "openai", Type: "codex"},
	})

	modeldiscovery.Store(identity.SystemTenantID, "codex", []*sdkmodelcatalog.ModelInfo{
		{
			ID:                   modelFast,
			DisplayName:          "GPT Codex Cat Fast",
			Description:          "Fast-capable upstream model",
			AdditionalSpeedTiers: []string{"fast"},
			ServiceTiers: []sdkmodelcatalog.CodexServiceTier{
				{ID: "default", Name: "Standard", Description: "Standard speed"},
				{ID: "priority", Name: "Fast", Description: "Fast priority speed"},
			},
		},
		{
			ID:                   modelDropOnly,
			AdditionalSpeedTiers: []string{"fast"},
			ServiceTiers: []sdkmodelcatalog.CodexServiceTier{
				{ID: "default", Name: "Standard", Description: "Standard speed"},
				{ID: "priority", Name: "Fast", Description: "Fast priority speed"},
			},
		},
		{
			ID:                   modelForcedOnly,
			AdditionalSpeedTiers: []string{"fast"},
			ServiceTiers: []sdkmodelcatalog.CodexServiceTier{
				{ID: "default", Name: "Standard", Description: "Standard speed"},
				{ID: "priority", Name: "Fast", Description: "Fast priority speed"},
			},
		},
		{
			ID:          modelNoTier,
			DisplayName: "GPT Codex Cat Plain",
		},
		{
			ID: modelGroupOnly,
		},
	})

	server := NewServer(cfg, manager, sdkaccess.NewManager(), filepath.Join(t.TempDir(), "config.yaml"), WithRequestLoggerFactory(nil))

	doGet := func(path, key, userAgent, ifNoneMatch string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		if userAgent != "" {
			req.Header.Set("User-Agent", userAgent)
		}
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		rec := httptest.NewRecorder()
		server.engine.ServeHTTP(rec, req)
		return rec
	}

	// 1. Auth enforcement.
	for _, path := range []string{"/v1/codex/model-catalog", "/team-pass/v1/codex/model-catalog"} {
		if rec := doGet(path, "", "", ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s without key status = %d, want 401", path, rec.Code)
		}
		if rec := doGet(path, "sk-wrong", "", ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s with wrong key status = %d, want 401", path, rec.Code)
		}
	}

	// 2. Root catalog: Fast only on models with upstream tier data AND a routable pass auth.
	rootRec := doGet("/v1/codex/model-catalog?client_version=0.179.0", "sk-catalog-valid", "claude-cli/1.0", "")
	if rootRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/codex/model-catalog status = %d body = %s", rootRec.Code, rootRec.Body.String())
	}
	rootETag := rootRec.Header().Get("ETag")
	if rootETag == "" {
		t.Fatal("missing ETag header on codex model catalog")
	}
	if vary := rootRec.Header().Get("Vary"); vary == "" {
		t.Fatal("missing Vary header on codex model catalog")
	}
	var rootResp codexCatalogTestResponse
	if err := json.Unmarshal(rootRec.Body.Bytes(), &rootResp); err != nil {
		t.Fatalf("unmarshal root catalog: %v", err)
	}
	bySlug := codexCatalogBySlug(rootResp.Models)
	for _, slug := range []string{modelFast, modelNoTier, modelGroupOnly, modelDropOnly, modelForcedOnly} {
		if _, ok := bySlug[slug]; !ok {
			t.Fatalf("missing %s in root catalog: %v", slug, bySlug)
		}
	}
	if !slices.Equal(bySlug[modelFast].AdditionalSpeedTiers, []string{"fast"}) || len(bySlug[modelFast].ServiceTiers) != 2 || bySlug[modelFast].ServiceTiers[1].ID != "priority" {
		t.Fatalf("modelFast tiers = %#v / %#v, want fast+priority", bySlug[modelFast].AdditionalSpeedTiers, bySlug[modelFast].ServiceTiers)
	}
	for _, noFast := range []string{modelNoTier, modelDropOnly, modelForcedOnly} {
		if len(bySlug[noFast].AdditionalSpeedTiers) != 0 || len(bySlug[noFast].ServiceTiers) != 0 {
			t.Fatalf("%s unexpectedly got Fast tiers: %#v / %#v", noFast, bySlug[noFast].AdditionalSpeedTiers, bySlug[noFast].ServiceTiers)
		}
	}

	// 3. ETag / 304 behavior (exact, weak, multi-value, wildcard).
	for _, inm := range []string{rootETag, "W/" + rootETag, `"other", ` + rootETag, "*"} {
		notMod := doGet("/v1/codex/model-catalog", "sk-catalog-valid", "", inm)
		if notMod.Code != http.StatusNotModified {
			t.Fatalf("If-None-Match=%s status = %d, want 304", inm, notMod.Code)
		}
		if notMod.Body.Len() != 0 {
			t.Fatalf("If-None-Match=%s returned non-empty body: %s", inm, notMod.Body.String())
		}
		if notMod.Header().Get("ETag") != rootETag {
			t.Fatalf("If-None-Match=%s ETag = %q, want %q", inm, notMod.Header().Get("ETag"), rootETag)
		}
	}

	// 4. Grouped route filtering and Fast scoping:
	// team-drop only reaches authDropID (drop), so even modelFast has NO Fast tier there.
	dropRec := doGet("/team-drop/v1/codex/model-catalog", "sk-catalog-valid", "", "")
	if dropRec.Code != http.StatusOK {
		t.Fatalf("GET /team-drop/v1/codex/model-catalog status = %d body = %s", dropRec.Code, dropRec.Body.String())
	}
	var dropResp codexCatalogTestResponse
	if err := json.Unmarshal(dropRec.Body.Bytes(), &dropResp); err != nil {
		t.Fatalf("unmarshal team-drop catalog: %v", err)
	}
	dropBySlug := codexCatalogBySlug(dropResp.Models)
	if _, ok := dropBySlug[modelGroupOnly]; ok {
		t.Fatalf("team-drop leaked modelGroupOnly")
	}
	if _, ok := dropBySlug[modelFast]; !ok {
		t.Fatalf("team-drop missing modelFast")
	}
	if len(dropBySlug[modelFast].AdditionalSpeedTiers) != 0 || len(dropBySlug[modelFast].ServiceTiers) != 0 {
		t.Fatalf("team-drop modelFast unexpectedly got Fast tiers: %#v / %#v", dropBySlug[modelFast].AdditionalSpeedTiers, dropBySlug[modelFast].ServiceTiers)
	}

	// team-pass reaches authPassID (pass), so modelFast has Fast tiers and drop-only model is absent.
	passRec := doGet("/team-pass/v1/codex/model-catalog", "sk-catalog-valid", "", "")
	if passRec.Code != http.StatusOK {
		t.Fatalf("GET /team-pass/v1/codex/model-catalog status = %d body = %s", passRec.Code, passRec.Body.String())
	}
	var passResp codexCatalogTestResponse
	if err := json.Unmarshal(passRec.Body.Bytes(), &passResp); err != nil {
		t.Fatalf("unmarshal team-pass catalog: %v", err)
	}
	passBySlug := codexCatalogBySlug(passResp.Models)
	if _, ok := passBySlug[modelDropOnly]; ok {
		t.Fatalf("team-pass leaked modelDropOnly")
	}
	if !slices.Equal(passBySlug[modelFast].AdditionalSpeedTiers, []string{"fast"}) {
		t.Fatalf("team-pass modelFast missing Fast tier: %#v", passBySlug[modelFast].AdditionalSpeedTiers)
	}

	// 5. /v1/models response shape remains unchanged and without speed tiers.
	modelsRec := doGet("/v1/models", "sk-catalog-valid", "", "")
	if modelsRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/models status = %d body = %s", modelsRec.Code, modelsRec.Body.String())
	}
	var modelsResp struct {
		Object string                   `json:"object"`
		Data   []map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(modelsRec.Body.Bytes(), &modelsResp); err != nil {
		t.Fatalf("unmarshal /v1/models: %v", err)
	}
	if modelsResp.Object != "list" {
		t.Fatalf("/v1/models object = %q, want list", modelsResp.Object)
	}
	for _, item := range modelsResp.Data {
		if _, has := item["service_tiers"]; has {
			t.Fatalf("/v1/models unexpectedly included service_tiers: %#v", item)
		}
		if _, has := item["additional_speed_tiers"]; has {
			t.Fatalf("/v1/models unexpectedly included additional_speed_tiers: %#v", item)
		}
	}

	// 6. Unlisting a model removes it from catalog and rotates ETag.
	registry.GetGlobalRegistry().UnregisterClient(authPriorityID)
	afterRec := doGet("/v1/codex/model-catalog", "sk-catalog-valid", "", rootETag)
	if afterRec.Code != http.StatusOK {
		t.Fatalf("after unlisting status = %d, want 200 (ETag must change)", afterRec.Code)
	}
	if afterRec.Header().Get("ETag") == rootETag {
		t.Fatalf("ETag did not change after unlisting model")
	}
	var afterResp codexCatalogTestResponse
	if err := json.Unmarshal(afterRec.Body.Bytes(), &afterResp); err != nil {
		t.Fatalf("unmarshal after catalog: %v", err)
	}
	if _, ok := codexCatalogBySlug(afterResp.Models)[modelForcedOnly]; ok {
		t.Fatalf("unlisted model %s still present in catalog", modelForcedOnly)
	}

	// 7. Scoped API key metadata (allowed-models / allowed-channels) filters both
	// model visibility and Fast eligibility.
	scopedRouter := gin.New()
	openaiHandler := server.newTestOpenAIHandler()
	scopedRouter.GET("/v1/codex/model-catalog", func(c *gin.Context) {
		c.Set("tenantID", identity.SystemTenantID)
		c.Set("accessMetadata", map[string]string{
			"allowed-models":   modelFast + "," + modelNoTier,
			"allowed-channels": "Drop Channel",
		})
		server.codexModelCatalogHandler(openaiHandler)(c)
	})
	scopedRec := httptest.NewRecorder()
	scopedRouter.ServeHTTP(scopedRec, httptest.NewRequest(http.MethodGet, "/v1/codex/model-catalog", nil))
	if scopedRec.Code != http.StatusOK {
		t.Fatalf("scoped catalog status = %d body = %s", scopedRec.Code, scopedRec.Body.String())
	}
	var scopedResp codexCatalogTestResponse
	if err := json.Unmarshal(scopedRec.Body.Bytes(), &scopedResp); err != nil {
		t.Fatalf("unmarshal scoped catalog: %v", err)
	}
	scopedBySlug := codexCatalogBySlug(scopedResp.Models)
	if len(scopedBySlug) != 1 {
		t.Fatalf("scoped catalog models = %#v, want only modelFast", scopedBySlug)
	}
	if len(scopedBySlug[modelFast].AdditionalSpeedTiers) != 0 || len(scopedBySlug[modelFast].ServiceTiers) != 0 {
		t.Fatalf("scoped catalog restricted to Drop Channel still exposed Fast: %#v / %#v", scopedBySlug[modelFast].AdditionalSpeedTiers, scopedBySlug[modelFast].ServiceTiers)
	}

	// 8. Empty scoped catalog returns {"models":[]} (never null) with ETag / 304.
	emptyRouter := gin.New()
	emptyRouter.GET("/v1/codex/model-catalog", func(c *gin.Context) {
		c.Set("tenantID", identity.SystemTenantID)
		c.Set("accessMetadata", map[string]string{
			"allowed-models": "non-existent-model",
		})
		server.codexModelCatalogHandler(openaiHandler)(c)
	})
	emptyRec := httptest.NewRecorder()
	emptyRouter.ServeHTTP(emptyRec, httptest.NewRequest(http.MethodGet, "/v1/codex/model-catalog", nil))
	if emptyRec.Code != http.StatusOK {
		t.Fatalf("empty catalog status = %d body = %s", emptyRec.Code, emptyRec.Body.String())
	}
	if emptyRec.Body.String() != `{"models":[]}` {
		t.Fatalf("empty catalog body = %s, want {\"models\":[]}", emptyRec.Body.String())
	}
	emptyETag := emptyRec.Header().Get("ETag")
	if emptyETag == "" {
		t.Fatal("empty catalog missing ETag")
	}
	emptyReq304 := httptest.NewRequest(http.MethodGet, "/v1/codex/model-catalog", nil)
	emptyReq304.Header.Set("If-None-Match", emptyETag)
	emptyRec304 := httptest.NewRecorder()
	emptyRouter.ServeHTTP(emptyRec304, emptyReq304)
	if emptyRec304.Code != http.StatusNotModified {
		t.Fatalf("empty catalog 304 status = %d, want 304", emptyRec304.Code)
	}

	// 9. Switching pass -> drop rotates ETag and removes Fast tier.
	passAuth, ok := manager.GetByID(authPassID)
	if !ok || passAuth == nil {
		t.Fatalf("missing auth %s", authPassID)
	}
	droppedAuth := passAuth.Clone()
	droppedAuth.Attributes["codex_service_tier"] = "drop"
	if _, err := manager.Update(context.Background(), droppedAuth); err != nil {
		t.Fatalf("update pass auth to drop: %v", err)
	}
	afterDropRec := doGet("/team-pass/v1/codex/model-catalog", "sk-catalog-valid", "", passRec.Header().Get("ETag"))
	if afterDropRec.Code != http.StatusOK {
		t.Fatalf("after drop status = %d, want 200 (ETag must change)", afterDropRec.Code)
	}
	if afterDropRec.Header().Get("ETag") == passRec.Header().Get("ETag") {
		t.Fatal("team-pass ETag did not rotate after pass -> drop")
	}
	var afterDropResp codexCatalogTestResponse
	if err := json.Unmarshal(afterDropRec.Body.Bytes(), &afterDropResp); err != nil {
		t.Fatalf("unmarshal after-drop catalog: %v", err)
	}
	afterDropBySlug := codexCatalogBySlug(afterDropResp.Models)
	if len(afterDropBySlug[modelFast].AdditionalSpeedTiers) != 0 || len(afterDropBySlug[modelFast].ServiceTiers) != 0 {
		t.Fatalf("after pass -> drop modelFast still exposed Fast: %#v / %#v", afterDropBySlug[modelFast].AdditionalSpeedTiers, afterDropBySlug[modelFast].ServiceTiers)
	}
}

func TestCodexModelCatalogTenantTierIsolationAndReasoningFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	modeldiscovery.ResetForTest()
	t.Cleanup(modeldiscovery.ResetForTest)

	const (
		modelShared = "gpt-codex-tenant-iso"
		sysAuthID   = "codex-sys-iso-auth"
		tenAuthID   = "codex-ten-iso-auth"
		tenantID    = "tenant-isolated"
	)

	cfg := &proxyconfig.Config{AuthDir: t.TempDir()}
	cfg.Routing.IncludeDefaultGroup = true
	cfg.SanitizeRouting()

	manager := auth.NewManager(nil, nil, nil)
	manager.SetConfig(cfg)
	reg := registry.GetGlobalRegistry()

	sysAuth := &auth.Auth{
		ID:         sysAuthID,
		Label:      "Sys Pass Channel",
		Provider:   "codex",
		Status:     auth.StatusActive,
		Attributes: map[string]string{"codex_service_tier": "pass"},
		Metadata:   map[string]any{"access_token": "tok-sys"},
	}
	tenAuth := &auth.Auth{
		ID:         tenAuthID,
		TenantID:   tenantID,
		Label:      "Tenant Pass Channel",
		Provider:   "codex",
		Status:     auth.StatusActive,
		Attributes: map[string]string{"codex_service_tier": "pass"},
		Metadata:   map[string]any{"access_token": "tok-ten"},
	}
	if _, err := manager.Register(context.Background(), sysAuth); err != nil {
		t.Fatalf("register sys auth: %v", err)
	}
	if _, err := manager.Register(context.Background(), tenAuth); err != nil {
		t.Fatalf("register tenant auth: %v", err)
	}
	reg.RegisterClient(sysAuthID, "codex", []*registry.ModelInfo{{ID: modelShared, Object: "model", OwnedBy: "openai", Type: "codex"}})
	reg.RegisterClient(tenAuthID, "codex", []*registry.ModelInfo{{ID: modelShared, Object: "model", OwnedBy: "openai", Type: "codex"}})
	t.Cleanup(func() {
		reg.UnregisterClient(sysAuthID)
		reg.UnregisterClient(tenAuthID)
	})

	modeldiscovery.Store(identity.SystemTenantID, "codex", []*sdkmodelcatalog.ModelInfo{
		{
			ID:                   modelShared,
			AdditionalSpeedTiers: []string{"fast"},
			ServiceTiers: []sdkmodelcatalog.CodexServiceTier{
				{ID: "default", Name: "Standard", Description: "Standard speed"},
				{ID: "priority", Name: "Fast", Description: "Fast priority speed"},
			},
			Thinking: &sdkmodelcatalog.ThinkingSupport{Levels: []string{"low", "high"}},
		},
	})

	server := NewServer(cfg, manager, sdkaccess.NewManager(), filepath.Join(t.TempDir(), "config.yaml"), WithRequestLoggerFactory(nil))
	openaiHandler := server.newTestOpenAIHandler()
	fetchForTenant := func(tid string) codexCatalogTestResponse {
		t.Helper()
		router := gin.New()
		router.GET("/v1/codex/model-catalog", func(c *gin.Context) {
			c.Set("tenantID", tid)
			server.codexModelCatalogHandler(openaiHandler)(c)
		})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/codex/model-catalog", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("tenant=%s status=%d body=%s", tid, rec.Code, rec.Body.String())
		}
		var resp codexCatalogTestResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("tenant=%s unmarshal: %v", tid, err)
		}
		return resp
	}

	// System tenant receives its discovery speed tiers and thinking levels.
	sysEntry := codexCatalogBySlug(fetchForTenant(identity.SystemTenantID).Models)[modelShared]
	if !slices.Equal(sysEntry.AdditionalSpeedTiers, []string{"fast"}) || len(sysEntry.ServiceTiers) != 2 {
		t.Fatalf("system tenant tiers = %#v / %#v", sysEntry.AdditionalSpeedTiers, sysEntry.ServiceTiers)
	}
	var gotEfforts []string
	for _, level := range sysEntry.SupportedReasoningLevels {
		gotEfforts = append(gotEfforts, level.Effort)
	}
	if !slices.Equal(gotEfforts, []string{"low", "high"}) {
		t.Fatalf("system tenant reasoning levels = %v, want [low high]", gotEfforts)
	}

	// Non-system tenant has no discovery snapshot of its own and must not inherit
	// speed tier metadata from the system tenant or global registry.
	tenEntry := codexCatalogBySlug(fetchForTenant(tenantID).Models)[modelShared]
	if len(tenEntry.AdditionalSpeedTiers) != 0 || len(tenEntry.ServiceTiers) != 0 {
		t.Fatalf("non-system tenant leaked speed tiers: %#v / %#v", tenEntry.AdditionalSpeedTiers, tenEntry.ServiceTiers)
	}
}

func TestCodexModelCatalogSanitizesInputModalities(t *testing.T) {
	gin.SetMode(gin.TestMode)
	initDisabledModelTestDB(t)
	modeldiscovery.ResetForTest()
	t.Cleanup(modeldiscovery.ResetForTest)

	const (
		authID         = "codex-mod-auth"
		modelMixed     = "gpt-codex-mod-mixed"
		modelTextOnly  = "gpt-codex-mod-text"
		modelAllUnsupp = "gpt-codex-mod-unsupported"
	)

	mixed := []string{"text", "image", "file", "video"}
	textOnly := []string{"text"}
	unsupp := []string{"file", "video", "audio"}
	for _, tc := range []struct {
		id   string
		mods []string
	}{
		{modelMixed, mixed},
		{modelTextOnly, textOnly},
		{modelAllUnsupp, unsupp},
	} {
		mods := append([]string(nil), tc.mods...)
		if _, err := modelconfigsettings.UpsertConfig(modelconfigsettings.UpsertConfigInput{
			ModelID:         tc.id,
			Scope:           "active",
			OwnedBy:         "openai",
			Enabled:         true,
			InputModalities: &mods,
			PricingMode:     "call",
		}); err != nil {
			t.Fatalf("UpsertConfig(%s): %v", tc.id, err)
		}
	}

	cfg := &proxyconfig.Config{
		SDKConfig: sdkconfig.SDKConfig{APIKeys: []string{"sk-mod-valid"}},
		AuthDir:   t.TempDir(),
	}
	cfg.Routing.IncludeDefaultGroup = true
	cfg.SanitizeRouting()
	manager := auth.NewManager(nil, nil, nil)
	manager.SetConfig(cfg)
	if _, err := manager.Register(context.Background(), &auth.Auth{
		ID:       authID,
		Label:    "Mod Channel",
		Provider: "codex",
		Status:   auth.StatusActive,
		Metadata: map[string]any{"access_token": "tok-mod"},
	}); err != nil {
		t.Fatalf("register auth: %v", err)
	}
	reg := registry.GetGlobalRegistry()
	reg.RegisterClient(authID, "codex", []*registry.ModelInfo{
		{ID: modelMixed, Object: "model", OwnedBy: "openai", Type: "codex"},
		{ID: modelTextOnly, Object: "model", OwnedBy: "openai", Type: "codex"},
		{ID: modelAllUnsupp, Object: "model", OwnedBy: "openai", Type: "codex"},
	})
	t.Cleanup(func() { reg.UnregisterClient(authID) })

	server := NewServer(cfg, manager, sdkaccess.NewManager(), filepath.Join(t.TempDir(), "config.yaml"), WithRequestLoggerFactory(nil))

	req := httptest.NewRequest(http.MethodGet, "/v1/codex/model-catalog", nil)
	req.Header.Set("Authorization", "Bearer sk-mod-valid")
	rec := httptest.NewRecorder()
	server.engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/codex/model-catalog status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp codexCatalogTestResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal catalog: %v", err)
	}
	bySlug := codexCatalogBySlug(resp.Models)

	for _, tc := range []struct {
		id   string
		want []string
	}{
		{modelMixed, []string{"text", "image"}},
		{modelTextOnly, []string{"text"}},
		{modelAllUnsupp, []string{"text", "image"}},
	} {
		entry, ok := bySlug[tc.id]
		if !ok {
			t.Fatalf("missing model %s in catalog", tc.id)
		}
		if !slices.Equal(entry.InputModalities, tc.want) {
			t.Fatalf("%s top-level input_modalities = %v, want %v", tc.id, entry.InputModalities, tc.want)
		}
		if !slices.Equal(entry.ModelMessages.InputModalities, tc.want) {
			t.Fatalf("%s model_messages.input_modalities = %v, want %v", tc.id, entry.ModelMessages.InputModalities, tc.want)
		}
	}

	// /v1/models and model config rows must keep the original modalities unchanged.
	modelsReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	modelsReq.Header.Set("Authorization", "Bearer sk-mod-valid")
	modelsRec := httptest.NewRecorder()
	server.engine.ServeHTTP(modelsRec, modelsReq)
	if modelsRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/models status=%d body=%s", modelsRec.Code, modelsRec.Body.String())
	}
	var modelsResp struct {
		Data []struct {
			ID              string   `json:"id"`
			InputModalities []string `json:"input_modalities"`
		} `json:"data"`
	}
	if err := json.Unmarshal(modelsRec.Body.Bytes(), &modelsResp); err != nil {
		t.Fatalf("unmarshal /v1/models: %v", err)
	}
	foundMixed := false
	for _, item := range modelsResp.Data {
		if item.ID == modelMixed {
			foundMixed = true
			if !slices.Equal(item.InputModalities, mixed) {
				t.Fatalf("/v1/models %s input_modalities = %v, want original %v", modelMixed, item.InputModalities, mixed)
			}
		}
	}
	if !foundMixed {
		t.Fatalf("/v1/models missing %s", modelMixed)
	}
}

func TestCodexModelCatalogHidesDisabledPlainAndMappedTargets(t *testing.T) {
	gin.SetMode(gin.TestMode)
	initDisabledModelTestDB(t)
	modeldiscovery.ResetForTest()
	t.Cleanup(modeldiscovery.ResetForTest)

	const (
		authID       = "codex-disabled-auth"
		modelPlain   = "gpt-codex-plain-disable"
		modelTarget  = "gpt-codex-mapped-target"
		modelAlias   = "gpt-codex-mapped-alias"
		modelKeep    = "gpt-codex-mapped-keep"
		channelGroup = "team-ccswitch"
	)

	cfg := &proxyconfig.Config{
		SDKConfig: sdkconfig.SDKConfig{APIKeys: []string{"sk-dis-valid"}},
		AuthDir:   t.TempDir(),
	}
	cfg.Routing.IncludeDefaultGroup = true
	cfg.Routing.ChannelGroups = []proxyconfig.RoutingChannelGroup{
		{
			Name:  channelGroup,
			Match: proxyconfig.ChannelGroupMatch{Channels: []string{"Disable Channel"}},
		},
	}
	cfg.SanitizeRouting()

	manager := auth.NewManager(nil, nil, nil)
	manager.SetConfig(cfg)
	if _, err := manager.Register(context.Background(), &auth.Auth{
		ID:       authID,
		Label:    "Disable Channel",
		Provider: "codex",
		Status:   auth.StatusActive,
		Metadata: map[string]any{"access_token": "tok-dis"},
	}); err != nil {
		t.Fatalf("register auth: %v", err)
	}
	reg := registry.GetGlobalRegistry()
	reg.RegisterClient(authID, "codex", []*registry.ModelInfo{
		{ID: modelPlain, Object: "model", OwnedBy: "openai", Type: "codex"},
		{ID: modelTarget, Object: "model", OwnedBy: "openai", Type: "codex"},
		{ID: modelKeep, Object: "model", OwnedBy: "openai", Type: "codex"},
	})
	t.Cleanup(func() { reg.UnregisterClient(authID) })

	server := NewServer(cfg, manager, sdkaccess.NewManager(), filepath.Join(t.TempDir(), "config.yaml"), WithRequestLoggerFactory(nil))
	openaiHandler := server.newTestOpenAIHandler()

	// 1. Plain model disabled in panel config disappears and rotates ETag.
	fetchRoot := func(ifNoneMatch string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/v1/codex/model-catalog", nil)
		req.Header.Set("Authorization", "Bearer sk-dis-valid")
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		rec := httptest.NewRecorder()
		server.engine.ServeHTTP(rec, req)
		return rec
	}
	beforePlain := fetchRoot("")
	if beforePlain.Code != http.StatusOK {
		t.Fatalf("initial root status=%d body=%s", beforePlain.Code, beforePlain.Body.String())
	}
	var beforePlainResp codexCatalogTestResponse
	if err := json.Unmarshal(beforePlain.Body.Bytes(), &beforePlainResp); err != nil {
		t.Fatalf("unmarshal before plain: %v", err)
	}
	if _, ok := codexCatalogBySlug(beforePlainResp.Models)[modelPlain]; !ok {
		t.Fatalf("expected %s before disable", modelPlain)
	}
	plainETag := beforePlain.Header().Get("ETag")

	seedModelConfig(t, modelPlain, false)
	afterPlain := fetchRoot(plainETag)
	if afterPlain.Code != http.StatusOK {
		t.Fatalf("after disabling plain model status=%d, want 200", afterPlain.Code)
	}
	if afterPlain.Header().Get("ETag") == plainETag {
		t.Fatal("ETag did not rotate after disabling plain model")
	}
	var afterPlainResp codexCatalogTestResponse
	if err := json.Unmarshal(afterPlain.Body.Bytes(), &afterPlainResp); err != nil {
		t.Fatalf("unmarshal after plain: %v", err)
	}
	if _, ok := codexCatalogBySlug(afterPlainResp.Models)[modelPlain]; ok {
		t.Fatalf("disabled model %s still present in catalog", modelPlain)
	}

	// 2. CcSwitch Codex route renaming target -> alias hides alias when target is disabled,
	// and restores alias when target is re-enabled.
	routeCtx := &internalrouting.PathRouteContext{
		RoutePath: "/" + channelGroup,
		Group:     channelGroup,
		Fallback:  "none",
		CcSwitch: &internalrouting.CcSwitchRouteContext{
			ClientType:   "codex",
			DefaultModel: modelTarget,
			ModelMappings: []internalrouting.CcSwitchModelMapping{
				{RequestModel: modelAlias, TargetModel: modelTarget},
			},
		},
	}
	ccRouter := gin.New()
	ccRouter.GET("/v1/codex/model-catalog", func(c *gin.Context) {
		c.Set("tenantID", identity.SystemTenantID)
		c.Set(internalrouting.GinPathRouteContextKey, routeCtx)
		server.codexModelCatalogHandler(openaiHandler)(c)
	})
	fetchCC := func() codexCatalogTestResponse {
		t.Helper()
		rec := httptest.NewRecorder()
		ccRouter.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/codex/model-catalog", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("ccswitch catalog status=%d body=%s", rec.Code, rec.Body.String())
		}
		var resp codexCatalogTestResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal ccswitch catalog: %v", err)
		}
		return resp
	}

	if _, ok := codexCatalogBySlug(fetchCC().Models)[modelAlias]; !ok {
		t.Fatalf("expected alias %s before disabling target", modelAlias)
	}
	seedModelConfig(t, modelTarget, false)
	disabledBySlug := codexCatalogBySlug(fetchCC().Models)
	if _, ok := disabledBySlug[modelAlias]; ok {
		t.Fatalf("alias %s remained visible after target %s was disabled", modelAlias, modelTarget)
	}
	if _, ok := disabledBySlug[modelKeep]; !ok {
		t.Fatalf("enabled model %s disappeared unexpectedly", modelKeep)
	}
	seedModelConfig(t, modelTarget, true)
	if _, ok := codexCatalogBySlug(fetchCC().Models)[modelAlias]; !ok {
		t.Fatalf("alias %s did not return after target %s was re-enabled", modelAlias, modelTarget)
	}
}
