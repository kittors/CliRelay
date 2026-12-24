// Package gemini provides request translation functionality for Gemini to Claude Code API compatibility.
// It handles parsing and transforming Gemini API requests into Claude Code API format,
// extracting model information, system instructions, message contents, and tool declarations.
// The package performs JSON data transformation to ensure compatibility
// between Gemini API format and Claude Code API's expected format.
package gemini

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/thinking"
	translatorcommon "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var (
	user    = ""
	account = ""
	session = ""
)

// ConvertGeminiRequestToClaude parses and transforms a Gemini API request into Claude Code API format.
// It extracts the model name, system instruction, message contents, and tool declarations
// from the raw JSON request and returns them in the format expected by the Claude Code API.
// The function performs comprehensive transformation including:
// 1. Model name mapping and generation configuration extraction
// 2. System instruction conversion to Claude Code format
// 3. Message content conversion with proper role mapping
// 4. Tool call and tool result handling with FIFO queue for ID matching
// 5. Image and file data conversion to Claude Code base64 format
// 6. Tool declaration and tool choice configuration mapping
//
// Parameters:
//   - modelName: The name of the model to use for the request
//   - rawJSON: The raw JSON request data from the Gemini API
//   - stream: A boolean indicating if the request is for a streaming response
//
// Returns:
//   - []byte: The transformed request data in Claude Code API format
func ConvertGeminiRequestToClaude(modelName string, inputRawJSON []byte, stream bool) []byte {
	rawJSON := inputRawJSON

	if account == "" {
		u, _ := uuid.NewRandom()
		account = u.String()
	}
	if session == "" {
		u, _ := uuid.NewRandom()
		session = u.String()
	}
	if user == "" {
		sum := sha256.Sum256([]byte(account + session))
		user = hex.EncodeToString(sum[:])
	}
	userID := fmt.Sprintf("user_%s_account_%s_session_%s", user, account, session)

	// Base Claude message payload
	out := fmt.Sprintf(`{"model":"","max_tokens":32000,"messages":[],"metadata":{"user_id":"%s"}}`, userID)

	root := gjson.ParseBytes(rawJSON)

	// Helper for generating tool call IDs in the form: toolu_<alphanum>
	// This ensures unique identifiers for tool calls in the Claude Code format
	genToolCallID := func() string {
		const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
		var b strings.Builder
		// 24 chars random suffix for uniqueness
		for i := 0; i < 24; i++ {
			n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(letters))))
			b.WriteByte(letters[n.Int64()])
		}
		return "toolu_" + b.String()
	}

	// FIFO queue to store tool call IDs for matching with tool results
	// Gemini uses sequential pairing across possibly multiple in-flight
	// functionCalls, so we keep a FIFO queue of generated tool IDs and
	// consume them in order when functionResponses arrive.
	var pendingToolIDs []string

	// Model mapping to specify which Claude Code model to use
	out, _ = sjson.Set(out, "model", modelName)

	// Generation config extraction from Gemini format
	if genConfig := root.Get("generationConfig"); genConfig.Exists() {
		// Max output tokens configuration
		if maxTokens := genConfig.Get("maxOutputTokens"); maxTokens.Exists() {
			out, _ = sjson.Set(out, "max_tokens", maxTokens.Int())
		}
		// Temperature setting for controlling response randomness
		if temp := genConfig.Get("temperature"); temp.Exists() {
			out, _ = sjson.Set(out, "temperature", temp.Float())
		} else if topP := genConfig.Get("topP"); topP.Exists() {
			// Top P setting for nucleus sampling (filtered out if temperature is set)
			out, _ = sjson.Set(out, "top_p", topP.Float())
		}
		// Stop sequences configuration for custom termination conditions
		if stopSeqs := genConfig.Get("stopSequences"); stopSeqs.Exists() && stopSeqs.IsArray() {
			var stopSequences []string
			stopSeqs.ForEach(func(_, value gjson.Result) bool {
				stopSequences = append(stopSequences, value.String())
				return true
			})
			if len(stopSequences) > 0 {
				out, _ = sjson.Set(out, "stop_sequences", stopSequences)
			}
		}
		// Include thoughts configuration for reasoning process visibility
		// Translator only does format conversion, ApplyThinking handles model capability validation.
		if thinkingConfig := genConfig.Get("thinkingConfig"); thinkingConfig.Exists() && thinkingConfig.IsObject() {
			thinkingLevel := thinkingConfig.Get("thinkingLevel")
			if !thinkingLevel.Exists() {
				thinkingLevel = thinkingConfig.Get("thinking_level")
			}
			if thinkingLevel.Exists() {
				level := strings.ToLower(strings.TrimSpace(thinkingLevel.String()))
				switch level {
				case "":
				case "none":
					out, _ = sjson.Set(out, "thinking.type", "disabled")
					out, _ = sjson.Delete(out, "thinking.budget_tokens")
				case "auto":
					out, _ = sjson.Set(out, "thinking.type", "enabled")
					out, _ = sjson.Delete(out, "thinking.budget_tokens")
				default:
					if budget, ok := thinking.ConvertLevelToBudget(level); ok {
						out, _ = sjson.Set(out, "thinking.type", "enabled")
						out, _ = sjson.Set(out, "thinking.budget_tokens", budget)
					}
				}
			} else {
				thinkingBudget := thinkingConfig.Get("thinkingBudget")
				if !thinkingBudget.Exists() {
					thinkingBudget = thinkingConfig.Get("thinking_budget")
				}
				if thinkingBudget.Exists() {
					budget := int(thinkingBudget.Int())
					switch budget {
					case 0:
						out, _ = sjson.Set(out, "thinking.type", "disabled")
						out, _ = sjson.Delete(out, "thinking.budget_tokens")
					case -1:
						out, _ = sjson.Set(out, "thinking.type", "enabled")
						out, _ = sjson.Delete(out, "thinking.budget_tokens")
					default:
						out, _ = sjson.Set(out, "thinking.type", "enabled")
						out, _ = sjson.Set(out, "thinking.budget_tokens", budget)
					}
				} else if includeThoughts := thinkingConfig.Get("includeThoughts"); includeThoughts.Exists() && includeThoughts.Type == gjson.True {
					out, _ = sjson.Set(out, "thinking.type", "enabled")
				} else if includeThoughts := thinkingConfig.Get("include_thoughts"); includeThoughts.Exists() && includeThoughts.Type == gjson.True {
					out, _ = sjson.Set(out, "thinking.type", "enabled")
				}
			}
		}
	}

	// Messages are collected here and written into out once, after the
	// contents. sjson.SetRaw(out, "messages.-1", ...) per message copied the
	// whole request each time, which grew with the square of the history (see
	// translatorcommon.JSONArrayBuilder). The template already holds
	// "messages":[] and nothing reads it back before it is written, so the
	// result is byte-for-byte the same.
	var messageNodes translatorcommon.JSONArrayBuilder

	// System instruction conversion to Claude Code format
	if sysInstr := root.Get("system_instruction"); sysInstr.Exists() {
		if parts := sysInstr.Get("parts"); parts.Exists() && parts.IsArray() {
			var systemText strings.Builder
			parts.ForEach(func(_, part gjson.Result) bool {
				if text := part.Get("text"); text.Exists() {
					if systemText.Len() > 0 {
						systemText.WriteString("\n")
					}
					systemText.WriteString(text.String())
				}
				return true
			})
			if systemText.Len() > 0 {
				// Create system message in Claude Code format
				systemMessage := `{"role":"user","content":[{"type":"text","text":""}]}`
				systemMessage, _ = sjson.Set(systemMessage, "content.0.text", systemText.String())
				messageNodes.Append(systemMessage)
			}
		}
	}

	// Contents conversion to messages with proper role mapping
	if contents := root.Get("contents"); contents.Exists() && contents.IsArray() {
		contents.ForEach(func(_, content gjson.Result) bool {
			role := content.Get("role").String()
			// Map Gemini roles to Claude Code roles
			if role == "model" {
				role = "assistant"
			}

			if role == "function" {
				role = "user"
			}

			if role == "tool" {
				role = "user"
			}

			// Create message structure in Claude Code format
			msg := `{"role":"","content":[]}`
			msg, _ = sjson.Set(msg, "role", role)

			if parts := content.Get("parts"); parts.Exists() && parts.IsArray() {
				parts.ForEach(func(_, part gjson.Result) bool {
					// Text content conversion
					if text := part.Get("text"); text.Exists() {
						textContent := `{"type":"text","text":""}`
						textContent, _ = sjson.Set(textContent, "text", text.String())
						msg, _ = sjson.SetRaw(msg, "content.-1", textContent)
						return true
					}

					// Function call (from model/assistant) conversion to tool use
					if fc := part.Get("functionCall"); fc.Exists() && role == "assistant" {
						toolUse := `{"type":"tool_use","id":"","name":"","input":{}}`

						// Generate a unique tool ID and enqueue it for later matching
						// with the corresponding functionResponse
						toolID := genToolCallID()
						pendingToolIDs = append(pendingToolIDs, toolID)
						toolUse, _ = sjson.Set(toolUse, "id", toolID)

						if name := fc.Get("name"); name.Exists() {
							toolUse, _ = sjson.Set(toolUse, "name", name.String())
						}
						if args := fc.Get("args"); args.Exists() && args.IsObject() {
							toolUse, _ = sjson.SetRaw(toolUse, "input", args.Raw)
						}
						msg, _ = sjson.SetRaw(msg, "content.-1", toolUse)
						return true
					}

					// Function response (from user) conversion to tool result
					if fr := part.Get("functionResponse"); fr.Exists() {
						toolResult := `{"type":"tool_result","tool_use_id":"","content":""}`

						// Attach the oldest queued tool_id to pair the response
						// with its call. If the queue is empty, generate a new id.
						var toolID string
						if len(pendingToolIDs) > 0 {
							toolID = pendingToolIDs[0]
							// Pop the first element from the queue
							pendingToolIDs = pendingToolIDs[1:]
						} else {
							// Fallback: generate new ID if no pending tool_use found
							toolID = genToolCallID()
						}
						toolResult, _ = sjson.Set(toolResult, "tool_use_id", toolID)

						parsed := translatorcommon.ParseGeminiFunctionResponse(fr)
						if parsed.HasImage() {
							toolResult, _ = sjson.SetRaw(toolResult, "content", translatorcommon.ToClaudeContent(parsed))
						} else if len(parsed.Parts) > 0 {
							toolResult, _ = sjson.Set(toolResult, "content", parsed.Text())
						} else if parsed.Raw.Exists() {
							toolResult, _ = sjson.Set(toolResult, "content", parsed.Text())
						}
						msg, _ = sjson.SetRaw(msg, "content.-1", toolResult)
						return true
					}

					// Inline media (inline_data / inlineData) conversion to Claude format
					inlineData := part.Get("inline_data")
					mimeKey := "mime_type"
					if !inlineData.Exists() {
						inlineData = part.Get("inlineData")
						mimeKey = "mimeType"
					}
					if inlineData.Exists() {
						mimeType := inlineData.Get(mimeKey).String()
						if mimeType == "" {
							mimeType = inlineData.Get("mime_type").String()
						}
						if mimeType == "" {
							mimeType = inlineData.Get("mimeType").String()
						}
						data := inlineData.Get("data").String()
						blockType := "image"
						if strings.EqualFold(strings.TrimSpace(strings.SplitN(mimeType, ";", 2)[0]), "application/pdf") {
							blockType = "document"
						}
						mediaContent := `{"type":"","source":{"type":"base64","media_type":"","data":""}}`
						mediaContent, _ = sjson.Set(mediaContent, "type", blockType)
						if mimeType != "" {
							mediaContent, _ = sjson.Set(mediaContent, "source.media_type", mimeType)
						}
						if data != "" {
							mediaContent, _ = sjson.Set(mediaContent, "source.data", data)
						}
						msg, _ = sjson.SetRaw(msg, "content.-1", mediaContent)
						return true
					}

					// File data conversion to text content with file info
					fileData := part.Get("file_data")
					fileURIKey := "file_uri"
					fileMimeKey := "mime_type"
					if !fileData.Exists() {
						fileData = part.Get("fileData")
						fileURIKey = "fileUri"
						fileMimeKey = "mimeType"
					}
					if fileData.Exists() {
						fileURI := strings.TrimSpace(fileData.Get(fileURIKey).String())
						if fileURI == "" {
							fileURI = strings.TrimSpace(fileData.Get("file_uri").String())
						}
						if fileURI == "" {
							fileURI = strings.TrimSpace(fileData.Get("fileUri").String())
						}
						mimeType := fileData.Get(fileMimeKey).String()
						if mimeType == "" {
							mimeType = fileData.Get("mime_type").String()
						}
						if mimeType == "" {
							mimeType = fileData.Get("mimeType").String()
						}
						baseMime := strings.ToLower(strings.TrimSpace(strings.SplitN(mimeType, ";", 2)[0]))
						if translatorcommon.IsRemoteImageURL(fileURI) && (baseMime == "" || strings.HasPrefix(baseMime, "image/")) {
							imageContent := `{"type":"image","source":{"type":"url","url":""}}`
							imageContent, _ = sjson.Set(imageContent, "source.url", fileURI)
							msg, _ = sjson.SetRaw(msg, "content.-1", imageContent)
							return true
						}
						// For non-image or non-http file data, preserve existing text summary.
						textContent := `{"type":"text","text":""}`
						fileInfo := "File: " + fileURI
						if mimeType != "" {
							fileInfo += " (Type: " + mimeType + ")"
						}
						textContent, _ = sjson.Set(textContent, "text", fileInfo)
						msg, _ = sjson.SetRaw(msg, "content.-1", textContent)
						return true
					}

					return true
				})
			}

			// Only add message if it has content
			if contentArray := gjson.Get(msg, "content"); contentArray.Exists() && len(contentArray.Array()) > 0 {
				messageNodes.Append(msg)
			}

			return true
		})
	}
	if messageNodes.Len() > 0 {
		out, _ = sjson.SetRaw(out, "messages", messageNodes.String())
	}

	tcSpec, _ := translatorcommon.ParseGeminiToolConfig(root)

	// Tools mapping: Gemini functionDeclarations -> Claude Code tools
	hasAnthropicTools := false
	if tools := root.Get("tools"); tools.Exists() && tools.IsArray() {
		var anthropicTools []interface{}

		tools.ForEach(func(_, tool gjson.Result) bool {
			if funcDecls := tool.Get("functionDeclarations"); funcDecls.Exists() && funcDecls.IsArray() {
				funcDecls.ForEach(func(_, funcDecl gjson.Result) bool {
					if !tcSpec.AllowsTool(funcDecl.Get("name").String()) {
						return true
					}
					anthropicTool := `{"name":"","description":"","input_schema":{}}`

					if name := funcDecl.Get("name"); name.Exists() {
						anthropicTool, _ = sjson.Set(anthropicTool, "name", name.String())
					}
					if desc := funcDecl.Get("description"); desc.Exists() {
						anthropicTool, _ = sjson.Set(anthropicTool, "description", desc.String())
					}
					if params := funcDecl.Get("parameters"); params.Exists() {
						// Clean up the parameters schema for Claude Code compatibility
						cleaned := params.Raw
						cleaned, _ = sjson.Set(cleaned, "additionalProperties", false)
						cleaned, _ = sjson.Set(cleaned, "$schema", "http://json-schema.org/draft-07/schema#")
						anthropicTool, _ = sjson.SetRaw(anthropicTool, "input_schema", cleaned)
					} else if params = funcDecl.Get("parametersJsonSchema"); params.Exists() {
						// Clean up the parameters schema for Claude Code compatibility
						cleaned := params.Raw
						cleaned, _ = sjson.Set(cleaned, "additionalProperties", false)
						cleaned, _ = sjson.Set(cleaned, "$schema", "http://json-schema.org/draft-07/schema#")
						anthropicTool, _ = sjson.SetRaw(anthropicTool, "input_schema", cleaned)
					}

					anthropicTools = append(anthropicTools, gjson.Parse(anthropicTool).Value())
					return true
				})
			}
			return true
		})

		if len(anthropicTools) > 0 {
			out, _ = sjson.Set(out, "tools", anthropicTools)
			hasAnthropicTools = true
		}
	}

	// Tool config mapping from Gemini format to Claude Code format
	if tcJSON := translatorcommon.ClaudeToolChoiceJSON(tcSpec, false, hasAnthropicTools); tcJSON != "" {
		out, _ = sjson.SetRaw(out, "tool_choice", tcJSON)
	}

	// Stream setting configuration
	out, _ = sjson.Set(out, "stream", stream)

	// Convert tool parameter types to lowercase for Claude Code compatibility
	out = translatorcommon.LowerToolSchemaTypes(out)

	return translatorcommon.OutputFormatFromGemini(root).WriteClaude([]byte(out), modelName)
}
