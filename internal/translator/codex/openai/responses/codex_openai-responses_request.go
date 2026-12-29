package responses

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/jsonview"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const codexResponsesImageBridgeModel = "gpt-5.4-mini"

func ConvertOpenAIResponsesRequestToCodex(modelName string, inputRawJSON []byte, _ bool) []byte {
	rawJSON, request := normalizeOpenAIResponsesImageRequest(inputRawJSON)

	// One-pass top-level mutate: avoid N full-document sjson copies on large bodies.
	sets := map[string][]byte{
		"stream":  util.JSONBool(true),
		"store":   util.JSONBool(false),
		"include": []byte(`["reasoning.encrypted_content"]`),
	}
	toolsResult, toolChoiceResult, inputResult := request.View("tools"), request.View("tool_choice"), request.View("input")

	if request.View("parallel_tool_calls").Type != gjson.False {
		sets["parallel_tool_calls"] = util.JSONBool(true)
	}
	dels := []string{
		"max_output_tokens",
		"max_completion_tokens",
		"temperature",
		"top_p",
		"service_tier",
		"truncation",
		"user",
		"context_management",
	}
	if toolChoiceResult.Exists() && !hasNonEmptyArray(toolsResult) {
		// Responses Lite declares tools inside input[].additional_tools; only strip tool_choice when neither location has tools.
		if !bytes.Contains(rawJSON, []byte("additional_tools")) || !inputResult.IsArray() || !hasNonEmptyAdditionalTools(inputResult) {
			dels = append(dels, "tool_choice")
		}
	}

	switch {
	case inputResult.Type == gjson.String:
		input, _ := sjson.Set(`[{"type":"message","role":"user","content":[{"type":"input_text","text":""}]}]`, "0.content.0.text", inputResult.String())
		sets["input"] = []byte(input)
	case inputResult.IsArray():
		if rewritten, ok := rewriteInputSystemRoles(inputResult); ok {
			sets["input"] = rewritten
		}
	}

	return util.MutateTopLevelObject(rawJSON, sets, dels)
}

func hasNonEmptyArray(arr gjson.Result) bool {
	if !arr.IsArray() {
		return false
	}
	nonEmpty := false
	arr.ForEach(func(_, _ gjson.Result) bool {
		nonEmpty = true
		return false
	})
	return nonEmpty
}

func hasNonEmptyAdditionalTools(input gjson.Result) bool {
	found := false
	input.ForEach(func(_, item gjson.Result) bool {
		if item.Get("type").String() == "additional_tools" && hasNonEmptyArray(item.Get("tools")) {
			found = true
			return false
		}
		return true
	})
	return found
}

// normalizeOpenAIResponsesImageRequest also returns the top level of the
// request it made. The request may be a conversation of tens of megabytes, so
// its members are found in one walk (see jsonview) that every step shares.
func normalizeOpenAIResponsesImageRequest(rawJSON []byte) ([]byte, jsonview.Object) {
	request := jsonview.ParseObject(rawJSON)
	if normalized, changed := normalizeOpenAIResponsesPromptInput(rawJSON, request); changed {
		rawJSON, request = normalized, jsonview.ParseObject(normalized)
	}

	requestModel := strings.TrimSpace(request.Get("model").String())
	isImageOnlyModel := isOpenAIResponsesImageOnlyModel(requestModel)
	toolIndex := firstImageGenerationToolIndex(request)
	if toolIndex < 0 && !isImageOnlyModel {
		return rawJSON, request
	}

	// Codex Desktop offers the image tool with every turn of a conversation, so
	// what is looked up for each of them comes out of request. Rewriting is rare
	// and such a body usually small; keep sjson there.
	changed := isImageOnlyModel
	if toolIndex < 0 {
		rawJSON, _ = sjson.SetRawBytes(rawJSON, "tools", []byte(`[]`))
		rawJSON, _ = sjson.SetRawBytes(rawJSON, "tools.-1", []byte(`{"type":"image_generation"}`))
		toolIndex = 0
	}

	toolModelPath := fmt.Sprintf("tools.%d.model", toolIndex)
	if isImageOnlyModel && strings.TrimSpace(gjson.GetBytes(rawJSON, toolModelPath).String()) == "" {
		rawJSON, _ = sjson.SetBytes(rawJSON, toolModelPath, requestModel)
	}

	for _, field := range []string{
		"size",
		"quality",
		"background",
		"output_format",
		"output_compression",
		"moderation",
		"style",
		"partial_images",
	} {
		if !request.View(field).Exists() {
			continue
		}
		changed = true
		toolFieldPath := fmt.Sprintf("tools.%d.%s", toolIndex, field)
		if gjson.GetBytes(rawJSON, toolFieldPath).Exists() {
			rawJSON, _ = sjson.DeleteBytes(rawJSON, field)
			continue
		}
		rawJSON, _ = sjson.SetRawBytes(rawJSON, toolFieldPath, []byte(gjson.GetBytes(rawJSON, field).Raw))
		rawJSON, _ = sjson.DeleteBytes(rawJSON, field)
	}

	if isImageOnlyModel {
		if !gjson.GetBytes(rawJSON, "tool_choice").Exists() {
			rawJSON, _ = sjson.SetRawBytes(rawJSON, "tool_choice", []byte(`{"type":"image_generation"}`))
		}
		rawJSON, _ = sjson.SetBytes(rawJSON, "model", codexResponsesImageBridgeModel)
	}

	if changed {
		request = jsonview.ParseObject(rawJSON)
	}
	return rawJSON, request
}

func normalizeOpenAIResponsesPromptInput(rawJSON []byte, request jsonview.Object) ([]byte, bool) {
	if request.View("input").Exists() {
		return rawJSON, false
	}
	prompt := strings.TrimSpace(request.View("prompt").String())
	if prompt == "" {
		return rawJSON, false
	}
	return util.MutateTopLevelObject(rawJSON, map[string][]byte{
		"input": util.JSONString(prompt),
	}, []string{"prompt"}), true
}

func firstImageGenerationToolIndex(request jsonview.Object) int {
	tools := request.View("tools")
	if !tools.IsArray() {
		return -1
	}
	for index, tool := range tools.Array() {
		if strings.TrimSpace(tool.Get("type").String()) == "image_generation" {
			return index
		}
	}
	return -1
}

func isOpenAIResponsesImageOnlyModel(model string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "gpt-image-")
}

// rewriteInputSystemRoles rebuilds the input array once, converting role "system" -> "developer".
// Returns ok=false when no change is needed so callers can skip the top-level rewrite.
func rewriteInputSystemRoles(inputResult gjson.Result) ([]byte, bool) {
	if !inputResult.IsArray() {
		return nil, false
	}
	arr := inputResult.Array()
	changed := false
	for _, item := range arr {
		if item.Get("role").String() == "system" {
			changed = true
			break
		}
	}
	if !changed {
		return nil, false
	}

	var b bytes.Buffer
	b.Grow(len(inputResult.Raw))
	b.WriteByte('[')
	for i, item := range arr {
		if i > 0 {
			b.WriteByte(',')
		}
		if item.Get("role").String() != "system" {
			b.WriteString(item.Raw)
			continue
		}
		// Small object: one sjson on the item fragment only (not the whole request body).
		rewritten, err := sjson.Set(item.Raw, "role", "developer")
		if err != nil {
			b.WriteString(item.Raw)
			continue
		}
		b.WriteString(rewritten)
	}
	b.WriteByte(']')
	return b.Bytes(), true
}

// convertSystemRoleToDeveloper traverses the input array and converts any message items
// with role "system" to role "developer". This is necessary because Codex API does not
// accept "system" role in the input array.
func convertSystemRoleToDeveloper(rawJSON []byte) []byte {
	inputResult := gjson.GetBytes(rawJSON, "input")
	rewritten, ok := rewriteInputSystemRoles(inputResult)
	if !ok {
		return rawJSON
	}
	return util.MutateTopLevelObject(rawJSON, map[string][]byte{"input": rewritten}, nil)
}
