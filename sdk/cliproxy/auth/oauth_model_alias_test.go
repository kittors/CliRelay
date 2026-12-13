package auth

import (
	"testing"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v6/internal/config"
)

func TestResolveOAuthUpstreamModel_SuffixPreservation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		aliases map[string][]internalconfig.OAuthModelAlias
		channel string
		input   string
		want    string
	}{
		{
			name: "numeric suffix preserved",
			aliases: map[string][]internalconfig.OAuthModelAlias{
				"gemini-cli": {{Name: "gemini-2.5-pro-exp-03-25", Alias: "gemini-2.5-pro"}},
			},
			channel: "gemini-cli",
			input:   "gemini-2.5-pro(8192)",
			want:    "gemini-2.5-pro-exp-03-25(8192)",
		},
		{
			name: "level suffix preserved",
			aliases: map[string][]internalconfig.OAuthModelAlias{
				"claude": {{Name: "claude-sonnet-4-5-20250514", Alias: "claude-sonnet-4-5"}},
			},
			channel: "claude",
			input:   "claude-sonnet-4-5(high)",
			want:    "claude-sonnet-4-5-20250514(high)",
		},
		{
			name: "no suffix unchanged",
			aliases: map[string][]internalconfig.OAuthModelAlias{
				"gemini-cli": {{Name: "gemini-2.5-pro-exp-03-25", Alias: "gemini-2.5-pro"}},
			},
			channel: "gemini-cli",
			input:   "gemini-2.5-pro",
			want:    "gemini-2.5-pro-exp-03-25",
		},
		{
			name: "config suffix takes priority",
			aliases: map[string][]internalconfig.OAuthModelAlias{
				"claude": {{Name: "claude-sonnet-4-5-20250514(low)", Alias: "claude-sonnet-4-5"}},
			},
			channel: "claude",
			input:   "claude-sonnet-4-5(high)",
			want:    "claude-sonnet-4-5-20250514(low)",
		},
		{
			name: "auto suffix preserved",
			aliases: map[string][]internalconfig.OAuthModelAlias{
				"gemini-cli": {{Name: "gemini-2.5-pro-exp-03-25", Alias: "gemini-2.5-pro"}},
			},
			channel: "gemini-cli",
			input:   "gemini-2.5-pro(auto)",
			want:    "gemini-2.5-pro-exp-03-25(auto)",
		},
		{
			name: "none suffix preserved",
			aliases: map[string][]internalconfig.OAuthModelAlias{
				"gemini-cli": {{Name: "gemini-2.5-pro-exp-03-25", Alias: "gemini-2.5-pro"}},
			},
			channel: "gemini-cli",
			input:   "gemini-2.5-pro(none)",
			want:    "gemini-2.5-pro-exp-03-25(none)",
		},
		{
			name: "kimi suffix preserved",
			aliases: map[string][]internalconfig.OAuthModelAlias{
				"kimi": {{Name: "kimi-k2.5", Alias: "k2.5"}},
			},
			channel: "kimi",
			input:   "k2.5(high)",
			want:    "kimi-k2.5(high)",
		},
		{
			name: "case insensitive alias lookup with suffix",
			aliases: map[string][]internalconfig.OAuthModelAlias{
				"gemini-cli": {{Name: "gemini-2.5-pro-exp-03-25", Alias: "Gemini-2.5-Pro"}},
			},
			channel: "gemini-cli",
			input:   "gemini-2.5-pro(high)",
			want:    "gemini-2.5-pro-exp-03-25(high)",
		},
		{
			name: "no alias returns empty",
			aliases: map[string][]internalconfig.OAuthModelAlias{
				"gemini-cli": {{Name: "gemini-2.5-pro-exp-03-25", Alias: "gemini-2.5-pro"}},
			},
			channel: "gemini-cli",
			input:   "unknown-model(high)",
			want:    "",
		},
		{
			name: "wrong channel returns empty",
			aliases: map[string][]internalconfig.OAuthModelAlias{
				"gemini-cli": {{Name: "gemini-2.5-pro-exp-03-25", Alias: "gemini-2.5-pro"}},
			},
			channel: "claude",
			input:   "gemini-2.5-pro(high)",
			want:    "",
		},
		{
			name: "empty suffix filtered out",
			aliases: map[string][]internalconfig.OAuthModelAlias{
				"gemini-cli": {{Name: "gemini-2.5-pro-exp-03-25", Alias: "gemini-2.5-pro"}},
			},
			channel: "gemini-cli",
			input:   "gemini-2.5-pro()",
			want:    "gemini-2.5-pro-exp-03-25",
		},
		{
			name: "incomplete suffix treated as no suffix",
			aliases: map[string][]internalconfig.OAuthModelAlias{
				"gemini-cli": {{Name: "gemini-2.5-pro-exp-03-25", Alias: "gemini-2.5-pro(high"}},
			},
			channel: "gemini-cli",
			input:   "gemini-2.5-pro(high",
			want:    "gemini-2.5-pro-exp-03-25",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mgr := NewManager(nil, nil, nil)
			mgr.SetConfig(&internalconfig.Config{})
			mgr.SetOAuthModelAlias(tt.aliases)

			auth := createAuthForChannel(tt.channel)
			got := mgr.resolveOAuthUpstreamModel(auth, tt.input)
			if got != tt.want {
				t.Errorf("resolveOAuthUpstreamModel(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func createAuthForChannel(channel string) *Auth {
	switch channel {
	case "gemini-cli":
		return &Auth{Provider: "gemini-cli"}
	case "claude":
		return &Auth{Provider: "claude", Attributes: map[string]string{"auth_kind": "oauth"}}
	case "vertex":
		return &Auth{Provider: "vertex", Attributes: map[string]string{"auth_kind": "oauth"}}
	case "codex":
		return &Auth{Provider: "codex", Attributes: map[string]string{"auth_kind": "oauth"}}
	case "aistudio":
		return &Auth{Provider: "aistudio"}
	case "antigravity":
		return &Auth{Provider: "antigravity"}
	case "qwen":
		return &Auth{Provider: "qwen"}
	case "iflow":
		return &Auth{Provider: "iflow"}
	case "kimi":
		return &Auth{Provider: "kimi"}
	case "xai":
		return &Auth{Provider: "xai", Attributes: map[string]string{"auth_kind": "oauth"}}
	default:
		return &Auth{Provider: channel}
	}
}

func TestOAuthModelAliasChannel_XAI(t *testing.T) {
	t.Parallel()

	if got := OAuthModelAliasChannel("xai", "oauth"); got != "xai" {
		t.Fatalf("OAuthModelAliasChannel() = %q, want %q", got, "xai")
	}
}

func TestOAuthModelAliasChannel_Kimi(t *testing.T) {
	t.Parallel()

	if got := OAuthModelAliasChannel("kimi", "oauth"); got != "kimi" {
		t.Fatalf("OAuthModelAliasChannel() = %q, want %q", got, "kimi")
	}
}

func TestApplyOAuthModelAlias_SuffixPreservation(t *testing.T) {
	t.Parallel()

	aliases := map[string][]internalconfig.OAuthModelAlias{
		"gemini-cli": {{Name: "gemini-2.5-pro-exp-03-25", Alias: "gemini-2.5-pro"}},
	}

	mgr := NewManager(nil, nil, nil)
	mgr.SetConfig(&internalconfig.Config{})
	mgr.SetOAuthModelAlias(aliases)

	auth := &Auth{ID: "test-auth-id", Provider: "gemini-cli"}

	resolvedModel := mgr.applyOAuthModelAlias(auth, "gemini-2.5-pro(8192)")
	if resolvedModel != "gemini-2.5-pro-exp-03-25(8192)" {
		t.Errorf("applyOAuthModelAlias() model = %q, want %q", resolvedModel, "gemini-2.5-pro-exp-03-25(8192)")
	}
}

func TestApplyOAuthModelAlias_BuiltInCodexAutoReview(t *testing.T) {
	t.Parallel()

	mgr := NewManager(nil, nil, nil)
	mgr.SetConfig(&internalconfig.Config{})

	auth := &Auth{
		ID:       "codex-oauth",
		Provider: "codex",
		Attributes: map[string]string{
			"auth_kind": "oauth",
		},
		Metadata: map[string]any{
			"email": "codex@example.com",
		},
	}

	resolvedModel := mgr.applyOAuthModelAlias(auth, "codex-auto-review")
	if resolvedModel != "gpt-5.5" {
		t.Errorf("applyOAuthModelAlias() model = %q, want %q", resolvedModel, "gpt-5.5")
	}
}

func TestApplyOAuthModelAlias_BuiltInCodexHyphenatedGPT6(t *testing.T) {
	t.Parallel()

	mgr := NewManager(nil, nil, nil)
	mgr.SetConfig(&internalconfig.Config{})

	codex := &Auth{
		ID:         "codex-oauth",
		Provider:   "codex",
		Attributes: map[string]string{"auth_kind": "oauth"},
	}
	for alias, upstream := range map[string]string{
		"gpt-6-2-sol":   "gpt-6.2-sol",
		"gpt-6-1-sol":   "gpt-6.1-sol",
		"gpt-6-1-terra": "gpt-6.1-terra",
		"gpt-6-2-astra": "gpt-6.2-astra",
		"gpt-6-3-astra": "gpt-6.3-astra",
	} {
		if got := mgr.applyOAuthModelAlias(codex, alias); got != upstream {
			t.Errorf("applyOAuthModelAlias(%q) = %q, want %q", alias, got, upstream)
		}
		if got := mgr.applyOAuthModelAlias(codex, alias+"(high)"); got != upstream+"(high)" {
			t.Errorf("applyOAuthModelAlias(%q) with suffix = %q, want %q", alias+"(high)", got, upstream+"(high)")
		}
	}

	// The dotted catalog name is already what the backend serves, and a model
	// outside the table is left for the config alias table and the executor.
	if got := mgr.applyOAuthModelAlias(codex, "gpt-6.2-sol"); got != "gpt-6.2-sol" {
		t.Errorf("applyOAuthModelAlias(gpt-6.2-sol) = %q, want it unchanged", got)
	}
	if got := mgr.applyOAuthModelAlias(codex, "gpt-6-sol"); got != "gpt-6-sol" {
		t.Errorf("applyOAuthModelAlias(gpt-6-sol) = %q, want it unchanged", got)
	}

	// Only Codex accounts carry the mapping; the same name on another provider
	// keeps its own meaning.
	devin := &Auth{ID: "devin-oauth", Provider: "devin", Attributes: map[string]string{"auth_kind": "oauth"}}
	if got := mgr.applyOAuthModelAlias(devin, "gpt-6-2-sol"); got != "gpt-6-2-sol" {
		t.Errorf("applyOAuthModelAlias(devin, gpt-6-2-sol) = %q, want it unchanged", got)
	}
}

func TestApplyOAuthModelAlias_BuiltInXAIGrokBuild(t *testing.T) {
	t.Parallel()

	mgr := NewManager(nil, nil, nil)
	mgr.SetConfig(&internalconfig.Config{})

	auth := &Auth{
		ID:       "xai-oauth",
		Provider: "xai",
		Attributes: map[string]string{
			"auth_kind": "oauth",
		},
	}

	if got := mgr.applyOAuthModelAlias(auth, "grok-build"); got != "grok-build-0.1" {
		t.Fatalf("applyOAuthModelAlias() = %q, want grok-build-0.1", got)
	}
	if got := mgr.applyOAuthModelAlias(auth, "grok-build(high)"); got != "grok-build-0.1(high)" {
		t.Fatalf("applyOAuthModelAlias() with suffix = %q, want grok-build-0.1(high)", got)
	}
}

func TestOAuthModelAliasIsTenantScoped(t *testing.T) {
	manager := NewManager(nil, nil, nil)
	const tenantA = "00000000-0000-0000-0000-00000000000a"
	const tenantB = "00000000-0000-0000-0000-00000000000b"
	manager.SetConfigForTenant(tenantA, &internalconfig.Config{OAuthModelAlias: map[string][]internalconfig.OAuthModelAlias{
		"codex": {{Name: "upstream-a", Alias: "shared-alias"}},
	}})
	manager.SetConfigForTenant(tenantB, &internalconfig.Config{OAuthModelAlias: map[string][]internalconfig.OAuthModelAlias{
		"codex": {{Name: "upstream-b", Alias: "shared-alias"}},
	}})

	if got := manager.applyOAuthModelAlias(&Auth{TenantID: tenantA, Provider: "codex"}, "shared-alias"); got != "upstream-a" {
		t.Fatalf("tenant A alias = %q", got)
	}
	if got := manager.applyOAuthModelAlias(&Auth{TenantID: tenantB, Provider: "codex"}, "shared-alias"); got != "upstream-b" {
		t.Fatalf("tenant B alias = %q", got)
	}
}
