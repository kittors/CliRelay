package modelconfig

import (
	"database/sql"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	log "github.com/sirupsen/logrus"
)

// seedModelChannels lists the provider channels whose static models are seeded
// into the model library.
//
// xai was missing from this list, which is why no Grok model ever reached the
// library: the catalog knew them, but the library — what the channel-group editor
// and the pricing table read — did not, so a request for one was rejected with
// "not in the allowed models of channel group" and the operator had no way to add
// it from the console.
func seedModelChannels() []string {
	return []string{
		"claude",
		"gemini",
		"vertex",
		"gemini-cli",
		"aistudio",
		"codex",
		"qwen",
		"iflow",
		"kimi",
		"cline",
		"opencode-go",
		"antigravity",
		"xai",
		"minimax",
	}
}

// applyMediaGenerationSeedDefaults stamps the billing and modality shape a media
// model needs onto a seed row.
//
// Image and video models are billed per invocation rather than per token, so a row
// seeded with the default token pricing would under-report spend. The
// classification lives in internal/registry alongside the model definitions, so
// adding a provider does not mean hunting for every branch that special-cased a
// model ID.
func applyMediaGenerationSeedDefaults(row *ModelConfigRow, modelID string) {
	applyImageGenerationSeedDefaults(row, modelID)
	applyVideoGenerationSeedDefaults(row, modelID)
}

// applyVideoGenerationSeedDefaults is the video half. It is separate from the
// image one because the two classifications must not bleed into each other: a
// video model that classified as an image model would be offered on the
// /images/* endpoints it cannot serve.
func applyVideoGenerationSeedDefaults(row *ModelConfigRow, modelID string) {
	if row == nil || !registry.IsVideoGenerationModel(modelID) {
		return
	}
	row.InputModalities = registry.VideoGenerationInputModalities(modelID)
	row.OutputModalities = registry.VideoGenerationOutputModalities()
	row.PricingMode = "call"
	if price, description, ok := registry.VideoGenerationModelDefaults(modelID); ok {
		row.PricePerCall = price
		row.Description = description
	}
}

// isMediaGenerationModel reports whether a model is billed per call because it
// produces images or video.
func isMediaGenerationModel(modelID string) bool {
	return registry.IsImageGenerationModel(modelID) || registry.IsVideoGenerationModel(modelID)
}

// repairMediaGenerationModelConfigRows promotes pre-existing media rows into the
// model library.
//
// Rows for these models can predate their catalog entry — legacy pricing import
// creates them with source 'legacy-pricing', which the library scope filters out.
// The effect is that the channel-group editor cannot offer the model, so a request
// for it is rejected with "not in the allowed models of channel group" and the
// operator has no way to fix it from the console.
//
// Only 'legacy-pricing' rows are touched: 'user' rows carry deliberate operator
// pricing, and 'openrouter' rows already surface in the library. Every tenant is
// covered, because the seed itself only ever wrote the system tenant.
func repairMediaGenerationModelConfigRows(db *sql.DB) {
	if db == nil {
		return
	}
	defaults := defaultModelConfigRows()
	targets := make([]ModelConfigRow, 0)
	for _, row := range defaults {
		if !isMediaGenerationModel(row.ModelID) {
			continue
		}
		targets = append(targets, row)
	}
	if len(targets) == 0 {
		return
	}
	now := nowRFC3339()
	// 9 bind parameters per model (4 CASE expressions * 2 + 1 IN) + 1 updated_at.
	batchSize := (maxBatchParams - 1) / 9
	for start := 0; start < len(targets); start += batchSize {
		end := start + batchSize
		if end > len(targets) {
			end = len(targets)
		}
		batch := targets[start:end]
		inPairs := make([]caseStringPair, 0, len(batch))
		outPairs := make([]caseStringPair, 0, len(batch))
		ownerPairs := make([]caseStringPair, 0, len(batch))
		namePairs := make([]caseStringPair, 0, len(batch))
		ids := make([]any, 0, len(batch))
		for _, row := range batch {
			inPairs = append(inPairs, caseStringPair{modelID: row.ModelID, value: encodeModelModalities(row.InputModalities)})
			outPairs = append(outPairs, caseStringPair{modelID: row.ModelID, value: encodeModelModalities(row.OutputModalities)})
			ownerPairs = append(ownerPairs, caseStringPair{modelID: row.ModelID, value: row.OwnedBy})
			namePairs = append(namePairs, caseStringPair{modelID: row.ModelID, value: row.DisplayName})
			ids = append(ids, row.ModelID)
		}
		inSQL, inArgs := buildStringCaseSQL("input_modalities", inPairs)
		outSQL, outArgs := buildStringCaseSQL("output_modalities", outPairs)
		ownerSQL, ownerArgs := buildStringCaseSQL("owned_by", ownerPairs)
		nameSQL, nameArgs := buildStringCaseSQL("display_name", namePairs)

		query := `UPDATE model_configs
			 SET source = 'seed',
			     pricing_mode = 'call',
			     input_modalities = ` + inSQL + `,
			     output_modalities = ` + outSQL + `,
			     owned_by = CASE WHEN owned_by = '' THEN ` + ownerSQL + ` ELSE owned_by END,
			     display_name = CASE WHEN display_name = '' THEN ` + nameSQL + ` ELSE display_name END,
			     updated_at = ?
			 WHERE source = 'legacy-pricing' AND model_id IN (` + buildPlaceholders(len(batch)) + `)`
		args := make([]any, 0, len(batch)*9+1)
		args = append(args, inArgs...)
		args = append(args, outArgs...)
		args = append(args, ownerArgs...)
		args = append(args, nameArgs...)
		args = append(args, now)
		args = append(args, ids...)
		if _, err := db.Exec(query, args...); err != nil {
			log.Warnf("sqlite/modelconfig: repair media model config batch [%d:%d]: %v", start, end, err)
		}
	}
}
