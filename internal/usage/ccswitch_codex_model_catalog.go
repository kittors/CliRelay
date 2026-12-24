package usage

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
)

const CcSwitchCodexModelCatalogFilename = "cc-switch-model-catalog.json"

type CcSwitchCodexModelCatalog struct {
	Models []CcSwitchCodexModelCatalogEntry `json:"models"`
}

type CcSwitchCodexReasoningLevel struct {
	Effort      string `json:"effort"`
	Description string `json:"description"`
}

type CcSwitchCodexServiceTier struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type CcSwitchCodexTruncationPolicy struct {
	Mode  string `json:"mode"`
	Limit int    `json:"limit"`
}

type CcSwitchCodexModelMessages struct {
	InstructionsTemplate          string                        `json:"instructions_template"`
	InstructionsVariables         map[string]string             `json:"instructions_variables"`
	SupportsReasoningSummaries    bool                          `json:"supports_reasoning_summaries"`
	DefaultReasoningSummary       string                        `json:"default_reasoning_summary"`
	SupportVerbosity              bool                          `json:"support_verbosity"`
	DefaultVerbosity              string                        `json:"default_verbosity"`
	ApplyPatchToolType            string                        `json:"apply_patch_tool_type"`
	WebSearchToolType             string                        `json:"web_search_tool_type"`
	TruncationPolicy              CcSwitchCodexTruncationPolicy `json:"truncation_policy"`
	SupportsParallelToolCalls     bool                          `json:"supports_parallel_tool_calls"`
	SupportsImageDetailOriginal   bool                          `json:"supports_image_detail_original"`
	ContextWindow                 int                           `json:"context_window"`
	MaxContextWindow              int                           `json:"max_context_window"`
	EffectiveContextWindowPercent int                           `json:"effective_context_window_percent"`
	ExperimentalSupportedTools    []string                      `json:"experimental_supported_tools"`
	InputModalities               []string                      `json:"input_modalities"`
	SupportsSearchTool            bool                          `json:"supports_search_tool"`
	UseResponsesLite              bool                          `json:"use_responses_lite"`
}

type CcSwitchCodexModelCatalogEntry struct {
	Slug                          string                        `json:"slug"`
	Model                         string                        `json:"model"`
	DisplayName                   string                        `json:"display_name"`
	Description                   string                        `json:"description"`
	DefaultReasoningLevel         string                        `json:"default_reasoning_level"`
	SupportedReasoningLevels      []CcSwitchCodexReasoningLevel `json:"supported_reasoning_levels"`
	ShellType                     string                        `json:"shell_type"`
	Visibility                    string                        `json:"visibility"`
	SupportedInAPI                bool                          `json:"supported_in_api"`
	Priority                      int                           `json:"priority"`
	AdditionalSpeedTiers          []string                      `json:"additional_speed_tiers"`
	ServiceTiers                  []CcSwitchCodexServiceTier    `json:"service_tiers"`
	AvailabilityNUX               any                           `json:"availability_nux"`
	Upgrade                       any                           `json:"upgrade"`
	BaseInstructions              string                        `json:"base_instructions"`
	ModelMessages                 CcSwitchCodexModelMessages    `json:"model_messages"`
	SupportsReasoningSummaries    bool                          `json:"supports_reasoning_summaries"`
	DefaultReasoningSummary       string                        `json:"default_reasoning_summary"`
	SupportVerbosity              bool                          `json:"support_verbosity"`
	DefaultVerbosity              string                        `json:"default_verbosity"`
	ApplyPatchToolType            string                        `json:"apply_patch_tool_type"`
	WebSearchToolType             string                        `json:"web_search_tool_type"`
	TruncationPolicy              CcSwitchCodexTruncationPolicy `json:"truncation_policy"`
	SupportsParallelToolCalls     bool                          `json:"supports_parallel_tool_calls"`
	SupportsImageDetailOriginal   bool                          `json:"supports_image_detail_original"`
	ContextWindow                 int                           `json:"context_window"`
	MaxContextWindow              int                           `json:"max_context_window"`
	EffectiveContextWindowPercent int                           `json:"effective_context_window_percent"`
	ExperimentalSupportedTools    []string                      `json:"experimental_supported_tools"`
	InputModalities               []string                      `json:"input_modalities"`
	SupportsSearchTool            bool                          `json:"supports_search_tool"`
	UseResponsesLite              bool                          `json:"use_responses_lite"`
}

const ccSwitchCodexDefaultContextWindow = 128000
const ccSwitchCodexBaseInstructions = "You are Codex, a coding agent."

// CodexModelCatalogSpec describes one model entry for BuildCodexModelCatalog.
// Both the static CC Switch export and the live /v1/codex/model-catalog endpoint
// share this input and builder.
type CodexModelCatalogSpec struct {
	Model                string
	TargetModel          string
	DisplayName          string
	Description          string
	ContextWindow        int
	MaxContextWindow     int
	ReasoningLevels      []string
	DefaultReasoning     string
	InputModalities      []string
	AdditionalSpeedTiers []string
	ServiceTiers         []CcSwitchCodexServiceTier
	AllowFast            bool
}

var ccSwitchCodexFallbackReasoningLevels = []CcSwitchCodexReasoningLevel{
	{Effort: "low", Description: "Fast responses with lighter reasoning"},
	{Effort: "medium", Description: "Balances speed and reasoning depth for everyday tasks"},
	{Effort: "high", Description: "Greater reasoning depth for complex problems"},
	{Effort: "xhigh", Description: "Extra high reasoning depth for complex problems"},
}

// BuildCodexModelCatalog renders a Codex-native models catalog from specs.
func BuildCodexModelCatalog(specs []CodexModelCatalogSpec) *CcSwitchCodexModelCatalog {
	seen := make(map[string]struct{}, len(specs))
	entries := make([]CcSwitchCodexModelCatalogEntry, 0, len(specs))
	for _, spec := range specs {
		spec.Model = strings.TrimSpace(spec.Model)
		key := strings.ToLower(spec.Model)
		if spec.Model == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		entries = append(entries, buildCcSwitchCodexModelCatalogEntry(spec, len(entries)))
	}
	if len(entries) == 0 {
		return nil
	}

	return &CcSwitchCodexModelCatalog{Models: entries}
}

func BuildCcSwitchCodexModelCatalog(row CcSwitchImportConfigRow) *CcSwitchCodexModelCatalog {
	if !strings.EqualFold(strings.TrimSpace(row.ClientType), "codex") {
		return nil
	}

	specs := make([]CodexModelCatalogSpec, 0, len(row.ModelMappings)+1)
	for _, mapping := range row.ModelMappings {
		if strings.TrimSpace(mapping.Role) != "" {
			continue
		}
		model := strings.TrimSpace(mapping.RequestModel)
		if model == "" {
			model = strings.TrimSpace(mapping.TargetModel)
		}
		if model != "" {
			specs = append(specs, CodexModelCatalogSpec{
				Model:         model,
				TargetModel:   strings.TrimSpace(mapping.TargetModel),
				ContextWindow: mapping.ContextWindow,
			})
		}
	}
	if model := strings.TrimSpace(row.DefaultModel); model != "" {
		specs = append(specs, CodexModelCatalogSpec{Model: model})
	}
	return BuildCodexModelCatalog(specs)
}

func AttachCcSwitchCodexModelCatalog(row CcSwitchImportConfigRow) CcSwitchImportConfigRow {
	catalog := BuildCcSwitchCodexModelCatalog(row)
	if catalog == nil {
		return row
	}
	row.CodexModelCatalogFilename = CcSwitchCodexModelCatalogFilename
	row.CodexModelCatalog = catalog
	return row
}

func AttachCcSwitchCodexModelCatalogs(rows []CcSwitchImportConfigRow) []CcSwitchImportConfigRow {
	if len(rows) == 0 {
		return rows
	}
	out := make([]CcSwitchImportConfigRow, len(rows))
	for i, row := range rows {
		out[i] = AttachCcSwitchCodexModelCatalog(row)
	}
	return out
}

func resolveCcSwitchCodexCapability(spec CodexModelCatalogSpec) (registry.CodexModelCapability, bool) {
	if capability, ok := registry.GetCodexModelCapability(spec.Model); ok {
		return capability, true
	}
	return registry.GetCodexModelCapability(spec.TargetModel)
}

func resolveCcSwitchCodexContextWindows(spec CodexModelCatalogSpec) (int, int) {
	capability, known := resolveCcSwitchCodexCapability(spec)
	if !known {
		contextWindow := spec.ContextWindow
		if contextWindow <= 0 {
			contextWindow = ccSwitchCodexDefaultContextWindow
		}
		maxContextWindow := spec.MaxContextWindow
		if maxContextWindow < contextWindow {
			maxContextWindow = contextWindow
		}
		return contextWindow, maxContextWindow
	}

	contextWindow := spec.ContextWindow
	if contextWindow <= 0 {
		contextWindow = capability.ContextWindow
	}
	if contextWindow > capability.MaxContextWindow {
		contextWindow = capability.MaxContextWindow
	}
	return contextWindow, capability.MaxContextWindow
}

func ccSwitchCodexReasoningLevels(levels []string) []CcSwitchCodexReasoningLevel {
	result := make([]CcSwitchCodexReasoningLevel, 0, len(levels))
	for _, effort := range levels {
		description := effort
		switch effort {
		case "low":
			description = "Fast responses with lighter reasoning"
		case "medium":
			description = "Balances speed and reasoning depth for everyday tasks"
		case "high":
			description = "Greater reasoning depth for complex problems"
		case "xhigh":
			description = "Extra high reasoning depth for complex problems"
		case "max":
			description = "Maximum reasoning depth for the hardest problems"
		case "ultra":
			description = "Maximum reasoning with automatic task delegation"
		}
		result = append(result, CcSwitchCodexReasoningLevel{Effort: effort, Description: description})
	}
	return result
}

func isFastTierToken(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "fast", "priority":
		return true
	default:
		return false
	}
}

func resolveCatalogSpeedTiers(additional []string, serviceTiers []CcSwitchCodexServiceTier, allowFast bool) ([]string, []CcSwitchCodexServiceTier) {
	normAdditional := make([]string, 0, len(additional))
	seenAdditional := make(map[string]struct{}, len(additional))
	for _, item := range additional {
		value := strings.ToLower(strings.TrimSpace(item))
		if value == "" || (!allowFast && isFastTierToken(value)) {
			continue
		}
		if _, dup := seenAdditional[value]; dup {
			continue
		}
		seenAdditional[value] = struct{}{}
		normAdditional = append(normAdditional, value)
	}

	normService := make([]CcSwitchCodexServiceTier, 0, len(serviceTiers))
	seenService := make(map[string]struct{}, len(serviceTiers))
	for _, tier := range serviceTiers {
		id := strings.ToLower(strings.TrimSpace(tier.ID))
		if id == "" || (!allowFast && isFastTierToken(id)) {
			continue
		}
		if _, dup := seenService[id]; dup {
			continue
		}
		seenService[id] = struct{}{}
		normService = append(normService, CcSwitchCodexServiceTier{
			ID:          id,
			Name:        strings.TrimSpace(tier.Name),
			Description: strings.TrimSpace(tier.Description),
		})
	}

	if !allowFast {
		if len(normAdditional) == 0 && len(normService) == 1 && normService[0].ID == "default" {
			normService = []CcSwitchCodexServiceTier{}
		}
		return normAdditional, normService
	}

	hasFastAdditional := false
	for _, value := range normAdditional {
		if isFastTierToken(value) {
			hasFastAdditional = true
			break
		}
	}
	hasFastService := false
	for _, tier := range normService {
		if isFastTierToken(tier.ID) {
			hasFastService = true
			break
		}
	}
	if hasFastAdditional && len(normService) == 0 {
		normService = []CcSwitchCodexServiceTier{
			{ID: "default", Name: "Standard", Description: "Standard speed"},
			{ID: "priority", Name: "Fast", Description: "Fast priority speed"},
		}
	}
	if hasFastService && len(normAdditional) == 0 {
		normAdditional = []string{"fast"}
	}
	return normAdditional, normService
}

func normalizeCodexCatalogInputModalities(values []string) []string {
	out := make([]string, 0, 2)
	seen := make(map[string]struct{}, 2)
	for _, raw := range values {
		modality := strings.ToLower(strings.TrimSpace(raw))
		switch modality {
		case "text", "image":
			if _, dup := seen[modality]; dup {
				continue
			}
			seen[modality] = struct{}{}
			out = append(out, modality)
		}
	}
	if len(out) == 0 {
		return []string{"text", "image"}
	}
	return out
}

func buildCcSwitchCodexModelCatalogEntry(spec CodexModelCatalogSpec, priority int) CcSwitchCodexModelCatalogEntry {
	model := strings.TrimSpace(spec.Model)
	contextWindow, maxContextWindow := resolveCcSwitchCodexContextWindows(spec)
	defaultReasoningLevel := "medium"
	supportedReasoningLevels := append([]CcSwitchCodexReasoningLevel(nil), ccSwitchCodexFallbackReasoningLevels...)
	displayName := model
	description := model
	if capability, ok := resolveCcSwitchCodexCapability(spec); ok {
		defaultReasoningLevel = capability.DefaultReasoningLevel
		supportedReasoningLevels = ccSwitchCodexReasoningLevels(capability.CatalogReasoningLevels)
		displayName = capability.DisplayName
		description = capability.Description
	} else {
		if custom := strings.TrimSpace(spec.DisplayName); custom != "" {
			displayName = custom
		}
		if custom := strings.TrimSpace(spec.Description); custom != "" {
			description = custom
		}
		if len(spec.ReasoningLevels) > 0 {
			levels := make([]string, 0, len(spec.ReasoningLevels))
			seenLevels := make(map[string]struct{}, len(spec.ReasoningLevels))
			for _, raw := range spec.ReasoningLevels {
				level := strings.ToLower(strings.TrimSpace(raw))
				if level == "" {
					continue
				}
				if _, dup := seenLevels[level]; dup {
					continue
				}
				seenLevels[level] = struct{}{}
				levels = append(levels, level)
			}
			if len(levels) > 0 {
				supportedReasoningLevels = ccSwitchCodexReasoningLevels(levels)
				defaultReasoningLevel = levels[0]
				for _, level := range levels {
					if level == "medium" {
						defaultReasoningLevel = "medium"
						break
					}
				}
			}
		}
		if customDefault := strings.ToLower(strings.TrimSpace(spec.DefaultReasoning)); customDefault != "" {
			defaultReasoningLevel = customDefault
		}
	}
	inputModalities := normalizeCodexCatalogInputModalities(spec.InputModalities)
	additionalSpeedTiers, serviceTiers := resolveCatalogSpeedTiers(spec.AdditionalSpeedTiers, spec.ServiceTiers, spec.AllowFast)
	messages := CcSwitchCodexModelMessages{
		InstructionsTemplate:          ccSwitchCodexBaseInstructions,
		InstructionsVariables:         map[string]string{},
		SupportsReasoningSummaries:    true,
		DefaultReasoningSummary:       "none",
		SupportVerbosity:              true,
		DefaultVerbosity:              "low",
		ApplyPatchToolType:            "freeform",
		WebSearchToolType:             "text_and_image",
		TruncationPolicy:              CcSwitchCodexTruncationPolicy{Mode: "tokens", Limit: 10000},
		SupportsParallelToolCalls:     true,
		SupportsImageDetailOriginal:   true,
		ContextWindow:                 contextWindow,
		MaxContextWindow:              maxContextWindow,
		EffectiveContextWindowPercent: 95,
		ExperimentalSupportedTools:    []string{},
		InputModalities:               append([]string(nil), inputModalities...),
		SupportsSearchTool:            true,
		UseResponsesLite:              false,
	}

	return CcSwitchCodexModelCatalogEntry{
		Slug:                          model,
		Model:                         model,
		DisplayName:                   displayName,
		Description:                   description,
		DefaultReasoningLevel:         defaultReasoningLevel,
		SupportedReasoningLevels:      supportedReasoningLevels,
		ShellType:                     "shell_command",
		Visibility:                    "list",
		SupportedInAPI:                true,
		Priority:                      1000 + priority,
		AdditionalSpeedTiers:          additionalSpeedTiers,
		ServiceTiers:                  serviceTiers,
		AvailabilityNUX:               nil,
		Upgrade:                       nil,
		BaseInstructions:              ccSwitchCodexBaseInstructions,
		ModelMessages:                 messages,
		SupportsReasoningSummaries:    true,
		DefaultReasoningSummary:       "none",
		SupportVerbosity:              true,
		DefaultVerbosity:              "low",
		ApplyPatchToolType:            "freeform",
		WebSearchToolType:             "text_and_image",
		TruncationPolicy:              CcSwitchCodexTruncationPolicy{Mode: "tokens", Limit: 10000},
		SupportsParallelToolCalls:     true,
		SupportsImageDetailOriginal:   true,
		ContextWindow:                 contextWindow,
		MaxContextWindow:              maxContextWindow,
		EffectiveContextWindowPercent: 95,
		ExperimentalSupportedTools:    []string{},
		InputModalities:               append([]string(nil), inputModalities...),
		SupportsSearchTool:            true,
		UseResponsesLite:              false,
	}
}
