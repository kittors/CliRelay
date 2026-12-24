package responses

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/cache"
	translatorcommon "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/common"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/translator/gemini/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const geminiResponsesThoughtSignature = common.SkipThoughtSignatureSentinel

func buildGeminiThoughtPart(modelName string, item gjson.Result) string {
	summaryText := item.Get("summary.0.text").String()
	encrypted := item.Get("encrypted_content").String()
	sig := encrypted
	// Antigravity shares this translator for Claude models; leave Claude's
	// encrypted_content untouched so sanitizeAntigravityThoughts decides keep/drop.
	if cache.GetModelGroup(modelName) != "claude" {
		resolved, ok := cache.ResolveGeminiThoughtSignature(encrypted)
		if !ok {
			if summaryText == "" {
				return ""
			}
			resolved = geminiResponsesThoughtSignature
		}
		sig = resolved
	}
	thought := `{"text":"","thoughtSignature":"","thought":true}`
	thought, _ = sjson.Set(thought, "text", summaryText)
	thought, _ = sjson.Set(thought, "thoughtSignature", sig)
	return thought
}

func ConvertOpenAIResponsesRequestToGemini(modelName string, inputRawJSON []byte, stream bool) []byte {
	rawJSON := inputRawJSON

	// stream is part of the fixed translator signature.
	_ = stream

	// Base Gemini API template (do not include thinkingConfig by default)
	out := `{"contents":[]}`

	root := gjson.ParseBytes(rawJSON)

	// Extract system instruction from OpenAI "instructions" field
	if instructions := root.Get("instructions"); instructions.Exists() {
		systemInstr := `{"parts":[{"text":""}]}`
		systemInstr, _ = sjson.Set(systemInstr, "parts.0.text", instructions.String())
		out, _ = sjson.SetRaw(out, "system_instruction", systemInstr)
	}

	// Convert input messages to Gemini contents format
	if input := root.Get("input"); input.Exists() && input.IsArray() {
		items := input.Array()

		// Normalize consecutive function calls and outputs so each call is immediately followed by its response
		normalized := make([]gjson.Result, 0, len(items))
		for i := 0; i < len(items); {
			item := items[i]
			itemType := item.Get("type").String()
			itemRole := item.Get("role").String()
			if itemType == "" && itemRole != "" {
				itemType = "message"
			}

			if itemType == "function_call" {
				var calls []gjson.Result
				var outputs []gjson.Result

				for i < len(items) {
					next := items[i]
					nextType := next.Get("type").String()
					nextRole := next.Get("role").String()
					if nextType == "" && nextRole != "" {
						nextType = "message"
					}
					if nextType != "function_call" {
						break
					}
					calls = append(calls, next)
					i++
				}

				for i < len(items) {
					next := items[i]
					nextType := next.Get("type").String()
					nextRole := next.Get("role").String()
					if nextType == "" && nextRole != "" {
						nextType = "message"
					}
					if nextType != "function_call_output" {
						break
					}
					outputs = append(outputs, next)
					i++
				}

				if len(calls) > 0 {
					outputMap := make(map[string]gjson.Result, len(outputs))
					for _, out := range outputs {
						outputMap[out.Get("call_id").String()] = out
					}
					for _, call := range calls {
						normalized = append(normalized, call)
						callID := call.Get("call_id").String()
						if resp, ok := outputMap[callID]; ok {
							normalized = append(normalized, resp)
							delete(outputMap, callID)
						}
					}
					for _, out := range outputs {
						if _, ok := outputMap[out.Get("call_id").String()]; ok {
							normalized = append(normalized, out)
						}
					}
					continue
				}
			}

			if itemType == "function_call_output" {
				normalized = append(normalized, item)
				i++
				continue
			}

			normalized = append(normalized, item)
			i++
		}

		// Contents are collected here and written into out once after the loop.
		// sjson.SetRaw(out, "contents.-1", ...) per item copied the whole request
		// each time (see translatorcommon.JSONArrayBuilder). The template already holds
		// "contents":[] as its first key and nothing in the loop reads the array
		// back, so the result is byte-for-byte the same.
		var contents translatorcommon.JSONArrayBuilder
		// callNames maps a call_id to the name of the first function_call that
		// carries it: the match the old code found by rescanning the whole input
		// for every function_call_output. Built on first use.
		var callNames map[string]string
		pendingThought := ""
		flushPendingThought := func() {
			if pendingThought == "" {
				return
			}
			thoughtContent := `{"role":"model","parts":[]}`
			thoughtContent, _ = sjson.SetRaw(thoughtContent, "parts.-1", pendingThought)
			contents.Append(thoughtContent)
			pendingThought = ""
		}

		for _, item := range normalized {
			itemType := item.Get("type").String()
			itemRole := item.Get("role").String()
			if itemType == "" && itemRole != "" {
				itemType = "message"
			}

			switch itemType {
			case "message":
				if strings.EqualFold(itemRole, "system") {
					if contentArray := item.Get("content"); contentArray.Exists() {
						systemInstr := ""
						if systemInstructionResult := gjson.Get(out, "system_instruction"); systemInstructionResult.Exists() {
							systemInstr = systemInstructionResult.Raw
						} else {
							systemInstr = `{"parts":[]}`
						}

						if contentArray.IsArray() {
							contentArray.ForEach(func(_, contentItem gjson.Result) bool {
								part := `{"text":""}`
								text := contentItem.Get("text").String()
								part, _ = sjson.Set(part, "text", text)
								systemInstr, _ = sjson.SetRaw(systemInstr, "parts.-1", part)
								return true
							})
						} else if contentArray.Type == gjson.String {
							part := `{"text":""}`
							part, _ = sjson.Set(part, "text", contentArray.String())
							systemInstr, _ = sjson.SetRaw(systemInstr, "parts.-1", part)
						}

						if systemInstr != `{"parts":[]}` {
							out, _ = sjson.SetRaw(out, "system_instruction", systemInstr)
						}
					}
					continue
				}
				flushPendingThought()

				// Handle regular messages
				// Note: In Responses format, model outputs may appear as content items with type "output_text"
				// even when the message.role is "user". We split such items into distinct Gemini messages
				// with roles derived from the content type to match docs/convert-2.md.
				if contentArray := item.Get("content"); contentArray.Exists() && contentArray.IsArray() {
					currentRole := ""
					var currentParts []string

					flush := func() {
						if currentRole == "" || len(currentParts) == 0 {
							currentParts = nil
							return
						}
						one := `{"role":"","parts":[]}`
						one, _ = sjson.Set(one, "role", currentRole)
						for _, part := range currentParts {
							one, _ = sjson.SetRaw(one, "parts.-1", part)
						}
						contents.Append(one)
						currentParts = nil
					}

					contentArray.ForEach(func(_, contentItem gjson.Result) bool {
						contentType := contentItem.Get("type").String()
						if contentType == "" {
							contentType = "input_text"
						}

						effRole := "user"
						if itemRole != "" {
							switch strings.ToLower(itemRole) {
							case "assistant", "model":
								effRole = "model"
							default:
								effRole = strings.ToLower(itemRole)
							}
						}
						if contentType == "output_text" {
							effRole = "model"
						}
						if effRole == "assistant" {
							effRole = "model"
						}

						if currentRole != "" && effRole != currentRole {
							flush()
							currentRole = ""
						}
						if currentRole == "" {
							currentRole = effRole
						}

						var partJSON string
						switch contentType {
						case "input_text", "output_text":
							if text := contentItem.Get("text"); text.Exists() {
								partJSON = `{"text":""}`
								partJSON, _ = sjson.Set(partJSON, "text", text.String())
							}
						case "input_image":
							rawURL := contentItem.Get("image_url")
							imageURL := rawURL.String()
							if rawURL.IsObject() {
								imageURL = rawURL.Get("url").String()
							}
							if imageURL == "" {
								imageURL = contentItem.Get("url").String()
							}
							if mimeType, data, ok := translatorcommon.ParseDataURL(imageURL); ok && data != "" {
								if mimeType == "" {
									mimeType = "application/octet-stream"
								}
								partJSON = `{"inline_data":{"mime_type":"","data":""}}`
								partJSON, _ = sjson.Set(partJSON, "inline_data.mime_type", mimeType)
								partJSON, _ = sjson.Set(partJSON, "inline_data.data", data)
							} else if translatorcommon.IsRemoteImageURL(imageURL) {
								partJSON = `{"file_data":{"mime_type":"","file_uri":""}}`
								partJSON, _ = sjson.Set(partJSON, "file_data.mime_type", translatorcommon.ImageMimeFromURL(imageURL))
								partJSON, _ = sjson.Set(partJSON, "file_data.file_uri", imageURL)
							}
						case "input_file":
							fileData := contentItem.Get("file_data").String()
							filename := contentItem.Get("filename").String()
							if mimeType, data, ok := translatorcommon.ResolveFileData(fileData, filename); ok {
								partJSON = `{"inline_data":{"mime_type":"","data":""}}`
								partJSON, _ = sjson.Set(partJSON, "inline_data.mime_type", mimeType)
								partJSON, _ = sjson.Set(partJSON, "inline_data.data", data)
							}
						case "input_audio":
							audio := contentItem.Get("input_audio")
							data := strings.TrimSpace(audio.Get("data").String())
							if mimeType, ok := translatorcommon.AudioMimeFromFormat(audio.Get("format").String()); ok && data != "" {
								partJSON = `{"inline_data":{"mime_type":"","data":""}}`
								partJSON, _ = sjson.Set(partJSON, "inline_data.mime_type", mimeType)
								partJSON, _ = sjson.Set(partJSON, "inline_data.data", data)
							}
						}

						if partJSON != "" {
							currentParts = append(currentParts, partJSON)
						}
						return true
					})

					flush()
				} else if contentArray.Type == gjson.String {
					effRole := "user"
					if itemRole != "" {
						switch strings.ToLower(itemRole) {
						case "assistant", "model":
							effRole = "model"
						default:
							effRole = strings.ToLower(itemRole)
						}
					}

					one := `{"role":"","parts":[{"text":""}]}`
					one, _ = sjson.Set(one, "role", effRole)
					one, _ = sjson.Set(one, "parts.0.text", contentArray.String())
					contents.Append(one)
				}
			case "function_call":
				// Handle function calls - convert to model message with functionCall
				name := item.Get("name").String()
				arguments := item.Get("arguments").String()

				modelContent := `{"role":"model","parts":[]}`
				if pendingThought != "" {
					modelContent, _ = sjson.SetRaw(modelContent, "parts.-1", pendingThought)
					pendingThought = ""
				}
				functionCall := `{"functionCall":{"name":"","args":{}}}`
				functionCall, _ = sjson.Set(functionCall, "functionCall.name", name)
				functionCall, _ = sjson.Set(functionCall, "thoughtSignature", geminiResponsesThoughtSignature)
				functionCall, _ = sjson.Set(functionCall, "functionCall.id", item.Get("call_id").String())

				// Parse arguments JSON string and set as args object
				if arguments != "" {
					argsResult := gjson.Parse(arguments)
					functionCall, _ = sjson.SetRaw(functionCall, "functionCall.args", argsResult.Raw)
				}

				modelContent, _ = sjson.SetRaw(modelContent, "parts.-1", functionCall)
				contents.Append(modelContent)

			case "function_call_output":
				flushPendingThought()
				// Handle function call outputs - convert to function message with functionResponse
				callID := item.Get("call_id").String()

				functionContent := `{"role":"function","parts":[]}`
				functionResponse := `{"functionResponse":{"name":"","response":{}}}`

				// We need to extract the function name from the previous function_call
				// For now, we'll use a placeholder or extract from context if available
				functionName := "unknown" // This should ideally be matched with the corresponding function_call

				// Find the corresponding function call name by matching call_id
				if callNames == nil {
					callNames = functionCallNamesByID(input)
				}
				if name, ok := callNames[callID]; ok {
					functionName = name
				}

				functionResponse, _ = sjson.Set(functionResponse, "functionResponse.name", functionName)
				functionResponse, _ = sjson.Set(functionResponse, "functionResponse.id", callID)

				// Set the function response result safely
				outputItem := item.Get("output")
				if parsed := translatorcommon.ParseToolResult(outputItem); parsed.HasImage() {
					fr := translatorcommon.SetGeminiFunctionResponse(gjson.Get(functionResponse, "functionResponse").Raw, parsed)
					functionResponse, _ = sjson.SetRaw(functionResponse, "functionResponse", fr)
				} else if outputItem.IsObject() || outputItem.IsArray() {
					functionResponse, _ = sjson.SetRaw(functionResponse, "functionResponse.response.result", outputItem.Raw)
				} else if outputItem.Exists() {
					val := outputItem.String()
					if outputItem.Type == gjson.String && gjson.Valid(val) {
						parsed := gjson.Parse(val)
						if parsed.IsObject() || parsed.IsArray() {
							functionResponse, _ = sjson.SetRaw(functionResponse, "functionResponse.response.result", parsed.Raw)
						} else {
							functionResponse, _ = sjson.Set(functionResponse, "functionResponse.response.result", val)
						}
					} else {
						functionResponse, _ = sjson.Set(functionResponse, "functionResponse.response.result", val)
					}
				}
				functionContent, _ = sjson.SetRaw(functionContent, "parts.-1", functionResponse)
				contents.Append(functionContent)

			case "reasoning":
				flushPendingThought()
				pendingThought = buildGeminiThoughtPart(modelName, item)
			}
		}
		flushPendingThought()
		if contents.Len() > 0 {
			out, _ = sjson.SetRaw(out, "contents", contents.String())
		}
	} else if input.Exists() && input.Type == gjson.String {
		// Simple string input conversion to user message
		userContent := `{"role":"user","parts":[{"text":""}]}`
		userContent, _ = sjson.Set(userContent, "parts.0.text", input.String())
		out, _ = sjson.SetRaw(out, "contents.-1", userContent)
	}

	// Convert tools to Gemini functionDeclarations format
	tcSpec := translatorcommon.ParseOpenAIToolChoice(root.Get("tool_choice"))
	if tools := root.Get("tools"); tools.Exists() && tools.IsArray() {
		geminiTools := `[{"functionDeclarations":[]}]`

		tools.ForEach(func(_, tool gjson.Result) bool {
			if tool.Get("type").String() == "function" {
				if !tcSpec.AllowsTool(tool.Get("name").String()) {
					return true
				}
				funcDecl := `{"name":"","description":"","parametersJsonSchema":{}}`

				if name := tool.Get("name"); name.Exists() {
					funcDecl, _ = sjson.Set(funcDecl, "name", name.String())
				}
				if desc := tool.Get("description"); desc.Exists() {
					funcDecl, _ = sjson.Set(funcDecl, "description", desc.String())
				}
				if params := tool.Get("parameters"); params.Exists() {
					// Convert parameter types from OpenAI format to Gemini format
					cleaned := params.Raw
					// Convert type values to uppercase for Gemini
					paramsResult := gjson.Parse(cleaned)
					if properties := paramsResult.Get("properties"); properties.Exists() {
						properties.ForEach(func(key, value gjson.Result) bool {
							if propType := value.Get("type"); propType.Exists() {
								cleaned, _ = sjson.Set(cleaned, "properties."+key.String()+".type", geminiSchemaType(propType))
							}
							return true
						})
					}
					// Set the overall type to OBJECT
					cleaned, _ = sjson.Set(cleaned, "type", "OBJECT")
					funcDecl, _ = sjson.SetRaw(funcDecl, "parametersJsonSchema", cleaned)
				}

				geminiTools, _ = sjson.SetRaw(geminiTools, "0.functionDeclarations.-1", funcDecl)
			}
			return true
		})

		// Only add tools if there are function declarations
		if funcDecls := gjson.Get(geminiTools, "0.functionDeclarations"); funcDecls.Exists() && len(funcDecls.Array()) > 0 {
			out, _ = sjson.SetRaw(out, "tools", geminiTools)
			if fcJSON := translatorcommon.GeminiFunctionCallingConfigJSON(tcSpec); fcJSON != "" {
				out, _ = sjson.SetRaw(out, "toolConfig.functionCallingConfig", fcJSON)
			}
		}
	}

	// Handle generation config from OpenAI format
	if maxOutputTokens := root.Get("max_output_tokens"); maxOutputTokens.Exists() {
		genConfig := `{"maxOutputTokens":0}`
		genConfig, _ = sjson.Set(genConfig, "maxOutputTokens", maxOutputTokens.Int())
		out, _ = sjson.SetRaw(out, "generationConfig", genConfig)
	}

	// Handle temperature if present
	if temperature := root.Get("temperature"); temperature.Exists() {
		if !gjson.Get(out, "generationConfig").Exists() {
			out, _ = sjson.SetRaw(out, "generationConfig", `{}`)
		}
		out, _ = sjson.Set(out, "generationConfig.temperature", temperature.Float())
	}

	// Handle top_p if present
	if topP := root.Get("top_p"); topP.Exists() {
		if !gjson.Get(out, "generationConfig").Exists() {
			out, _ = sjson.SetRaw(out, "generationConfig", `{}`)
		}
		out, _ = sjson.Set(out, "generationConfig.topP", topP.Float())
	}

	// Handle stop sequences
	if stopSequences := root.Get("stop_sequences"); stopSequences.Exists() && stopSequences.IsArray() {
		if !gjson.Get(out, "generationConfig").Exists() {
			out, _ = sjson.SetRaw(out, "generationConfig", `{}`)
		}
		var sequences []string
		stopSequences.ForEach(func(_, seq gjson.Result) bool {
			sequences = append(sequences, seq.String())
			return true
		})
		out, _ = sjson.Set(out, "generationConfig.stopSequences", sequences)
	}

	// Apply thinking configuration: convert OpenAI Responses API reasoning.effort to Gemini thinkingConfig.
	// Inline translation-only mapping; capability checks happen later in ApplyThinking.
	re := root.Get("reasoning.effort")
	if re.Exists() {
		effort := strings.ToLower(strings.TrimSpace(re.String()))
		if effort != "" {
			thinkingPath := "generationConfig.thinkingConfig"
			if effort == "auto" {
				out, _ = sjson.Set(out, thinkingPath+".thinkingBudget", -1)
				out, _ = sjson.Set(out, thinkingPath+".includeThoughts", true)
			} else {
				out, _ = sjson.Set(out, thinkingPath+".thinkingLevel", effort)
				out, _ = sjson.Set(out, thinkingPath+".includeThoughts", effort != "none")
			}
		}
	}

	result := []byte(out)
	result = translatorcommon.OutputFormatFromResponses(root).WriteGemini(result, "", modelName)
	result = common.AttachDefaultSafetySettings(result, "safetySettings")
	return result
}

// geminiSchemaType normalizes a JSON Schema "type" value into a Gemini Type enum member.
// JSON Schema 2020-12 permits union types such as ["boolean", "null"], and gjson renders
// those through Result.String() as the raw array text, so uppercasing directly would emit
// an invalid enum like "[\"BOOLEAN\",\"NULL\"]" and Gemini rejects the request with 400.
// Unions collapse to their first non-null member and all-null unions fall back to STRING,
// matching how util.flattenTypeArrays treats the same shapes on the Antigravity path.
func geminiSchemaType(propType gjson.Result) string {
	if !propType.IsArray() {
		return strings.ToUpper(propType.String())
	}
	for _, item := range propType.Array() {
		if member := item.String(); member != "null" {
			return strings.ToUpper(member)
		}
	}
	return "STRING"
}

// functionCallNamesByID maps each call_id in input to the name of the first
// function_call item that carries it. Only items whose type is exactly
// "function_call" count, as in the per-output scan this replaces.
func functionCallNamesByID(input gjson.Result) map[string]string {
	names := make(map[string]string)
	input.ForEach(func(_, item gjson.Result) bool {
		if item.Get("type").String() != "function_call" {
			return true
		}
		id := item.Get("call_id").String()
		if _, seen := names[id]; !seen {
			names[id] = item.Get("name").String()
		}
		return true
	})
	return names
}
