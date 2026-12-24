package usage

import "testing"

func TestBuildCcSwitchCodexModelCatalogUsesRequestModels(t *testing.T) {
	row := CcSwitchImportConfigRow{
		ClientType:   "codex",
		DefaultModel: "gpt-5.5",
		ModelMappings: []CcSwitchModelMappingRow{
			{RequestModel: "gpt-5.5", TargetModel: "gpt-5.5", ContextWindow: 272000},
			{RequestModel: "deepseek-v4-flash", TargetModel: "deepseek-chat"},
			{RequestModel: "DeepSeek-V4-Flash", TargetModel: "deepseek-chat"},
			{RequestModel: "deepseek-v4-pro", TargetModel: "deepseek-reasoner"},
		},
	}

	catalog := BuildCcSwitchCodexModelCatalog(row)
	if catalog == nil {
		t.Fatal("catalog = nil, want generated catalog")
	}

	got := make([]string, 0, len(catalog.Models))
	for _, model := range catalog.Models {
		got = append(got, model.Slug)
	}
	want := []string{"gpt-5.5", "deepseek-v4-flash", "deepseek-v4-pro"}
	if len(got) != len(want) {
		t.Fatalf("slugs len = %d, want %d: %#v", len(got), len(want), got)
	}
	for idx := range want {
		if got[idx] != want[idx] {
			t.Fatalf("slug[%d] = %q, want %q; all=%#v", idx, got[idx], want[idx], got)
		}
	}

	gpt := catalog.Models[0]
	if gpt.ContextWindow != 272000 {
		t.Fatalf("gpt-5.5 context_window = %d, want 272000", gpt.ContextWindow)
	}
	if gpt.ModelMessages.ContextWindow != 272000 {
		t.Fatalf("gpt-5.5 model_messages.context_window = %d, want 272000", gpt.ModelMessages.ContextWindow)
	}

	deepseek := catalog.Models[1]
	if deepseek.Model != deepseek.Slug {
		t.Fatalf("model = %q, want same as slug %q", deepseek.Model, deepseek.Slug)
	}
	if deepseek.ContextWindow != ccSwitchCodexDefaultContextWindow {
		t.Fatalf("context_window = %d, want %d", deepseek.ContextWindow, ccSwitchCodexDefaultContextWindow)
	}
	if deepseek.ModelMessages.ContextWindow != ccSwitchCodexDefaultContextWindow {
		t.Fatalf("model_messages.context_window = %d, want %d", deepseek.ModelMessages.ContextWindow, ccSwitchCodexDefaultContextWindow)
	}
	if !deepseek.SupportedInAPI || deepseek.Visibility != "list" {
		t.Fatalf("catalog entry missing visible API flags: %#v", deepseek)
	}
	if deepseek.DefaultReasoningLevel != "medium" {
		t.Fatalf("default_reasoning_level = %q, want medium", deepseek.DefaultReasoningLevel)
	}
	gotEfforts := make([]string, 0, len(deepseek.SupportedReasoningLevels))
	for _, level := range deepseek.SupportedReasoningLevels {
		gotEfforts = append(gotEfforts, level.Effort)
	}
	wantEfforts := []string{"low", "medium", "high", "xhigh"}
	if len(gotEfforts) != len(wantEfforts) {
		t.Fatalf("supported_reasoning_levels len = %d, want %d: %#v", len(gotEfforts), len(wantEfforts), gotEfforts)
	}
	for idx := range wantEfforts {
		if gotEfforts[idx] != wantEfforts[idx] {
			t.Fatalf("supported_reasoning_levels[%d] = %q, want %q; all=%#v", idx, gotEfforts[idx], wantEfforts[idx], gotEfforts)
		}
	}
	if deepseek.BaseInstructions == "" || deepseek.ModelMessages.InstructionsTemplate == "" {
		t.Fatalf("catalog entry missing Codex instruction templates: %#v", deepseek)
	}
}

func TestBuildCcSwitchCodexModelCatalogSkipsNonCodex(t *testing.T) {
	row := CcSwitchImportConfigRow{
		ClientType:   "claude",
		DefaultModel: "claude-sonnet-4-5",
	}

	if catalog := BuildCcSwitchCodexModelCatalog(row); catalog != nil {
		t.Fatalf("catalog = %#v, want nil", catalog)
	}
}

func TestBuildCcSwitchCodexModelCatalogUsesGPT56Capabilities(t *testing.T) {
	row := CcSwitchImportConfigRow{
		ClientType:   "codex",
		DefaultModel: "gpt-5.6-sol",
		ModelMappings: []CcSwitchModelMappingRow{
			{RequestModel: "gpt-5.6-sol", TargetModel: "gpt-5.6-sol"},
			{RequestModel: "gpt-5.6-terra", TargetModel: "gpt-5.6-terra", ContextWindow: 400000},
			{RequestModel: "gpt-5.6-luna", TargetModel: "gpt-5.6-luna", ContextWindow: 2000000},
			{RequestModel: "legacy-sol", TargetModel: "gpt-5.6-sol"},
			{RequestModel: "gpt-5.6-ultra", TargetModel: "gpt-5.6-sol"},
		},
	}

	catalog := BuildCcSwitchCodexModelCatalog(row)
	if catalog == nil || len(catalog.Models) != 5 {
		t.Fatalf("catalog = %#v, want five GPT-5.6 entries", catalog)
	}
	bySlug := make(map[string]CcSwitchCodexModelCatalogEntry, len(catalog.Models))
	for _, model := range catalog.Models {
		bySlug[model.Slug] = model
	}

	for _, slug := range []string{"gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna", "legacy-sol"} {
		entry := bySlug[slug]
		if entry.MaxContextWindow != 1050000 || entry.ModelMessages.MaxContextWindow != 1050000 {
			t.Fatalf("%s max context = (%d, %d), want 1050000", slug, entry.MaxContextWindow, entry.ModelMessages.MaxContextWindow)
		}
		assertCcSwitchReasoningEfforts(t, slug, entry.SupportedReasoningLevels, []string{"low", "medium", "high", "xhigh", "max", "ultra"})
	}
	if got := bySlug["gpt-5.6-sol"].ContextWindow; got != 1050000 {
		t.Fatalf("sol context = %d, want 1050000", got)
	}
	if got := bySlug["gpt-5.6-terra"].ContextWindow; got != 400000 {
		t.Fatalf("terra default override = %d, want 400000", got)
	}
	if got := bySlug["gpt-5.6-luna"].ContextWindow; got != 1050000 {
		t.Fatalf("luna clamped context = %d, want 1050000", got)
	}
	if got := bySlug["legacy-sol"].ContextWindow; got != 1050000 {
		t.Fatalf("target-derived legacy alias context = %d, want 1050000", got)
	}
	if got := bySlug["gpt-5.6-ultra"].DefaultReasoningLevel; got != "ultra" {
		t.Fatalf("ultra alias default reasoning = %q, want ultra", got)
	}
}

func assertCcSwitchReasoningEfforts(t *testing.T, label string, got []CcSwitchCodexReasoningLevel, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s reasoning len = %d, want %d: %#v", label, len(got), len(want), got)
	}
	for i := range want {
		if got[i].Effort != want[i] {
			t.Fatalf("%s reasoning[%d] = %q, want %q: %#v", label, i, got[i].Effort, want[i], got)
		}
	}
}

func TestBuildCodexModelCatalogSpeedTiersAndFastGate(t *testing.T) {
	catalog := BuildCodexModelCatalog([]CodexModelCatalogSpec{
		{
			Model:                "gpt-upstream-both",
			AdditionalSpeedTiers: []string{"fast"},
			ServiceTiers: []CcSwitchCodexServiceTier{
				{ID: "default", Name: "Standard", Description: "Standard"},
				{ID: "priority", Name: "Fast", Description: "Fast"},
			},
			AllowFast: true,
		},
		{
			Model:                "gpt-upstream-additional-only",
			AdditionalSpeedTiers: []string{"fast"},
			AllowFast:            true,
		},
		{
			Model: "gpt-upstream-service-only",
			ServiceTiers: []CcSwitchCodexServiceTier{
				{ID: "default", Name: "Standard", Description: "Standard"},
				{ID: "priority", Name: "Fast", Description: "Fast"},
			},
			AllowFast: true,
		},
		{
			Model:                "gpt-fast-blocked-no-pass",
			AdditionalSpeedTiers: []string{"fast"},
			ServiceTiers: []CcSwitchCodexServiceTier{
				{ID: "default", Name: "Standard", Description: "Standard"},
				{ID: "priority", Name: "Fast", Description: "Fast"},
			},
			AllowFast: false,
		},
		{
			Model:     "gpt-no-upstream-tiers",
			AllowFast: true,
		},
	})
	if catalog == nil || len(catalog.Models) != 5 {
		t.Fatalf("catalog = %#v, want 5 models", catalog)
	}
	bySlug := make(map[string]CcSwitchCodexModelCatalogEntry, len(catalog.Models))
	for _, entry := range catalog.Models {
		bySlug[entry.Slug] = entry
	}

	both := bySlug["gpt-upstream-both"]
	if len(both.AdditionalSpeedTiers) != 1 || both.AdditionalSpeedTiers[0] != "fast" || len(both.ServiceTiers) != 2 || both.ServiceTiers[1].ID != "priority" {
		t.Fatalf("gpt-upstream-both tiers = %#v / %#v", both.AdditionalSpeedTiers, both.ServiceTiers)
	}

	addOnly := bySlug["gpt-upstream-additional-only"]
	if len(addOnly.AdditionalSpeedTiers) != 1 || addOnly.AdditionalSpeedTiers[0] != "fast" || len(addOnly.ServiceTiers) != 2 || addOnly.ServiceTiers[1].ID != "priority" {
		t.Fatalf("gpt-upstream-additional-only tiers = %#v / %#v", addOnly.AdditionalSpeedTiers, addOnly.ServiceTiers)
	}

	svcOnly := bySlug["gpt-upstream-service-only"]
	if len(svcOnly.AdditionalSpeedTiers) != 1 || svcOnly.AdditionalSpeedTiers[0] != "fast" || len(svcOnly.ServiceTiers) != 2 || svcOnly.ServiceTiers[1].ID != "priority" {
		t.Fatalf("gpt-upstream-service-only tiers = %#v / %#v", svcOnly.AdditionalSpeedTiers, svcOnly.ServiceTiers)
	}

	blocked := bySlug["gpt-fast-blocked-no-pass"]
	if len(blocked.AdditionalSpeedTiers) != 0 || len(blocked.ServiceTiers) != 0 {
		t.Fatalf("gpt-fast-blocked-no-pass tiers = %#v / %#v, want empty", blocked.AdditionalSpeedTiers, blocked.ServiceTiers)
	}

	noTiers := bySlug["gpt-no-upstream-tiers"]
	if len(noTiers.AdditionalSpeedTiers) != 0 || len(noTiers.ServiceTiers) != 0 {
		t.Fatalf("gpt-no-upstream-tiers tiers = %#v / %#v, want empty", noTiers.AdditionalSpeedTiers, noTiers.ServiceTiers)
	}

	// Static CC Switch export stays unchanged with empty speed tiers.
	exported := BuildCcSwitchCodexModelCatalog(CcSwitchImportConfigRow{
		ClientType:   "codex",
		DefaultModel: "gpt-upstream-both",
	})
	if exported == nil || len(exported.Models) != 1 {
		t.Fatalf("exported = %#v, want 1 entry", exported)
	}
	if len(exported.Models[0].AdditionalSpeedTiers) != 0 || len(exported.Models[0].ServiceTiers) != 0 {
		t.Fatalf("static export tiers = %#v / %#v, want empty", exported.Models[0].AdditionalSpeedTiers, exported.Models[0].ServiceTiers)
	}
}

func TestBuildCodexModelCatalogFiltersInputModalities(t *testing.T) {
	catalog := BuildCodexModelCatalog([]CodexModelCatalogSpec{
		{Model: "gpt-mod-mixed", InputModalities: []string{"TEXT", "Image", "file", "video", "audio", "text"}},
		{Model: "gpt-mod-text", InputModalities: []string{"text"}},
		{Model: "gpt-mod-only-unsupported", InputModalities: []string{"file", "video", "audio"}},
	})
	if catalog == nil || len(catalog.Models) != 3 {
		t.Fatalf("catalog = %#v, want 3 models", catalog)
	}
	bySlug := make(map[string]CcSwitchCodexModelCatalogEntry, len(catalog.Models))
	for _, entry := range catalog.Models {
		bySlug[entry.Slug] = entry
	}
	cases := []struct {
		slug string
		want []string
	}{
		{"gpt-mod-mixed", []string{"text", "image"}},
		{"gpt-mod-text", []string{"text"}},
		{"gpt-mod-only-unsupported", []string{"text", "image"}},
	}
	for _, tc := range cases {
		entry := bySlug[tc.slug]
		if len(entry.InputModalities) != len(tc.want) || len(entry.ModelMessages.InputModalities) != len(tc.want) {
			t.Fatalf("%s modalities = %v / %v, want %v", tc.slug, entry.InputModalities, entry.ModelMessages.InputModalities, tc.want)
		}
		for i := range tc.want {
			if entry.InputModalities[i] != tc.want[i] || entry.ModelMessages.InputModalities[i] != tc.want[i] {
				t.Fatalf("%s modalities[%d] = %v / %v, want %v", tc.slug, i, entry.InputModalities[i], entry.ModelMessages.InputModalities[i], tc.want[i])
			}
		}
	}
}
