// Package claude provides request translation functionality for Claude API.
// It handles parsing and transforming Claude API requests into the internal client format,
// extracting model information, system instructions, message contents, and tool declarations.
// The package also performs JSON data cleaning and transformation to ensure compatibility
// between Claude API format and the internal client's expected format.
package claude

import (
	"bytes"
	"strings"

	translatorcommon "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/common"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/translator/gemini/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const geminiClaudeThoughtSignature = "skip_thought_signature_validator"

// ConvertClaudeRequestToGemini parses a Claude API request and returns a complete
// Gemini CLI request body (as JSON bytes) ready to be sent via SendRawMessageStream.
// All JSON transformations are performed using gjson/sjson.
//
// Parameters:
//   - modelName: The name of the model.
//   - rawJSON: The raw JSON request from the Claude API.
//   - stream: A boolean indicating if the request is for a streaming response.
//
// Returns:
//   - []byte: The transformed request in Gemini CLI format.
func ConvertClaudeRequestToGemini(modelName string, inputRawJSON []byte, _ bool) []byte {
	rawJSON := inputRawJSON
	rawJSON = bytes.Replace(rawJSON, []byte(`"url":{"type":"string","format":"uri",`), []byte(`"url":{"type":"string",`), -1)

	// Build output Gemini CLI request JSON
	out := `{"contents":[]}`
	out, _ = sjson.Set(out, "model", modelName)

	// system instruction
	if systemResult := gjson.GetBytes(rawJSON, "system"); systemResult.IsArray() {
		systemInstruction := `{"role":"user","parts":[]}`
		hasSystemParts := false
		systemResult.ForEach(func(_, systemPromptResult gjson.Result) bool {
			if systemPromptResult.Get("type").String() == "text" {
				textResult := systemPromptResult.Get("text")
				if textResult.Type == gjson.String {
					part := `{"text":""}`
					part, _ = sjson.Set(part, "text", textResult.String())
					systemInstruction, _ = sjson.SetRaw(systemInstruction, "parts.-1", part)
					hasSystemParts = true
				}
			}
			return true
		})
		if hasSystemParts {
			out, _ = sjson.SetRaw(out, "system_instruction", systemInstruction)
		}
	} else if systemResult.Type == gjson.String {
		out, _ = sjson.Set(out, "system_instruction.parts.-1.text", systemResult.String())
	}

	// Contents are collected here and written into out once after the
	// messages. sjson.SetRaw(out, "contents.-1", ...) per message copied the
	// whole request each time, which grew with the square of the history (see
	// translatorcommon.JSONArrayBuilder). The template already holds an empty
	// contents array and nothing reads it back before it is written, so the
	// result is byte-for-byte the same.
	var contentNodes translatorcommon.JSONArrayBuilder

	// contents
	if messagesResult := gjson.GetBytes(rawJSON, "messages"); messagesResult.IsArray() {
		messagesResult.ForEach(func(_, messageResult gjson.Result) bool {
			roleResult := messageResult.Get("role")
			if roleResult.Type != gjson.String {
				return true
			}
			role := roleResult.String()
			if role == "assistant" {
				role = "model"
			} else if role == "system" {
				// Gemini contents[] only accepts "user" and "model"; keep inline system messages in place.
				role = "user"
			}

			contentJSON := `{"role":"","parts":[]}`
			contentJSON, _ = sjson.Set(contentJSON, "role", role)

			contentsResult := messageResult.Get("content")
			if contentsResult.IsArray() {
				contentsResult.ForEach(func(_, contentResult gjson.Result) bool {
					switch contentResult.Get("type").String() {
					case "text":
						if contentResult.Get("text").String() == "" {
							return true
						}
						part := `{"text":""}`
						part, _ = sjson.Set(part, "text", contentResult.Get("text").String())
						contentJSON, _ = sjson.SetRaw(contentJSON, "parts.-1", part)

					case "tool_use":
						functionName := contentResult.Get("name").String()
						functionArgs := contentResult.Get("input").String()
						argsResult := gjson.Parse(functionArgs)
						if argsResult.IsObject() && gjson.Valid(functionArgs) {
							part := `{"thoughtSignature":"","functionCall":{"name":"","args":{}}}`
							part, _ = sjson.Set(part, "thoughtSignature", geminiClaudeThoughtSignature)
							part, _ = sjson.Set(part, "functionCall.name", functionName)
							part, _ = sjson.SetRaw(part, "functionCall.args", functionArgs)
							contentJSON, _ = sjson.SetRaw(contentJSON, "parts.-1", part)
						}

					case "tool_result":
						toolCallID := contentResult.Get("tool_use_id").String()
						if toolCallID == "" {
							return true
						}
						funcName := toolCallID
						toolCallIDs := strings.Split(toolCallID, "-")
						if len(toolCallIDs) > 1 {
							funcName = strings.Join(toolCallIDs[0:len(toolCallIDs)-1], "-")
						}
						part := `{"functionResponse":{"name":"","response":{"result":""}}}`
						part, _ = sjson.Set(part, "functionResponse.name", funcName)
						if parsed := translatorcommon.ParseToolResult(contentResult.Get("content")); parsed.HasImage() {
							fr := translatorcommon.SetGeminiFunctionResponse(gjson.Get(part, "functionResponse").Raw, parsed)
							part, _ = sjson.SetRaw(part, "functionResponse", fr)
						} else {
							part, _ = sjson.Set(part, "functionResponse.response.result", contentResult.Get("content").Raw)
						}
						contentJSON, _ = sjson.SetRaw(contentJSON, "parts.-1", part)

					case "image":
						sourceResult := contentResult.Get("source")
						switch sourceResult.Get("type").String() {
						case "base64":
							inlineData := `{}`
							if mimeType := sourceResult.Get("media_type").String(); mimeType != "" {
								inlineData, _ = sjson.Set(inlineData, "mimeType", mimeType)
							}
							if data := sourceResult.Get("data").String(); data != "" {
								inlineData, _ = sjson.Set(inlineData, "data", data)
							}
							part := `{}`
							part, _ = sjson.SetRaw(part, "inlineData", inlineData)
							contentJSON, _ = sjson.SetRaw(contentJSON, "parts.-1", part)
						case "url":
							if imageURL := strings.TrimSpace(sourceResult.Get("url").String()); imageURL != "" {
								part := `{"fileData":{"mimeType":"","fileUri":""}}`
								part, _ = sjson.Set(part, "fileData.mimeType", translatorcommon.ImageMimeFromURL(imageURL))
								part, _ = sjson.Set(part, "fileData.fileUri", imageURL)
								contentJSON, _ = sjson.SetRaw(contentJSON, "parts.-1", part)
							}
						}

					case "document":
						sourceResult := contentResult.Get("source")
						switch sourceResult.Get("type").String() {
						case "base64":
							mimeType := strings.TrimSpace(sourceResult.Get("media_type").String())
							data := strings.TrimSpace(sourceResult.Get("data").String())
							if mimeType != "" && data != "" {
								part := `{"inlineData":{"mimeType":"","data":""}}`
								part, _ = sjson.Set(part, "inlineData.mimeType", mimeType)
								part, _ = sjson.Set(part, "inlineData.data", data)
								contentJSON, _ = sjson.SetRaw(contentJSON, "parts.-1", part)
							}
						case "text":
							if text := sourceResult.Get("data").String(); text != "" {
								part := `{"text":""}`
								part, _ = sjson.Set(part, "text", text)
								contentJSON, _ = sjson.SetRaw(contentJSON, "parts.-1", part)
							}
						}
					}
					return true
				})
				if len(gjson.Get(contentJSON, "parts").Array()) == 0 {
					return true
				}
				contentNodes.Append(contentJSON)
			} else if contentsResult.Type == gjson.String {
				if contentsResult.String() == "" {
					return true
				}
				part := `{"text":""}`
				part, _ = sjson.Set(part, "text", contentsResult.String())
				contentJSON, _ = sjson.SetRaw(contentJSON, "parts.-1", part)
				contentNodes.Append(contentJSON)
			}
			return true
		})
	}

	if contentNodes.Len() > 0 {
		out, _ = sjson.SetRaw(out, "contents", contentNodes.String())
	}

	// tools
	if toolsResult := gjson.GetBytes(rawJSON, "tools"); toolsResult.IsArray() {
		// Declarations are collected and the tools array written once: appending
		// each one to tools.0.functionDeclarations copied the whole request,
		// contents included, per tool. The old code created the array right
		// before the first append, so it sits at the same place either way.
		var declarations translatorcommon.JSONArrayBuilder
		var declaredNames map[string]struct{}
		toolsResult.ForEach(func(_, toolResult gjson.Result) bool {
			inputSchemaResult := toolResult.Get("input_schema")
			if inputSchemaResult.Exists() && inputSchemaResult.IsObject() {
				inputSchema := inputSchemaResult.Raw
				tool, _ := sjson.Delete(toolResult.Raw, "input_schema")
				tool, _ = sjson.SetRaw(tool, "parametersJsonSchema", inputSchema)
				tool = translatorcommon.StripAnthropicToolFieldsForGemini(tool)
				if gjson.Valid(tool) && gjson.Parse(tool).IsObject() {
					declarations.Append(tool)
					if name := toolResult.Get("name").String(); name != "" {
						if declaredNames == nil {
							declaredNames = make(map[string]struct{})
						}
						declaredNames[name] = struct{}{}
					}
				}
			}
			return true
		})
		if declarations.Len() > 0 {
			out, _ = sjson.SetRaw(out, "tools", `[{"functionDeclarations":`+declarations.String()+`}]`)
			tcSpec := translatorcommon.ParseClaudeToolChoice(gjson.GetBytes(rawJSON, "tool_choice"))
			if _, ok := declaredNames[tcSpec.Name]; tcSpec.Kind != translatorcommon.ToolChoiceNamed || ok {
				if fcJSON := translatorcommon.GeminiFunctionCallingConfigJSON(tcSpec); fcJSON != "" {
					out, _ = sjson.SetRaw(out, "toolConfig.functionCallingConfig", fcJSON)
				}
			}
		} else {
			out, _ = sjson.Delete(out, "tools")
		}
	}

	// Map Anthropic thinking -> Gemini thinkingBudget/include_thoughts when enabled
	// Translator only does format conversion, ApplyThinking handles model capability validation.
	if t := gjson.GetBytes(rawJSON, "thinking"); t.Exists() && t.IsObject() {
		switch t.Get("type").String() {
		case "enabled":
			if b := t.Get("budget_tokens"); b.Exists() && b.Type == gjson.Number {
				budget := int(b.Int())
				out, _ = sjson.Set(out, "generationConfig.thinkingConfig.thinkingBudget", budget)
				out, _ = sjson.Set(out, "generationConfig.thinkingConfig.includeThoughts", true)
			}
		case "adaptive":
			// Keep adaptive as a high level sentinel; ApplyThinking resolves it
			// to model-specific max capability.
			out, _ = sjson.Set(out, "generationConfig.thinkingConfig.thinkingLevel", "high")
			out, _ = sjson.Set(out, "generationConfig.thinkingConfig.includeThoughts", true)
		}
	}
	if v := gjson.GetBytes(rawJSON, "temperature"); v.Exists() && v.Type == gjson.Number {
		out, _ = sjson.Set(out, "generationConfig.temperature", v.Num)
	}
	if v := gjson.GetBytes(rawJSON, "top_p"); v.Exists() && v.Type == gjson.Number {
		out, _ = sjson.Set(out, "generationConfig.topP", v.Num)
	}
	if v := gjson.GetBytes(rawJSON, "top_k"); v.Exists() && v.Type == gjson.Number {
		out, _ = sjson.Set(out, "generationConfig.topK", v.Num)
	}

	result := []byte(out)
	result = translatorcommon.OutputFormatFromClaude(gjson.ParseBytes(rawJSON)).WriteGemini(result, "", modelName)
	result = common.AttachDefaultSafetySettings(result, "safetySettings")

	return result
}
