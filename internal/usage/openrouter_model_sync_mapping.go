package usage

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
)

func openRouterApplyModelSync(row *ModelConfigRow, model OpenRouterRemoteModel, owner string) {
	if row == nil {
		return
	}
	if row.OwnedBy == "" || ownerMatchesOpenRouterAliasPrefix(row.OwnedBy, owner) {
		row.OwnedBy = owner
	}
	if description := openRouterModelDescription(model); description != "" && openRouterShouldSyncDescription(*row) {
		row.Description = description
	}
	openRouterApplyModelSyncValues(row, model)
}

func openRouterApplyModelSyncValues(row *ModelConfigRow, model OpenRouterRemoteModel) {
	if row == nil {
		return
	}
	if row.PriceLocked {
		// An operator set this price: take everything else from the listing.
		defer restoreModelPricing(row, *row)
	}
	if openRouterApplyImageGenerationSemantics(row, model) {
		openRouterApplyModelMetadata(row, model)
		return
	}
	row.PricingMode = "token"
	row.InputPricePerMillion = openRouterPricePerMillion(model.Pricing.Prompt)
	row.OutputPricePerMillion = openRouterPricePerMillion(model.Pricing.Completion)
	row.CachedPricePerMillion = openRouterPricePerMillion(model.Pricing.InputCacheRead)
	if cacheWrite := openRouterPricePerMillion(model.Pricing.InputCacheWrite); cacheWrite > 0 {
		row.CacheWritePricePerMillion = cacheWrite
	}
	// Keep cache-read aligned with OpenRouter when available.
	if cacheRead := openRouterPricePerMillion(model.Pricing.InputCacheRead); cacheRead > 0 {
		row.CacheReadPricePerMillion = cacheRead
	}
	row.PricePerCall = 0
	inputModalities, outputModalities := openRouterModelModalities(model)
	if len(inputModalities) > 0 {
		row.InputModalities = inputModalities
	}
	if len(outputModalities) > 0 {
		row.OutputModalities = outputModalities
	}
	openRouterApplyModelMetadata(row, model)
}

func restoreModelPricing(row *ModelConfigRow, priced ModelConfigRow) {
	row.PricingMode = priced.PricingMode
	row.InputPricePerMillion = priced.InputPricePerMillion
	row.OutputPricePerMillion = priced.OutputPricePerMillion
	row.CachedPricePerMillion = priced.CachedPricePerMillion
	row.CacheReadPricePerMillion = priced.CacheReadPricePerMillion
	row.CacheWritePricePerMillion = priced.CacheWritePricePerMillion
	row.PricePerCall = priced.PricePerCall
}

func openRouterApplyModelMetadata(row *ModelConfigRow, model OpenRouterRemoteModel) {
	if row == nil {
		return
	}
	if displayName := openRouterModelDisplayName(model); displayName != "" && openRouterShouldSyncDisplayName(*row) {
		row.DisplayName = displayName
	}
	if contextLength := openRouterModelContextLength(model); contextLength > 0 {
		row.ContextLength = contextLength
	}
	if maxCompletion := openRouterModelMaxCompletionTokens(model); maxCompletion > 0 {
		row.MaxCompletionTokens = maxCompletion
	}
	if params := openRouterModelSupportedParameters(model); len(params) > 0 {
		row.SupportedParameters = params
	}
	if reasoning := openRouterModelReasoningJSON(model); reasoning != "" {
		row.Reasoning = reasoning
	}
	if cutoff := strings.TrimSpace(model.KnowledgeCutoff); cutoff != "" {
		row.KnowledgeCutoff = cutoff
	}
}

func openRouterShouldSyncDisplayName(row ModelConfigRow) bool {
	if strings.TrimSpace(row.DisplayName) == "" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(row.Source)) {
	case openRouterModelSource, "seed":
		return true
	default:
		return false
	}
}

func openRouterModelDisplayName(model OpenRouterRemoteModel) string {
	name := strings.TrimSpace(model.Name)
	if name == "" {
		return ""
	}
	// OpenRouter names often look like "OpenAI: GPT-5". Prefer the model label.
	if _, right, found := strings.Cut(name, ":"); found {
		if trimmed := strings.TrimSpace(right); trimmed != "" {
			return trimmed
		}
	}
	return name
}

func openRouterModelContextLength(model OpenRouterRemoteModel) int {
	if model.ContextLength > 0 {
		return model.ContextLength
	}
	if model.TopProvider.ContextLength > 0 {
		return model.TopProvider.ContextLength
	}
	return 0
}

func openRouterModelMaxCompletionTokens(model OpenRouterRemoteModel) int {
	if model.TopProvider.MaxCompletionTokens > 0 {
		return model.TopProvider.MaxCompletionTokens
	}
	return 0
}

func openRouterModelSupportedParameters(model OpenRouterRemoteModel) []string {
	return normalizeModelModalities(model.SupportedParameters)
}

func openRouterModelReasoningJSON(model OpenRouterRemoteModel) string {
	if model.Reasoning == nil {
		return ""
	}
	payload := map[string]any{
		"mandatory":         model.Reasoning.Mandatory,
		"default_enabled":   model.Reasoning.DefaultEnabled,
		"supported_efforts": normalizeModelModalities(model.Reasoning.SupportedEfforts),
		"default_effort":    strings.TrimSpace(model.Reasoning.DefaultEffort),
		"exclude":           model.Reasoning.Exclude,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	return string(encoded)
}

func openRouterApplyImageGenerationSemantics(row *ModelConfigRow, model OpenRouterRemoteModel) bool {
	if row == nil || !openRouterIsImageGenerationRow(*row) {
		return false
	}
	row.PricingMode = "call"
	row.InputPricePerMillion = 0
	row.OutputPricePerMillion = 0
	row.CachedPricePerMillion = 0
	if row.PricePerCall <= 0 {
		row.PricePerCall = openRouterDefaultImageGenerationPricePerCall(row.ModelID)
	}

	inputModalities, outputModalities := openRouterModelModalities(model)
	row.InputModalities = unionModalities(row.InputModalities, inputModalities)
	row.OutputModalities = unionModalities(
		imageOutputModalities(row.OutputModalities),
		imageOutputModalities(outputModalities),
	)
	if len(row.InputModalities) == 0 {
		row.InputModalities = []string{"text"}
	}
	row.OutputModalities = unionModalities(row.OutputModalities, []string{"image"})
	return true
}

func openRouterIsImageGenerationRow(row ModelConfigRow) bool {
	modelID := strings.ToLower(strings.TrimSpace(row.ModelID))
	if registry.IsImageGenerationModel(modelID) {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(row.PricingMode), "call") {
		return true
	}
	for _, modality := range row.OutputModalities {
		if strings.EqualFold(strings.TrimSpace(modality), "image") {
			return true
		}
	}
	return false
}

func openRouterDefaultImageGenerationPricePerCall(modelID string) float64 {
	if price, _, ok := registry.ImageGenerationModelDefaults(modelID); ok {
		return price
	}
	return 0
}

func imageOutputModalities(modalities []string) []string {
	for _, modality := range modalities {
		if strings.EqualFold(strings.TrimSpace(modality), "image") {
			return []string{"image"}
		}
	}
	return nil
}

func openRouterShouldSyncDescription(row ModelConfigRow) bool {
	if strings.TrimSpace(row.Description) == "" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(row.Source)) {
	case openRouterModelSource, "seed":
		return true
	default:
		return false
	}
}

// unionModalities returns a deduplicated union of two modality slices.
// The order is preserved from a, with any missing entries from b appended.
func unionModalities(a, b []string) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, m := range a {
		m = strings.TrimSpace(m)
		if m == "" {
			continue
		}
		if _, ok := seen[m]; ok {
			continue
		}
		seen[m] = struct{}{}
		out = append(out, m)
	}
	for _, m := range b {
		m = strings.TrimSpace(m)
		if m == "" {
			continue
		}
		if _, ok := seen[m]; ok {
			continue
		}
		seen[m] = struct{}{}
		out = append(out, m)
	}
	return out
}

func ownerMatchesOpenRouterAliasPrefix(owner, cleanOwner string) bool {
	owner = normalizeModelOwnerValue(owner)
	cleanOwner = normalizeModelOwnerValue(cleanOwner)
	if owner == "" || cleanOwner == "" {
		return false
	}
	return (strings.HasPrefix(owner, "~") || strings.HasPrefix(owner, "～")) && strings.TrimLeft(owner, "~～") == cleanOwner
}

func openRouterModelDescription(model OpenRouterRemoteModel) string {
	if description := strings.TrimSpace(model.Description); description != "" {
		return description
	}
	return strings.TrimSpace(model.Name)
}

func openRouterModelModalities(model OpenRouterRemoteModel) ([]string, []string) {
	input := normalizeModelModalities(model.Architecture.InputModalities)
	output := normalizeModelModalities(model.Architecture.OutputModalities)
	if len(input) > 0 && len(output) > 0 {
		return input, output
	}

	modality := strings.TrimSpace(model.Architecture.Modality)
	if modality == "" {
		return input, output
	}
	left, right, found := strings.Cut(modality, "->")
	if !found {
		return input, output
	}
	if len(input) == 0 {
		input = parseOpenRouterModalityPart(left)
	}
	if len(output) == 0 {
		output = parseOpenRouterModalityPart(right)
	}
	return input, output
}

func parseOpenRouterModalityPart(value string) []string {
	parts := strings.FieldsFunc(value, func(r rune) bool {
		return r == '+' || r == ',' || r == '|' || r == '/'
	})
	return normalizeModelModalities(parts)
}

func openRouterPricePerMillion(value string) float64 {
	price, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil || price <= 0 {
		return 0
	}
	return math.Round(price*1_000_000*1_000_000_000_000) / 1_000_000_000_000
}
