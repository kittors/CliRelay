package usage

import (
	"fmt"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
)

func openRouterMigrateLegacyOpenRouterRow(tenantID, modelID, owner string, model OpenRouterRemoteModel, legacyModelIDs []string) (bool, error) {
	for _, legacyModelID := range legacyModelIDs {
		if openRouterIsDateSuffixAlias(legacyModelID, modelID) {
			continue
		}
		existing, exists := GetModelConfigForTenant(tenantID, legacyModelID)
		if !exists || existing.Source != openRouterModelSource {
			continue
		}
		existing.ModelID = modelID
		openRouterApplyModelSync(&existing, model, owner)
		if err := UpsertModelConfigForTenant(tenantID, existing); err != nil {
			return false, fmt.Errorf("migrate openrouter model %s to %s: %w", legacyModelID, modelID, err)
		}
		if err := openRouterDeleteLegacyOpenRouterRows(tenantID, modelID, legacyModelIDs); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func openRouterDeleteLegacyOpenRouterRows(tenantID, baseModelID string, modelIDs []string) error {
	for _, modelID := range modelIDs {
		if openRouterIsDateSuffixAlias(modelID, baseModelID) {
			continue
		}
		existing, exists := GetModelConfigForTenant(tenantID, modelID)
		if !exists || existing.Source != openRouterModelSource {
			continue
		}
		if err := DeleteModelConfigForTenant(tenantID, modelID); err != nil {
			return fmt.Errorf("delete old openrouter model %s: %w", modelID, err)
		}
	}
	return nil
}

func openRouterStaticBaseModelRow(modelID string) (ModelConfigRow, bool) {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return ModelConfigRow{}, false
	}
	info := registry.LookupStaticModelInfo(modelID)
	if info == nil {
		return ModelConfigRow{}, false
	}
	ownedBy := normalizeModelOwnerValue(info.OwnedBy)
	if ownedBy == "" {
		ownedBy = normalizeModelOwnerValue(info.Type)
	}
	description := strings.TrimSpace(info.Description)
	if description == "" {
		description = strings.TrimSpace(info.DisplayName)
	}
	return ModelConfigRow{
		ModelID:             modelID,
		OwnedBy:             ownedBy,
		DisplayName:         strings.TrimSpace(info.DisplayName),
		Description:         description,
		Enabled:             true,
		ContextLength:       info.ContextLength,
		MaxCompletionTokens: info.MaxCompletionTokens,
		SupportedParameters: append([]string(nil), info.SupportedParameters...),
		PricingMode:         "token",
		Source:              "seed",
	}, true
}

// openRouterMergeVariantGroups performs a second pass after the main sync loop.
// It groups all remote models by their date-stripped base ID and updates existing
// base model config rows with the highest prices and best metadata found across
// all models that share the same base. This ensures:
//   - When OpenRouter only returns dated/versioned variants
//     (e.g. qwen3.5-plus-20260420), the base model (qwen3.5-plus) gets correct data.
//   - When an exact base match AND dated variants exist in the same sync batch,
//     the base model ends up with the highest prices from any member of the group,
//     rather than being overwritten by the last-processed variant.
func openRouterMergeVariantGroups(tenantID string, models []OpenRouterRemoteModel) error {
	type groupEntry struct {
		providerlessID string
		model          OpenRouterRemoteModel
	}
	groups := make(map[string][]groupEntry)

	for _, m := range models {
		remoteModelID := strings.TrimSpace(m.ID)
		if remoteModelID == "" {
			continue
		}
		providerless := openRouterProviderlessModelID(remoteModelID)
		baseID := openRouterCanonicalGroupID(remoteModelID)
		groups[baseID] = append(groups[baseID], groupEntry{
			providerlessID: providerless,
			model:          m,
		})
	}

	for baseID, entries := range groups {
		baseModel, exists := GetModelConfigForTenant(tenantID, baseID)
		if !exists {
			var ok bool
			baseModel, ok = openRouterStaticBaseModelRow(baseID)
			if !ok {
				continue
			}
		}
		imageGenerationBase := openRouterIsImageGenerationRow(baseModel)
		// Aggregate: highest prices, best description, most complete modalities/metadata.
		bestInputPrice := baseModel.InputPricePerMillion
		bestOutputPrice := baseModel.OutputPricePerMillion
		bestCachedPrice := baseModel.CachedPricePerMillion
		bestCacheWritePrice := baseModel.CacheWritePricePerMillion
		bestCacheReadPrice := baseModel.CacheReadPricePerMillion
		bestModalities := struct {
			input  []string
			output []string
		}{baseModel.InputModalities, baseModel.OutputModalities}
		bestDesc := ""
		bestDisplayName := ""
		bestContextLength := baseModel.ContextLength
		bestMaxCompletion := baseModel.MaxCompletionTokens
		bestParams := append([]string(nil), baseModel.SupportedParameters...)
		bestReasoning := baseModel.Reasoning
		bestKnowledgeCutoff := baseModel.KnowledgeCutoff

		for _, e := range entries {
			price := openRouterPricePerMillion(e.model.Pricing.Prompt)
			if price > bestInputPrice {
				bestInputPrice = price
			}
			price = openRouterPricePerMillion(e.model.Pricing.Completion)
			if price > bestOutputPrice {
				bestOutputPrice = price
			}
			price = openRouterPricePerMillion(e.model.Pricing.InputCacheRead)
			if price > bestCachedPrice {
				bestCachedPrice = price
			}
			if price > bestCacheReadPrice {
				bestCacheReadPrice = price
			}
			price = openRouterPricePerMillion(e.model.Pricing.InputCacheWrite)
			if price > bestCacheWritePrice {
				bestCacheWritePrice = price
			}
			if desc := openRouterModelDescription(e.model); desc != "" && (bestDesc == "" || len(desc) > len(bestDesc)) {
				bestDesc = desc
			}
			if displayName := openRouterModelDisplayName(e.model); displayName != "" && (bestDisplayName == "" || len(displayName) > len(bestDisplayName)) {
				bestDisplayName = displayName
			}
			if contextLength := openRouterModelContextLength(e.model); contextLength > bestContextLength {
				bestContextLength = contextLength
			}
			if maxCompletion := openRouterModelMaxCompletionTokens(e.model); maxCompletion > bestMaxCompletion {
				bestMaxCompletion = maxCompletion
			}
			bestParams = unionModalities(bestParams, openRouterModelSupportedParameters(e.model))
			if reasoning := openRouterModelReasoningJSON(e.model); reasoning != "" && (bestReasoning == "" || len(reasoning) > len(bestReasoning)) {
				bestReasoning = reasoning
			}
			if cutoff := strings.TrimSpace(e.model.KnowledgeCutoff); cutoff != "" {
				bestKnowledgeCutoff = cutoff
			}
			inMod, outMod := openRouterModelModalities(e.model)
			bestModalities.input = unionModalities(bestModalities.input, inMod)
			if imageGenerationBase {
				bestModalities.output = unionModalities(bestModalities.output, imageOutputModalities(outMod))
			} else {
				bestModalities.output = unionModalities(bestModalities.output, outMod)
			}
		}

		// Apply the merged data back to the base model.
		updated := false

		if !imageGenerationBase && (bestInputPrice != baseModel.InputPricePerMillion ||
			bestOutputPrice != baseModel.OutputPricePerMillion ||
			bestCachedPrice != baseModel.CachedPricePerMillion ||
			bestCacheReadPrice != baseModel.CacheReadPricePerMillion ||
			bestCacheWritePrice != baseModel.CacheWritePricePerMillion) {
			baseModel.PricingMode = "token"
			baseModel.InputPricePerMillion = bestInputPrice
			baseModel.OutputPricePerMillion = bestOutputPrice
			baseModel.CachedPricePerMillion = bestCachedPrice
			baseModel.CacheReadPricePerMillion = bestCacheReadPrice
			baseModel.CacheWritePricePerMillion = bestCacheWritePrice
			updated = true
		}

		if len(bestModalities.input) > len(baseModel.InputModalities) ||
			len(bestModalities.output) > len(baseModel.OutputModalities) {
			baseModel.InputModalities = bestModalities.input
			baseModel.OutputModalities = bestModalities.output
			updated = true
		}

		if bestDesc != "" && bestDesc != baseModel.Description && openRouterShouldSyncDescription(baseModel) {
			baseModel.Description = bestDesc
			updated = true
		}
		if bestDisplayName != "" && bestDisplayName != baseModel.DisplayName && openRouterShouldSyncDisplayName(baseModel) {
			baseModel.DisplayName = bestDisplayName
			updated = true
		}
		if bestContextLength > baseModel.ContextLength {
			baseModel.ContextLength = bestContextLength
			updated = true
		}
		if bestMaxCompletion > baseModel.MaxCompletionTokens {
			baseModel.MaxCompletionTokens = bestMaxCompletion
			updated = true
		}
		if len(bestParams) > len(baseModel.SupportedParameters) {
			baseModel.SupportedParameters = bestParams
			updated = true
		}
		if bestReasoning != "" && (baseModel.Reasoning == "" || len(bestReasoning) > len(baseModel.Reasoning)) {
			baseModel.Reasoning = bestReasoning
			updated = true
		}
		if bestKnowledgeCutoff != "" && bestKnowledgeCutoff != baseModel.KnowledgeCutoff {
			baseModel.KnowledgeCutoff = bestKnowledgeCutoff
			updated = true
		}

		if updated {
			if err := UpsertModelConfigForTenant(tenantID, baseModel); err != nil {
				return fmt.Errorf("merge variant group for %s: %w", baseID, err)
			}
		}
	}

	return nil
}
