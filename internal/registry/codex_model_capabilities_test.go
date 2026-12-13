package registry

import "testing"

func TestGPT56CodexCapabilities(t *testing.T) {
	for _, modelID := range []string{"gpt-5.6", "gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna"} {
		capability, ok := GetCodexModelCapability(modelID)
		if !ok {
			t.Fatalf("GetCodexModelCapability(%q) not found", modelID)
		}
		if capability.ContextWindow != 1050000 || capability.MaxContextWindow != 1050000 {
			t.Fatalf("%s context = (%d, %d), want (1050000, 1050000)", modelID, capability.ContextWindow, capability.MaxContextWindow)
		}
		if capability.MaxCompletionTokens != 128000 {
			t.Fatalf("%s max completion = %d, want 128000", modelID, capability.MaxCompletionTokens)
		}
		assertStringSlice(t, modelID+" catalog levels", capability.CatalogReasoningLevels, []string{"low", "medium", "high", "xhigh", "max", "ultra"})
		assertStringSlice(t, modelID+" wire levels", capability.RuntimeWireReasoningLevels, []string{"low", "medium", "high", "xhigh", "max"})
	}

	alias, ok := GetCodexModelCapability("gpt-5.6-ultra")
	if !ok || !alias.CompatibilityAlias || alias.CanonicalTarget != "gpt-5.6-sol" || alias.DefaultReasoningLevel != "ultra" {
		t.Fatalf("ultra alias = %#v, found=%v", alias, ok)
	}
}

func TestGPT6AstraCodexCapabilities(t *testing.T) {
	for _, modelID := range []string{"gpt-6-astra", "gpt-6-astra-pro"} {
		capability, ok := GetCodexModelCapability(modelID)
		if !ok {
			t.Fatalf("GetCodexModelCapability(%q) not found", modelID)
		}
		if capability.ContextWindow != 1050000 || capability.MaxContextWindow != 1050000 {
			t.Fatalf("%s context = (%d, %d), want (1050000, 1050000)", modelID, capability.ContextWindow, capability.MaxContextWindow)
		}
		if capability.MaxCompletionTokens != 128000 {
			t.Fatalf("%s max completion = %d, want 128000", modelID, capability.MaxCompletionTokens)
		}
		assertStringSlice(t, modelID+" catalog levels", capability.CatalogReasoningLevels, []string{"low", "medium", "high", "xhigh", "max", "ultra"})
		assertStringSlice(t, modelID+" wire levels", capability.RuntimeWireReasoningLevels, []string{"low", "medium", "high", "xhigh", "max"})
	}
}

func TestGPT63AstraCodexCompatibilityAlias(t *testing.T) {
	capability, ok := GetCodexModelCapability("gpt-6-3-astra")
	if !ok {
		t.Fatal("GetCodexModelCapability(gpt-6-3-astra) not found")
	}
	if capability.CanonicalTarget != "gpt-6.3-astra" {
		t.Fatalf("canonical target = %q, want gpt-6.3-astra", capability.CanonicalTarget)
	}
	if !capability.CompatibilityAlias || !capability.Unlisted {
		t.Fatalf("gpt-6-3-astra must be an unlisted compatibility alias: %#v", capability)
	}
	if capability.ContextWindow != 1050000 || capability.MaxCompletionTokens != 128000 {
		t.Fatalf("gpt-6-3-astra limits = (%d, %d), want (1050000, 128000)", capability.ContextWindow, capability.MaxCompletionTokens)
	}
	assertStringSlice(t, "gpt-6-3-astra wire levels", capability.RuntimeWireReasoningLevels, []string{"low", "medium", "high", "xhigh", "max"})
	if !IsUnlistedCompatibilityAlias("gpt-6-3-astra") {
		t.Fatal("gpt-6-3-astra must stay out of model lists")
	}
}

func TestGPT6AstraStaticRegistryUsesWireLevels(t *testing.T) {
	info := LookupStaticModelInfo("gpt-6-astra")
	if info == nil || info.Thinking == nil {
		t.Fatal("gpt-6-astra registry metadata missing")
	}
	if info.ContextLength != 1050000 || info.MaxCompletionTokens != 128000 {
		t.Fatalf("registry limits = (%d, %d), want (1050000, 128000)", info.ContextLength, info.MaxCompletionTokens)
	}
	assertStringSlice(t, "registry wire levels", info.Thinking.Levels, []string{"low", "medium", "high", "xhigh", "max"})
}

func TestGPT56StaticRegistryUsesWireLevels(t *testing.T) {
	info := LookupStaticModelInfo("gpt-5.6-sol")
	if info == nil || info.Thinking == nil {
		t.Fatal("gpt-5.6-sol registry metadata missing")
	}
	if info.ContextLength != 1050000 || info.MaxCompletionTokens != 128000 {
		t.Fatalf("registry limits = (%d, %d), want (1050000, 128000)", info.ContextLength, info.MaxCompletionTokens)
	}
	assertStringSlice(t, "registry wire levels", info.Thinking.Levels, []string{"low", "medium", "high", "xhigh", "max"})
}

func assertStringSlice(t *testing.T, label string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s len = %d, want %d: %#v", label, len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s[%d] = %q, want %q: %#v", label, i, got[i], want[i], got)
		}
	}
}
