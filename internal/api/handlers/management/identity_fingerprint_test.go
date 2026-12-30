package management

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/grokclientver"
	identitypkg "github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identityfingerprint"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

func TestGetCodexFingerprintRecommendationsReturnsLogDerivedCandidates(t *testing.T) {
	gin.SetMode(gin.TestMode)

	dbPath := filepath.Join(t.TempDir(), "usage.db")
	if err := usage.InitDB(dbPath, config.RequestLogStorageConfig{
		StoreContent:           true,
		ContentRetentionDays:   30,
		CleanupIntervalMinutes: 1440,
	}, time.UTC); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(usage.CloseDB)

	detail, err := json.Marshal(map[string]any{
		"client": map[string]any{
			"ip":     "203.0.113.20",
			"method": "POST",
			"path":   "/v1/responses",
			"host":   "relay.test",
			"fingerprint_headers": map[string][]string{
				"User-Agent":            {"codex-tui/0.125.0 (Mac OS 26.5; arm64)"},
				"Version":               {"0.125.0"},
				"Originator":            {"codex-tui"},
				"X-Codex-Beta-Features": {"exec_command_v2"},
				"Session_id":            {"session-handler-secret"},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal detail: %v", err)
	}
	usage.InsertLogWithDetails("sk-test", "Primary", "gpt-5.4", "codex", "Codex", "auth-1", false, time.Now().UTC(), 100, 10, usage.TokenStats{
		InputTokens: 1, OutputTokens: 1, TotalTokens: 2,
	}, "", "", string(detail))

	h := &Handler{cfg: &config.Config{}}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/identity-fingerprint/codex/recommendations?days=7&limit=20", nil)

	h.GetCodexFingerprintRecommendations(c)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}

	var payload struct {
		Items []struct {
			Count       int `json:"count"`
			Recommended struct {
				Enabled       bool              `json:"enabled"`
				UserAgent     string            `json:"user-agent"`
				Version       string            `json:"version"`
				Originator    string            `json:"originator"`
				BetaFeatures  string            `json:"x-codex-beta-features"`
				SessionID     string            `json:"session-id"`
				CustomHeaders map[string]string `json:"custom-headers"`
			} `json:"recommended"`
			IgnoredHeaders map[string]string `json:"ignored_headers"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if len(payload.Items) != 1 {
		t.Fatalf("items length = %d, want 1", len(payload.Items))
	}
	item := payload.Items[0]
	if item.Count != 1 {
		t.Fatalf("Count = %d, want 1", item.Count)
	}
	if !item.Recommended.Enabled {
		t.Fatalf("recommended fingerprint should enable Codex identity")
	}
	if item.Recommended.UserAgent != "codex-tui/0.125.0 (Mac OS 26.5; arm64)" {
		t.Fatalf("user-agent = %q", item.Recommended.UserAgent)
	}
	if item.Recommended.Version != "0.125.0" {
		t.Fatalf("version = %q", item.Recommended.Version)
	}
	if item.Recommended.SessionID != "" {
		t.Fatalf("session-id = %q, want empty", item.Recommended.SessionID)
	}
	if item.Recommended.BetaFeatures != "exec_command_v2" {
		t.Fatalf("x-codex-beta-features = %q", item.Recommended.BetaFeatures)
	}
	if _, exists := item.Recommended.CustomHeaders["X-Codex-Beta-Features"]; exists {
		t.Fatalf("X-Codex-Beta-Features must be returned as a managed field, not a custom header")
	}
	if item.IgnoredHeaders["Session_id"] == "session-handler-secret" {
		t.Fatalf("session id must be masked in ignored headers")
	}
}

func TestListAuthFilesIncludesIdentityFingerprintSummary(t *testing.T) {
	gin.SetMode(gin.TestMode)

	dbPath := filepath.Join(t.TempDir(), "usage.db")
	if err := usage.InitDB(dbPath, config.RequestLogStorageConfig{
		StoreContent:           true,
		ContentRetentionDays:   30,
		CleanupIntervalMinutes: 1440,
	}, time.UTC); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(usage.CloseDB)

	authPath := filepath.Join(t.TempDir(), "claude-oauth.json")
	if err := writeTestAuthFile(authPath); err != nil {
		t.Fatalf("write auth file: %v", err)
	}
	auth := &coreauth.Auth{
		ID:       "claude-oauth-1",
		FileName: "claude-oauth.json",
		Provider: "claude",
		Attributes: map[string]string{
			"path": authPath,
		},
		Metadata: map[string]any{
			"email": "claude@example.com",
		},
	}
	identity := usage.ResolveAuthSubjectIdentity(auth)
	if identity == nil || identity.ID == "" {
		t.Fatal("expected auth subject identity")
	}
	if err := usage.UpsertIdentityFingerprint(&identityfingerprint.LearnedRecord{
		Provider:        identityfingerprint.ProviderClaude,
		AccountKey:      identity.ID,
		AuthSubjectID:   identity.ID,
		ClientProduct:   "claude-cli",
		Version:         "2.1.170",
		Fields:          map[string]string{identityfingerprint.FieldUserAgent: "claude-cli/2.1.170 (external, cli)"},
		ObservedHeaders: map[string]string{"User-Agent": "claude-cli/2.1.170 (external, cli)"},
		CreatedAt:       time.Date(2026, 6, 23, 1, 0, 0, 0, time.UTC),
		UpdatedAt:       time.Date(2026, 6, 23, 1, 1, 0, 0, time.UTC),
		LastSeenAt:      time.Date(2026, 6, 23, 1, 2, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("UpsertIdentityFingerprint: %v", err)
	}

	store := &memoryAuthStore{}
	manager := coreauth.NewManager(store, nil, nil)
	if _, err := manager.Register(context.Background(), auth); err != nil {
		t.Fatalf("register auth: %v", err)
	}
	h := &Handler{
		cfg: &config.Config{IdentityFingerprint: config.IdentityFingerprintConfig{
			Claude: config.ClaudeIdentityFingerprintConfig{Enabled: true},
		}},
		authManager: manager,
	}

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/auth-files", nil)

	h.ListAuthFiles(c)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var payload struct {
		Files []struct {
			ID                         string `json:"id"`
			IdentityFingerprintSummary struct {
				Provider      string         `json:"provider"`
				AccountKey    string         `json:"account_key"`
				PrimarySource string         `json:"primary_source"`
				Learned       bool           `json:"learned"`
				LearnedFields int            `json:"learned_fields"`
				SourceCounts  map[string]int `json:"source_counts"`
				Version       string         `json:"version"`
			} `json:"identity_fingerprint_summary"`
		} `json:"files"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if len(payload.Files) != 1 {
		t.Fatalf("files length = %d, want 1", len(payload.Files))
	}
	summary := payload.Files[0].IdentityFingerprintSummary
	if summary.Provider != "claude" || summary.AccountKey != identity.ID {
		t.Fatalf("summary identity = %+v, want provider/account %s", summary, identity.ID)
	}
	if !summary.Learned || summary.PrimarySource != "learned" || summary.Version != "2.1.170" {
		t.Fatalf("summary learned/source/version = %+v", summary)
	}
	if summary.SourceCounts["learned"] != 2 || summary.SourceCounts["builtin_default"] == 0 {
		t.Fatalf("source counts = %#v, want learned and builtin_default fallback fields", summary.SourceCounts)
	}
}

func TestGetIdentityFingerprintAccountReturnsLearnedPresetAndBuiltinDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)

	dbPath := filepath.Join(t.TempDir(), "usage.db")
	if err := usage.InitDB(dbPath, config.RequestLogStorageConfig{
		StoreContent:           true,
		ContentRetentionDays:   30,
		CleanupIntervalMinutes: 1440,
	}, time.UTC); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(usage.CloseDB)

	manager, accountKey := registerIdentityFingerprintTestAuth(t, "codex", "codex-test-account")
	if err := usage.UpsertIdentityFingerprint(&identityfingerprint.LearnedRecord{
		Provider:      identityfingerprint.ProviderCodex,
		AccountKey:    accountKey,
		AuthSubjectID: accountKey,
		// The learned sample is the current CLI on purpose: a legacy codex-tui
		// profile is refused for outbound use, so it would never surface as the
		// effective identity this test is about.
		ClientProduct: "codex_cli_rs",
		Version:       "0.125.0",
		Fields: map[string]string{
			identityfingerprint.FieldUserAgent:       "codex_cli_rs/0.125.0 (Mac OS 26.5; arm64)",
			identityfingerprint.FieldCodexVersion:    "0.125.0",
			identityfingerprint.FieldCodexOriginator: "codex_cli_rs",
		},
		ObservedHeaders: map[string]string{
			"User-Agent": "codex_cli_rs/0.125.0 (Mac OS 26.5; arm64)",
			"Version":    "0.125.0",
			"Originator": "codex_cli_rs",
		},
		CreatedAt:  time.Date(2026, 6, 23, 2, 0, 0, 0, time.UTC),
		UpdatedAt:  time.Date(2026, 6, 23, 2, 1, 0, 0, time.UTC),
		LastSeenAt: time.Date(2026, 6, 23, 2, 2, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("UpsertIdentityFingerprint: %v", err)
	}

	h := &Handler{authManager: manager, cfg: &config.Config{IdentityFingerprint: config.IdentityFingerprintConfig{
		Codex: config.CodexIdentityFingerprintConfig{
			Enabled:       true,
			UserAgent:     "codex-tui/0.118.0 (Mac OS 26.3.1; arm64)",
			WebsocketBeta: "responses_websockets=2026-02-06",
		},
	}}}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/identity-fingerprint/account?provider=codex&account_key="+accountKey, nil)

	h.GetIdentityFingerprintAccount(c)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var payload struct {
		Summary struct {
			PrimarySource string         `json:"primary_source"`
			SourceCounts  map[string]int `json:"source_counts"`
			LearnedFields int            `json:"learned_fields"`
		} `json:"summary"`
		Effective struct {
			Fields map[string]struct {
				Value  string `json:"value"`
				Source string `json:"source"`
			} `json:"fields"`
		} `json:"effective"`
		Learned struct {
			ObservedHeaders map[string]string `json:"observed_headers"`
		} `json:"learned"`
		Preset struct {
			UserAgent string `json:"user-agent"`
		} `json:"preset"`
		BuiltinDefault struct {
			Originator string `json:"originator"`
		} `json:"builtin_default"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if got := payload.Effective.Fields[identityfingerprint.FieldUserAgent]; got.Value != "codex_cli_rs/0.125.0 (Mac OS 26.5; arm64)" || got.Source != "learned" {
		t.Fatalf("user-agent field = %+v, want learned Codex client", got)
	}
	if got, ok := payload.Effective.Fields[identityfingerprint.FieldCodexWebsocketBeta]; ok && got.Value != "" {
		t.Fatalf("websocket beta field mixed from account preset: %+v", got)
	}
	if payload.Summary.PrimarySource != "learned" || payload.Summary.LearnedFields != 3 {
		t.Fatalf("summary = %+v, want learned primary with three learned fields", payload.Summary)
	}
	if payload.Preset.UserAgent != "codex-tui/0.118.0 (Mac OS 26.3.1; arm64)" {
		t.Fatalf("preset user-agent = %q", payload.Preset.UserAgent)
	}
	if payload.BuiltinDefault.Originator != config.DefaultCodexFingerprintOriginator {
		t.Fatalf("builtin default originator = %q", payload.BuiltinDefault.Originator)
	}
	if payload.Learned.ObservedHeaders["Version"] != "0.125.0" {
		t.Fatalf("observed headers = %#v", payload.Learned.ObservedHeaders)
	}
}

func TestGetIdentityFingerprintAccountReturnsXAIBuiltinDefaultFields(t *testing.T) {
	gin.SetMode(gin.TestMode)

	dbPath := filepath.Join(t.TempDir(), "usage.db")
	if err := usage.InitDB(dbPath, config.RequestLogStorageConfig{
		StoreContent:           true,
		ContentRetentionDays:   30,
		CleanupIntervalMinutes: 1440,
	}, time.UTC); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(usage.CloseDB)

	manager, accountKey := registerIdentityFingerprintTestAuth(t, "xai", "xai-test-account")
	h := &Handler{authManager: manager, cfg: &config.Config{IdentityFingerprint: config.IdentityFingerprintConfig{
		XAI: config.XAIIdentityFingerprintConfig{Enabled: true},
	}}}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/identity-fingerprint/account?provider=xai&account_key="+accountKey, nil)

	h.GetIdentityFingerprintAccount(c)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var payload struct {
		Summary struct {
			PrimarySource   string         `json:"primary_source"`
			SourceCounts    map[string]int `json:"source_counts"`
			EffectiveFields int            `json:"effective_fields"`
			Learned         bool           `json:"learned"`
			Version         string         `json:"version"`
		} `json:"summary"`
		Effective struct {
			Fields map[string]struct {
				Value  string `json:"value"`
				Source string `json:"source"`
			} `json:"fields"`
		} `json:"effective"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if payload.Summary.Learned {
		t.Fatalf("summary learned = true, want false")
	}
	if payload.Summary.PrimarySource != "builtin_default" || payload.Summary.EffectiveFields != 3 {
		t.Fatalf("summary = %+v, want three builtin default fields", payload.Summary)
	}
	if payload.Summary.Version != grokclientver.Current() {
		t.Fatalf("summary version = %q, want %q", payload.Summary.Version, grokclientver.Current())
	}
	if payload.Summary.SourceCounts["builtin_default"] != 3 {
		t.Fatalf("source counts = %#v, want three builtin default fields", payload.Summary.SourceCounts)
	}
	if got := payload.Effective.Fields[identityfingerprint.FieldUserAgent]; got.Value != identityfingerprint.XAIUserAgentAtCurrentRelease(config.DefaultXAIFingerprintUserAgent) || got.Source != "builtin_default" {
		t.Fatalf("user-agent field = %+v, want xAI builtin default", got)
	}
	if got := payload.Effective.Fields[identityfingerprint.FieldXAIClientIdentifier]; got.Value != config.DefaultXAIFingerprintClientIdentifier || got.Source != "builtin_default" {
		t.Fatalf("client identifier field = %+v, want xAI builtin default", got)
	}
	if got := payload.Effective.Fields[identityfingerprint.FieldXAIClientVersion]; got.Value != grokclientver.Current() || got.Source != "builtin_default" {
		t.Fatalf("client version field = %+v, want xAI builtin default", got)
	}
}

func TestValidateCodexIdentityFingerprintRejectsMixedBundle(t *testing.T) {
	err := validateCodexIdentityFingerprint(config.CodexIdentityFingerprintConfig{
		Enabled: true, UserAgent: "codex_cli_rs/0.144.1", Originator: "Codex Desktop",
	})
	if err == nil {
		t.Fatal("mixed Codex user-agent and originator must be rejected")
	}
}

func TestBuildIdentityFingerprintSummaryUsesCodexPresetVersionWhenLearnedVersionMissing(t *testing.T) {
	learned := &identityfingerprint.LearnedRecord{
		Provider:      identityfingerprint.ProviderCodex,
		AccountKey:    "authsub_codex_desktop",
		AuthSubjectID: "authsub_codex_desktop",
		ClientProduct: "codex",
		ClientVariant: "Codex Desktop",
		Fields: map[string]string{
			identityfingerprint.FieldUserAgent:       "Codex Desktop/0.142.0 (Windows 10.0.26200; x86_64) unknown (Codex Desktop; 26.616.81150)",
			identityfingerprint.FieldCodexOriginator: "Codex Desktop",
		},
	}
	_, effective := identityfingerprint.ResolveCodex(config.CodexIdentityFingerprintConfig{
		Enabled: true,
		Version: "0.140.0",
	}, learned)

	summary := buildIdentityFingerprintSummary(
		identityfingerprint.ProviderCodex,
		"authsub_codex_desktop",
		"authsub_codex_desktop",
		learned,
		effective,
	)

	if summary.Version != "0.140.0" {
		t.Fatalf("summary version = %q, want preset version fallback", summary.Version)
	}
}

func TestBuildIdentityFingerprintSummaryUsesClaudeLearnedCLIVersion(t *testing.T) {
	learned := &identityfingerprint.LearnedRecord{
		Provider:      identityfingerprint.ProviderClaude,
		AccountKey:    "authsub_claude_cli",
		AuthSubjectID: "authsub_claude_cli",
		ClientProduct: "claude-cli",
		Fields: map[string]string{
			identityfingerprint.FieldClaudeCLIVersion: "2.1.170",
			identityfingerprint.FieldUserAgent:        "claude-cli/2.1.170 (external, cli)",
		},
	}
	_, effective := identityfingerprint.ResolveClaude(config.ClaudeIdentityFingerprintConfig{Enabled: true}, learned)

	summary := buildIdentityFingerprintSummary(
		identityfingerprint.ProviderClaude,
		"authsub_claude_cli",
		"authsub_claude_cli",
		learned,
		effective,
	)

	if summary.Version != "2.1.170" {
		t.Fatalf("summary version = %q, want learned cli-version", summary.Version)
	}
}

func registerIdentityFingerprintTestAuth(t *testing.T, provider, accountID string) (*coreauth.Manager, string) {
	t.Helper()
	manager := coreauth.NewManager(nil, nil, nil)
	registered, err := manager.Register(context.Background(), &coreauth.Auth{
		ID:       provider + "-" + accountID,
		TenantID: identitypkg.SystemTenantID,
		Provider: provider,
		Metadata: map[string]any{"account_id": accountID},
	})
	if err != nil {
		t.Fatalf("Register identity fingerprint auth: %v", err)
	}
	resolved := usage.ResolveAuthSubjectIdentity(registered)
	if resolved == nil || resolved.ID == "" {
		t.Fatal("registered auth did not resolve an account subject")
	}
	return manager, resolved.ID
}

func writeTestAuthFile(path string) error {
	return os.WriteFile(path, []byte(`{"type":"claude"}`), 0o600)
}

func TestCodexIdentityFingerprintAccountProfilesAndPolicy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	if err := usage.InitDB(filepath.Join(t.TempDir(), "usage.db"), config.RequestLogStorageConfig{}, time.UTC); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(usage.CloseDB)

	manager, accountKey := registerIdentityFingerprintTestAuth(t, "codex", "codex-profile-account")
	now := time.Now().UTC()
	for _, record := range []*identityfingerprint.LearnedRecord{
		{
			Provider:      identityfingerprint.ProviderCodex,
			AccountKey:    accountKey,
			ProfileKey:    "codex_cli_rs",
			ProfileFamily: identityfingerprint.ProfileFamilyCLI,
			ClientProduct: "codex_cli_rs",
			ClientVariant: "codex_cli_rs",
			Version:       "0.144.1",
			Fields: map[string]string{
				identityfingerprint.FieldUserAgent:       "codex_cli_rs/0.144.1 (Mac OS 26.5.2; arm64) unknown",
				identityfingerprint.FieldCodexOriginator: "codex_cli_rs",
				identityfingerprint.FieldCodexVersion:    "0.144.1",
			},
			CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour), LastSeenAt: now.Add(-time.Hour),
		},
		{
			Provider:      identityfingerprint.ProviderCodex,
			AccountKey:    accountKey,
			ProfileKey:    identityfingerprint.ProfileKeyCodexDesktop,
			ProfileFamily: identityfingerprint.ProfileFamilyDesktop,
			ClientProduct: "codex",
			ClientVariant: "Codex Desktop",
			Version:       "0.144.0",
			Fields: map[string]string{
				identityfingerprint.FieldUserAgent:         "Codex Desktop/0.144.0-alpha.4",
				identityfingerprint.FieldCodexOriginator:   "Codex Desktop",
				identityfingerprint.FieldCodexVersion:      "0.144.0",
				identityfingerprint.FieldCodexBetaFeatures: "remote_compaction_v2",
			},
			CreatedAt: now, UpdatedAt: now, LastSeenAt: now,
		},
	} {
		if err := usage.UpsertIdentityFingerprint(record); err != nil {
			t.Fatalf("UpsertIdentityFingerprint(%s): %v", record.ProfileKey, err)
		}
	}

	h := &Handler{authManager: manager, cfg: &config.Config{IdentityFingerprint: config.IdentityFingerprintConfig{
		Codex: config.CodexIdentityFingerprintConfig{
			Enabled:      true,
			UserAgent:    "Codex Desktop/global-preset",
			Originator:   "Codex Desktop",
			Version:      "9.9.9",
			BetaFeatures: "desktop_global_beta",
		},
	}}}
	getRec := httptest.NewRecorder()
	getCtx, _ := gin.CreateTestContext(getRec)
	getCtx.Request = httptest.NewRequest(http.MethodGet, "/identity-fingerprint/account?provider=codex&account_key="+accountKey, nil)
	h.GetIdentityFingerprintAccount(getCtx)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET status=%d body=%s", getRec.Code, getRec.Body.String())
	}
	var detail identityFingerprintAccountDetail
	if err := json.Unmarshal(getRec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("unmarshal GET detail: %v", err)
	}
	if len(detail.Profiles) != 2 || detail.SelectedProfileKey != "codex_cli_rs" || detail.SelectionReason != "cli_preferred" {
		t.Fatalf("GET detail = %+v", detail)
	}
	for _, profile := range detail.Profiles {
		if !profile.Selectable || profile.SelectionBlockReason != "" {
			t.Fatalf("coherent profile marked unavailable: %+v", profile)
		}
	}
	if got := detail.Effective.Fields[identityfingerprint.FieldCodexBetaFeatures].Value; got != "" {
		t.Fatalf("CLI effective beta mixed from Desktop preset: %q", got)
	}

	body := []byte(`{"provider":"codex","account_key":"` + accountKey + `","strategy":"active_profile","active_profile_key":"codex_desktop","revision":0}`)
	putRec := httptest.NewRecorder()
	putCtx, _ := gin.CreateTestContext(putRec)
	putCtx.Request = httptest.NewRequest(http.MethodPut, "/identity-fingerprint/account/policy", bytes.NewReader(body))
	putCtx.Request.Header.Set("Content-Type", "application/json")
	h.PutIdentityFingerprintAccountPolicy(putCtx)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT status=%d body=%s", putRec.Code, putRec.Body.String())
	}
	if err := json.Unmarshal(putRec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("unmarshal PUT detail: %v", err)
	}
	if detail.SelectedProfileKey != identityfingerprint.ProfileKeyCodexDesktop || detail.Policy.Strategy != identityfingerprint.AccountStrategyActiveProfile {
		t.Fatalf("PUT detail = %+v", detail)
	}
	if got := detail.Effective.Fields[identityfingerprint.FieldUserAgent].Value; got != "Codex Desktop/0.144.0-alpha.4" {
		t.Fatalf("active Desktop User-Agent = %q", got)
	}
}

func TestIdentityFingerprintScopeDoesNotRewriteCurrentBinding(t *testing.T) {
	if err := usage.InitDB(filepath.Join(t.TempDir(), "usage.db"), config.RequestLogStorageConfig{}, time.UTC); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(usage.CloseDB)

	manager, accountKey := registerIdentityFingerprintTestAuth(t, "codex", "binding-idempotent")
	h := &Handler{authManager: manager}
	identity, count, ok := h.identityFingerprintScopeForTenant(identitypkg.SystemTenantID, accountKey)
	if !ok || identity == nil || count != 1 {
		t.Fatalf("initial scope identity=%+v count=%d ok=%v", identity, count, ok)
	}
	authID := "codex-binding-idempotent"
	before, err := usage.ListAIAccountBindingsForTenantAuths(identitypkg.SystemTenantID, []string{authID})
	if err != nil || len(before) != 1 {
		t.Fatalf("initial binding rows=%+v err=%v", before, err)
	}

	time.Sleep(5 * time.Millisecond)
	identity, count, ok = h.identityFingerprintScopeForTenant(identitypkg.SystemTenantID, accountKey)
	if !ok || identity == nil || count != 1 {
		t.Fatalf("second scope identity=%+v count=%d ok=%v", identity, count, ok)
	}
	after, err := usage.ListAIAccountBindingsForTenantAuths(identitypkg.SystemTenantID, []string{authID})
	if err != nil || len(after) != 1 {
		t.Fatalf("second binding rows=%+v err=%v", after, err)
	}
	if !after[0].LastSeenAt.Equal(before[0].LastSeenAt) {
		t.Fatalf("current binding was rewritten: before=%s after=%s", before[0].LastSeenAt, after[0].LastSeenAt)
	}
}
