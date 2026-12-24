// Package claude provides request translation functionality for Claude Code API compatibility.
// This package handles the conversion of Claude Code API requests into Gemini CLI-compatible
// JSON format, transforming message contents, system instructions, and tool declarations
// into the format expected by Gemini CLI API clients. It performs JSON data transformation
// to ensure compatibility between Claude Code API format and Gemini CLI API's expected format.
package claude

import (
	"bytes"
	"strings"

	translatorcommon "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/common"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/translator/gemini/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const geminiCLIClaudeThoughtSignature = "skip_thought_signature_validator"

// ConvertClaudeRequestToCLI parses and transforms a Claude Code API request into Gemini CLI API format.
// It extracts the model name, system instruction, message contents, and tool declarations
// from the raw JSON request and returns them in the format expected by the Gemini CLI API.
// The function performs the following transformations:
// 1. Extracts the model information from the request
// 2. Restructures the JSON to match Gemini CLI API format
// 3. Converts system instructions to the expected format
// 4. Maps message contents with proper role transformations
// 5. Handles tool declarations and tool choices
// 6. Maps generation configuration parameters
//
// Parameters:
//   - modelName: The name of the model to use for the request
//   - rawJSON: The raw JSON request data from the Claude Code API
//   - stream: A boolean indicating if the request is for a streaming response (unused in current implementation)
//
// Returns:
//   - []byte: The transformed request data in Gemini CLI API format
func ConvertClaudeRequestToCLI(modelName string, inputRawJSON []byte, _ bool) []byte {
	rawJSON := inputRawJSON
	rawJSON = bytes.Replace(rawJSON, []byte(`"url":{"type":"string","format":"uri",`), []byte(`"url":{"type":"string",`), -1)

	// Build output Gemini CLI request JSON
	out := `{"model":"","request":{"contents":[]}}`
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
			out, _ = sjson.SetRaw(out, "request.systemInstruction", systemInstruction)
		}
	} else if systemResult.Type == gjson.String {
		out, _ = sjson.Set(out, "request.systemInstruction.parts.-1.text", systemResult.String())
	}

	// Contents are collected here and written into out once after the
	// messages. sjson.SetRaw(out, "request.contents.-1", ...) per message copied the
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
				// Gemini CLI contents[] only accepts "user" and "model"; keep inline system messages in place.
				role = "user"
			}

			contentJSON := `{"role":"","parts":[]}`
			contentJSON, _ = sjson.Set(contentJSON, "role", role)

			contentsResult := messageResult.Get("content")
			if contentsResult.IsArray() {
				contentsResult.ForEach(func(_, contentResult gjson.Result) bool {
					switch contentResult.Get("type").String() {
					case "text":
						part := `{"text":""}`
						part, _ = sjson.Set(part, "text", contentResult.Get("text").String())
						contentJSON, _ = sjson.SetRaw(contentJSON, "parts.-1", part)

					case "tool_use":
						functionName := contentResult.Get("name").String()
						functionArgs := contentResult.Get("input").String()
						argsResult := gjson.Parse(functionArgs)
						if argsResult.IsObject() && gjson.Valid(functionArgs) {
							part := `{"thoughtSignature":"","functionCall":{"name":"","args":{}}}`
							part, _ = sjson.Set(part, "thoughtSignature", geminiCLIClaudeThoughtSignature)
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
						source := contentResult.Get("source")
						switch source.Get("type").String() {
						case "base64":
							mimeType := source.Get("media_type").String()
							data := source.Get("data").String()
							if mimeType != "" && data != "" {
								part := `{"inlineData":{"mime_type":"","data":""}}`
								part, _ = sjson.Set(part, "inlineData.mime_type", mimeType)
								part, _ = sjson.Set(part, "inlineData.data", data)
								contentJSON, _ = sjson.SetRaw(contentJSON, "parts.-1", part)
							}
						case "url":
							if imageURL := strings.TrimSpace(source.Get("url").String()); imageURL != "" {
								part := `{"fileData":{"mimeType":"","fileUri":""}}`
								part, _ = sjson.Set(part, "fileData.mimeType", translatorcommon.ImageMimeFromURL(imageURL))
								part, _ = sjson.Set(part, "fileData.fileUri", imageURL)
								contentJSON, _ = sjson.SetRaw(contentJSON, "parts.-1", part)
							}
						}

					case "document":
						source := contentResult.Get("source")
						switch source.Get("type").String() {
						case "base64":
							mimeType := strings.TrimSpace(source.Get("media_type").String())
							data := strings.TrimSpace(source.Get("data").String())
							if mimeType != "" && data != "" {
								part := `{"inlineData":{"mime_type":"","data":""}}`
								part, _ = sjson.Set(part, "inlineData.mime_type", mimeType)
								part, _ = sjson.Set(part, "inlineData.data", data)
								contentJSON, _ = sjson.SetRaw(contentJSON, "parts.-1", part)
							}
						case "text":
							if text := source.Get("data").String(); text != "" {
								part := `{"text":""}`
								part, _ = sjson.Set(part, "text", text)
								contentJSON, _ = sjson.SetRaw(contentJSON, "parts.-1", part)
							}
						}
					}
					return true
				})
				contentNodes.Append(contentJSON)
			} else if contentsResult.Type == gjson.String {
				part := `{"text":""}`
				part, _ = sjson.Set(part, "text", contentsResult.String())
				contentJSON, _ = sjson.SetRaw(contentJSON, "parts.-1", part)
				contentNodes.Append(contentJSON)
			}
			return true
		})
	}

	if contentNodes.Len() > 0 {
		out, _ = sjson.SetRaw(out, "request.contents", contentNodes.String())
	}

	// tools
	if toolsResult := gjson.GetBytes(rawJSON, "tools"); toolsResult.IsArray() {
		// Declarations are collected and the tools array written once: appending
		// each one to request.tools.0.functionDeclarations copied the whole request,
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
			out, _ = sjson.SetRaw(out, "request.tools", `[{"functionDeclarations":`+declarations.String()+`}]`)
			tcSpec := translatorcommon.ParseClaudeToolChoice(gjson.GetBytes(rawJSON, "tool_choice"))
			if _, ok := declaredNames[tcSpec.Name]; tcSpec.Kind != translatorcommon.ToolChoiceNamed || ok {
				if fcJSON := translatorcommon.GeminiFunctionCallingConfigJSON(tcSpec); fcJSON != "" {
					out, _ = sjson.SetRaw(out, "request.toolConfig.functionCallingConfig", fcJSON)
				}
			}
		} else {
			out, _ = sjson.Delete(out, "request.tools")
		}
	}

	// Map Anthropic thinking -> Gemini thinkingBudget/include_thoughts when type==enabled
	if t := gjson.GetBytes(rawJSON, "thinking"); t.Exists() && t.IsObject() {
		switch t.Get("type").String() {
		case "enabled":
			if b := t.Get("budget_tokens"); b.Exists() && b.Type == gjson.Number {
				budget := int(b.Int())
				out, _ = sjson.Set(out, "request.generationConfig.thinkingConfig.thinkingBudget", budget)
				out, _ = sjson.Set(out, "request.generationConfig.thinkingConfig.includeThoughts", true)
			}
		case "adaptive":
			// Keep adaptive as a high level sentinel; ApplyThinking resolves it
			// to model-specific max capability.
			out, _ = sjson.Set(out, "request.generationConfig.thinkingConfig.thinkingLevel", "high")
			out, _ = sjson.Set(out, "request.generationConfig.thinkingConfig.includeThoughts", true)
		}
	}
	if v := gjson.GetBytes(rawJSON, "temperature"); v.Exists() && v.Type == gjson.Number {
		out, _ = sjson.Set(out, "request.generationConfig.temperature", v.Num)
	}
	if v := gjson.GetBytes(rawJSON, "top_p"); v.Exists() && v.Type == gjson.Number {
		out, _ = sjson.Set(out, "request.generationConfig.topP", v.Num)
	}
	if v := gjson.GetBytes(rawJSON, "top_k"); v.Exists() && v.Type == gjson.Number {
		out, _ = sjson.Set(out, "request.generationConfig.topK", v.Num)
	}

	outBytes := []byte(out)
	outBytes = translatorcommon.OutputFormatFromClaude(gjson.ParseBytes(rawJSON)).WriteGemini(outBytes, "request.", modelName)
	outBytes = common.AttachDefaultSafetySettings(outBytes, "request.safetySettings")

	return outBytes
}
