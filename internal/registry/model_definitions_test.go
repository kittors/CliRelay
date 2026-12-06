package registry

import "testing"

func TestCodexStaticModelsIncludeCurrentCodexModels(t *testing.T) {
	models := GetStaticModelDefinitionsByChannel("codex")
	modelIDs := make(map[string]bool, len(models))
	for _, model := range models {
		if model != nil {
			modelIDs[model.ID] = true
		}
	}

	for _, id := range []string{"gpt-6-astra", "gpt-6-astra-pro", "gpt-5.6-sol", "gpt-5.5", "gpt-5.3-codex-spark", "gpt-image-2", "codex-auto-review"} {
		if !modelIDs[id] {
			t.Fatalf("expected codex static models to include %q", id)
		}
		if LookupStaticModelInfo(id) == nil {
			t.Fatalf("expected LookupStaticModelInfo to find %q", id)
		}
	}

	// Codex Desktop asks for the GPT-6.x family with hyphens; the ChatGPT
	// catalog names those models with a dot. The alias is registered under the
	// name the client sends and points at the name the backend serves.
	for alias, upstream := range map[string]string{
		"gpt-6-2-sol":   "gpt-6.2-sol",
		"gpt-6-1-sol":   "gpt-6.1-sol",
		"gpt-6-1-terra": "gpt-6.1-terra",
		"gpt-6-2-astra": "gpt-6.2-astra",
	} {
		info := LookupStaticModelInfo(alias)
		if info == nil {
			t.Fatalf("expected codex static models to include compatibility alias %q", alias)
		}
		if info.UpstreamModelID != upstream {
			t.Fatalf("alias %q runs on %q, want %q", alias, info.UpstreamModelID, upstream)
		}
		if !IsUnlistedCompatibilityAlias(alias) {
			t.Fatalf("alias %q is a second spelling of a listed model and must stay out of model lists", alias)
		}
	}
	// Only the hyphenated spellings are hidden. The family alias, the Ultra
	// alias and the auto-review alias are names clients are meant to pick.
	for _, id := range []string{"gpt-5.6", "gpt-5.6-ultra", "codex-auto-review", "gpt-6-astra", "gpt-6.2-sol"} {
		if IsUnlistedCompatibilityAlias(id) {
			t.Fatalf("%q must stay listed", id)
		}
	}

	// Retired upstream: no client_version of the Codex manifest serves the 5.4
	// family any more, and offering it only produced "model is not supported when
	// using Codex with a ChatGPT account" at request time.
	for _, id := range []string{"gpt-5.4", "gpt-5.4-mini"} {
		if modelIDs[id] {
			t.Fatalf("expected codex static models to exclude retired %q", id)
		}
		if LookupStaticModelInfo(id) != nil {
			t.Fatalf("expected LookupStaticModelInfo to exclude retired %q", id)
		}
	}

	if modelIDs["gptimage-2"] {
		t.Fatalf("expected codex static models to exclude removed Cherry alias gptimage-2")
	}
	if LookupStaticModelInfo("gptimage-2") != nil {
		t.Fatalf("expected LookupStaticModelInfo to exclude removed Cherry alias gptimage-2")
	}
}

func TestDevinStaticModelsDoNotClaimCodexGPT6Aliases(t *testing.T) {
	models := GetStaticModelDefinitionsByChannel("devin")
	for _, model := range models {
		if model == nil {
			continue
		}
		switch model.ID {
		case "gpt-6-2-sol", "gpt-6-1-sol", "gpt-6-1-terra", "gpt-6-2-astra":
			// No Devin account serves these; they are the hyphenated spelling of
			// the ChatGPT GPT-6.x models and belong to the Codex channel.
			t.Fatalf("devin static models must not claim %q", model.ID)
		}
	}
	if GetDevinModelConfig()["gpt-6-sol"] == nil {
		t.Fatalf("devin's own gpt-6-sol must stay in the catalog")
	}
}

func TestClaudeStaticModelsIncludeCurrentMaxModels(t *testing.T) {
	models := GetStaticModelDefinitionsByChannel("claude")
	modelIDs := make(map[string]bool, len(models))
	for _, model := range models {
		if model != nil {
			modelIDs[model.ID] = true
		}
	}

	for _, id := range []string{"claude-opus-4-6", "claude-opus-4-7"} {
		if !modelIDs[id] {
			t.Fatalf("expected claude static models to include %q", id)
		}
		if LookupStaticModelInfo(id) == nil {
			t.Fatalf("expected LookupStaticModelInfo to find %q", id)
		}
	}
}

func TestClineStaticModelsUseClinePassIDs(t *testing.T) {
	models := GetStaticModelDefinitionsByChannel("cline")
	modelIDs := make(map[string]bool, len(models))
	for _, model := range models {
		if model != nil {
			modelIDs[model.ID] = true
			if model.OwnedBy != "cline" || model.Type != "cline" {
				t.Fatalf("unexpected cline model metadata: %+v", model)
			}
		}
	}

	for _, id := range []string{"cline-pass/glm-5.2", "cline-pass/kimi-k2.7-code", "cline-pass/minimax-m3"} {
		if !modelIDs[id] {
			t.Fatalf("expected cline static models to include %q", id)
		}
		if LookupStaticModelInfo(id) == nil {
			t.Fatalf("expected LookupStaticModelInfo to find %q", id)
		}
	}

	if modelIDs["glm-5.2"] {
		t.Fatalf("expected cline static models to use cline-pass-prefixed IDs")
	}
	if info := LookupStaticModelInfo("glm-5.2"); info != nil && info.Type == "cline" {
		t.Fatalf("expected bare model ID glm-5.2 not to resolve as cline")
	}
}
