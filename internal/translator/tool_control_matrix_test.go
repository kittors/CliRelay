package translator_test

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"strconv"
	"strings"
	"testing"

	antigravityClaude "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/antigravity/claude"
	antigravityGemini "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/antigravity/gemini"
	antigravityChat "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/antigravity/openai/chat-completions"
	antigravityResponses "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/antigravity/openai/responses"
	claudeGemini "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/claude/gemini"
	claudeChat "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/claude/openai/chat-completions"
	claudeResponses "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/claude/openai/responses"
	codexClaude "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/codex/claude"
	codexGemini "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/codex/gemini"
	codexChat "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/codex/openai/chat-completions"
	codexResponses "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/codex/openai/responses"
	geminiCLIClaude "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/gemini-cli/claude"
	geminiCLIGemini "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/gemini-cli/gemini"
	geminiCLIChat "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/gemini-cli/openai/chat-completions"
	geminiCLIResponses "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/gemini-cli/openai/responses"
	geminiClaude "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/gemini/claude"
	geminiChat "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/gemini/openai/chat-completions"
	geminiResponses "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/gemini/openai/responses"
	openaiClaude "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/openai/claude"
	openaiGemini "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/openai/gemini"
	openaiResponses "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/openai/openai/responses"
	"github.com/tidwall/gjson"
)

type converterFunc func(model string, rawJSON []byte, stream bool) []byte

const (
	claudeToolsTwo = `[
		{"name":"tool_a","description":"a","input_schema":{"type":"object","properties":{"x":{"type":"string"}}}},
		{"name":"tool_b","description":"b","input_schema":{"type":"object","properties":{"y":{"type":"string"}}}}
	]`
	claudeToolsStrict = `[
		{"name":"tool_a","description":"a","strict":true,"input_schema":{"type":"object","properties":{"x":{"type":"string"}}}},
		{"name":"tool_b","description":"b","strict":false,"input_schema":{"type":"object","properties":{"y":{"type":"string"}}}}
	]`
	claudeToolsAnthropicOnly = `[
		{"name":"tool_a","description":"a","allowed_callers":["direct","code_execution_20250825"],"defer_loading":true,"eager_input_streaming":true,"strict":true,"input_schema":{"type":"object","properties":{"x":{"type":"string"}}}}
	]`
	chatToolsTwo = `[
		{"type":"function","function":{"name":"tool_a","description":"a","parameters":{"type":"object","properties":{"x":{"type":"string"}}}}},
		{"type":"function","function":{"name":"tool_b","description":"b","parameters":{"type":"object","properties":{"y":{"type":"string"}}}}}
	]`
	chatToolsStrict = `[
		{"type":"function","function":{"name":"tool_a","description":"a","strict":true,"parameters":{"type":"object","properties":{"x":{"type":"string"}}}}},
		{"type":"function","function":{"name":"tool_b","description":"b","strict":false,"parameters":{"type":"object","properties":{"y":{"type":"string"}}}}}
	]`
	chatToolsWithSearch = `[
		{"type":"function","function":{"name":"tool_a","description":"a","parameters":{"type":"object","properties":{}}}},
		{"type":"function","function":{"name":"tool_b","description":"b","parameters":{"type":"object","properties":{}}}},
		{"google_search":{}}
	]`
	responsesToolsTwo = `[
		{"type":"function","name":"tool_a","description":"a","parameters":{"type":"object","properties":{"x":{"type":"string"}}}},
		{"type":"function","name":"tool_b","description":"b","parameters":{"type":"object","properties":{"y":{"type":"string"}}}}
	]`
	responsesToolsStrict = `[
		{"type":"function","name":"tool_a","description":"a","strict":true,"parameters":{"type":"object","properties":{"x":{"type":"string"}}}},
		{"type":"function","name":"tool_b","description":"b","strict":false,"parameters":{"type":"object","properties":{"y":{"type":"string"}}}}
	]`
	geminiToolsTwo = `[
		{"functionDeclarations":[
			{"name":"tool_a","description":"a","parameters":{"type":"object","properties":{"x":{"type":"string"}}}},
			{"name":"tool_b","description":"b","parameters":{"type":"object","properties":{"y":{"type":"string"}}}}
		]}
	]`
	geminiToolsThree = `[
		{"functionDeclarations":[
			{"name":"tool_a","description":"a","parameters":{"type":"object","properties":{"x":{"type":"string"}}}},
			{"name":"tool_b","description":"b","parameters":{"type":"object","properties":{"y":{"type":"string"}}}},
			{"name":"tool_c","description":"c","parameters":{"type":"object","properties":{"z":{"type":"string"}}}}
		]}
	]`
	claudeWebSearchOnly     = `[{"type":"web_search_20250305","name":"web_search"}]`
	claudeWebSearchPlusTool = `[
		{"type":"web_search_20250305","name":"web_search"},
		{"name":"tool_a","description":"a","input_schema":{"type":"object","properties":{"x":{"type":"string"}}}}
	]`
	responsesLiteInput = `[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]},{"type":"additional_tools","tools":[{"type":"function","name":"tool_a","parameters":{"type":"object"}}]}]`
	longMCPToolName    = "mcp__very_long_server_name_for_testing_shortening_limit__execute_special_action"
)

func buildClaudeReq(tools, extra string) []byte {
	s := `{"model":"claude-sonnet-4-6","max_tokens":128,"messages":[{"role":"user","content":"hi"}]`
	if tools != "" {
		s += `,"tools":` + tools
	}
	if extra != "" {
		s += `,` + extra
	}
	return []byte(s + `}`)
}

func buildChatReq(tools, extra string) []byte {
	s := `{"model":"gpt-5.4","messages":[{"role":"user","content":"hi"}]`
	if tools != "" {
		s += `,"tools":` + tools
	}
	if extra != "" {
		s += `,` + extra
	}
	return []byte(s + `}`)
}

func buildResponsesReq(tools, extra string) []byte {
	s := `{"model":"gpt-5.4","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]`
	if tools != "" {
		s += `,"tools":` + tools
	}
	if extra != "" {
		s += `,` + extra
	}
	return []byte(s + `}`)
}

func buildGeminiReq(tools, extra string) []byte {
	s := `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]`
	if tools != "" {
		s += `,"tools":` + tools
	}
	if extra != "" {
		s += `,` + extra
	}
	return []byte(s + `}`)
}

func assertJSONField(t *testing.T, body []byte, path, wantRaw string) {
	t.Helper()
	got := gjson.GetBytes(body, path)
	if wantRaw == "" {
		if got.Exists() {
			t.Errorf("%s = %s, want absent (body: %s)", path, got.Raw, body)
		}
		return
	}
	if !got.Exists() {
		t.Errorf("%s absent, want %s (body: %s)", path, wantRaw, body)
		return
	}
	if !reflect.DeepEqual(got.Value(), gjson.Parse(wantRaw).Value()) {
		t.Errorf("%s = %s, want %s (body: %s)", path, got.Raw, wantRaw, body)
	}
}

func assertToolNames(t *testing.T, body []byte, path string, want []string) {
	t.Helper()
	got := gjson.GetBytes(body, path)
	if len(want) == 0 {
		if got.Exists() && len(got.Array()) > 0 {
			t.Errorf("%s = %s, want empty/absent", path, got.Raw)
		}
		return
	}
	arr := got.Array()
	names := make([]string, 0, len(arr))
	for _, item := range arr {
		names = append(names, item.String())
	}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("%s = %v, want %v (body: %s)", path, names, want, body)
	}
}

func TestToolControlMatrix(t *testing.T) {
	type assertion struct {
		path string
		want string // raw JSON, empty means must be absent
	}
	type matrixCase struct {
		name      string
		convert   converterFunc
		model     string
		input     []byte
		checks    []assertion
		toolPath  string
		wantTools []string
		absent    []string
	}

	cases := []matrixCase{
		// --- No tools: never emit tool_choice / toolConfig ---
		{"claude->chat/no_tools_auto", openaiClaude.ConvertClaudeRequestToOpenAI, "gpt-5.4", buildClaudeReq("", `"tool_choice":{"type":"auto"}`), []assertion{{"tool_choice", ""}}, "", nil, nil},
		{"claude->chat/no_tools_any", openaiClaude.ConvertClaudeRequestToOpenAI, "gpt-5.4", buildClaudeReq("", `"tool_choice":{"type":"any"}`), []assertion{{"tool_choice", ""}}, "", nil, nil},
		{"claude->chat/no_tools_named", openaiClaude.ConvertClaudeRequestToOpenAI, "gpt-5.4", buildClaudeReq("", `"tool_choice":{"type":"tool","name":"tool_a"}`), []assertion{{"tool_choice", ""}}, "", nil, nil},
		{"chat->claude/no_tools_auto", claudeChat.ConvertOpenAIRequestToClaude, "claude-sonnet-4-6", buildChatReq("", `"tool_choice":"auto"`), []assertion{{"tool_choice", ""}}, "", nil, nil},
		{"chat->claude/no_tools_required", claudeChat.ConvertOpenAIRequestToClaude, "claude-sonnet-4-6", buildChatReq("", `"tool_choice":"required"`), []assertion{{"tool_choice", ""}}, "", nil, nil},
		{"chat->claude/no_tools_named", claudeChat.ConvertOpenAIRequestToClaude, "claude-sonnet-4-6", buildChatReq("", `"tool_choice":{"type":"function","function":{"name":"tool_a"}}`), []assertion{{"tool_choice", ""}}, "", nil, nil},
		{"responses->claude/no_tools_required", claudeResponses.ConvertOpenAIResponsesRequestToClaude, "claude-sonnet-4-6", buildResponsesReq("", `"tool_choice":"required"`), []assertion{{"tool_choice", ""}}, "", nil, nil},
		{"responses->claude/no_tools_named", claudeResponses.ConvertOpenAIResponsesRequestToClaude, "claude-sonnet-4-6", buildResponsesReq("", `"tool_choice":{"type":"function","name":"tool_a"}`), []assertion{{"tool_choice", ""}}, "", nil, nil},
		{"responses->chat/no_tools_required", openaiResponses.ConvertOpenAIResponsesRequestToOpenAIChatCompletions, "gpt-5.4", buildResponsesReq("", `"tool_choice":"required"`), []assertion{{"tool_choice", ""}}, "", nil, nil},
		{"chat->codex/no_tools_auto", codexChat.ConvertOpenAIRequestToCodex, "gpt-5.4", buildChatReq("", `"tool_choice":"auto"`), []assertion{{"tool_choice", ""}}, "", nil, nil},
		{"chat->codex/no_tools_none", codexChat.ConvertOpenAIRequestToCodex, "gpt-5.4", buildChatReq("", `"tool_choice":"none"`), []assertion{{"tool_choice", ""}}, "", nil, nil},
		{"responses->codex/no_tools_none", codexResponses.ConvertOpenAIResponsesRequestToCodex, "gpt-5.4", buildResponsesReq("", `"tool_choice":"none"`), []assertion{{"tool_choice", ""}}, "", nil, nil},
		{"claude->gemini/no_tools_required", geminiClaude.ConvertClaudeRequestToGemini, "gemini-2.5-pro", buildClaudeReq("", `"tool_choice":{"type":"any"}`), []assertion{{"toolConfig", ""}}, "", nil, nil},
		{"claude->gemini_cli/no_tools_none", geminiCLIClaude.ConvertClaudeRequestToCLI, "gemini-2.5-pro", buildClaudeReq("", `"tool_choice":{"type":"none"}`), []assertion{{"request.toolConfig", ""}}, "", nil, nil},
		{"claude->antigravity/no_tools_named", antigravityClaude.ConvertClaudeRequestToAntigravity, "claude-sonnet-4-5", buildClaudeReq("", `"tool_choice":{"type":"tool","name":"tool_a"}`), []assertion{{"request.toolConfig", ""}}, "", nil, nil},
		{"chat->gemini/no_tools_required", geminiChat.ConvertOpenAIRequestToGemini, "gemini-2.5-pro", buildChatReq("", `"tool_choice":"required"`), []assertion{{"toolConfig", ""}}, "", nil, nil},
		{"chat->gemini_cli/no_tools_none", geminiCLIChat.ConvertOpenAIRequestToGeminiCLI, "gemini-2.5-pro", buildChatReq("", `"tool_choice":"none"`), []assertion{{"request.toolConfig", ""}}, "", nil, nil},
		{"chat->antigravity/no_tools_auto", antigravityChat.ConvertOpenAIRequestToAntigravity, "gemini-2.5-pro", buildChatReq("", `"tool_choice":"auto"`), []assertion{{"request.toolConfig", ""}}, "", nil, nil},
		{"responses->gemini/no_tools_required", geminiResponses.ConvertOpenAIResponsesRequestToGemini, "gemini-2.5-pro", buildResponsesReq("", `"tool_choice":"required"`), []assertion{{"toolConfig", ""}}, "", nil, nil},
		{"gemini->claude/no_tools_any", claudeGemini.ConvertGeminiRequestToClaude, "claude-sonnet-4-6", buildGeminiReq("", `"toolConfig":{"functionCallingConfig":{"mode":"ANY"}}`), []assertion{{"tool_choice", ""}}, "", nil, nil},
		{"gemini->chat/no_tools_any", openaiGemini.ConvertGeminiRequestToOpenAI, "gpt-5.4", buildGeminiReq("", `"toolConfig":{"functionCallingConfig":{"mode":"ANY"}}`), []assertion{{"tool_choice", ""}}, "", nil, nil},
		{"gemini->codex/empty_tools", codexGemini.ConvertGeminiRequestToCodex, "gpt-5.4", buildGeminiReq(`[]`, `"toolConfig":{"functionCallingConfig":{"mode":"ANY"}}`), []assertion{{"tool_choice", ""}}, "", nil, nil},

		// --- tool_choice: none / auto / any / required / named ---
		{"claude->chat/none", openaiClaude.ConvertClaudeRequestToOpenAI, "gpt-5.4", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"none"}`), []assertion{{"tool_choice", `"none"`}}, "tools.#.function.name", []string{"tool_a", "tool_b"}, nil},
		{"claude->chat/auto", openaiClaude.ConvertClaudeRequestToOpenAI, "gpt-5.4", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"auto"}`), []assertion{{"tool_choice", `"auto"`}}, "tools.#.function.name", []string{"tool_a", "tool_b"}, nil},
		{"claude->chat/any", openaiClaude.ConvertClaudeRequestToOpenAI, "gpt-5.4", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"any"}`), []assertion{{"tool_choice", `"required"`}}, "tools.#.function.name", []string{"tool_a", "tool_b"}, nil},
		{"claude->chat/named", openaiClaude.ConvertClaudeRequestToOpenAI, "gpt-5.4", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"tool","name":"tool_b"}`), []assertion{{"tool_choice", `{"type":"function","function":{"name":"tool_b"}}`}}, "", nil, nil},

		{"claude->codex/none", codexClaude.ConvertClaudeRequestToCodex, "gpt-5.4", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"none"}`), []assertion{{"tool_choice", `"none"`}, {"parallel_tool_calls", "true"}}, "", nil, nil},
		{"claude->codex/auto", codexClaude.ConvertClaudeRequestToCodex, "gpt-5.4", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"auto"}`), []assertion{{"tool_choice", `"auto"`}}, "", nil, nil},
		{"claude->codex/any", codexClaude.ConvertClaudeRequestToCodex, "gpt-5.4", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"any"}`), []assertion{{"tool_choice", `"required"`}}, "", nil, nil},
		{"claude->codex/named", codexClaude.ConvertClaudeRequestToCodex, "gpt-5.4", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"tool","name":"tool_b"}`), []assertion{{"tool_choice", `{"type":"function","name":"tool_b"}`}}, "", nil, nil},
		{"claude->codex/named_shortened", codexClaude.ConvertClaudeRequestToCodex, "gpt-5.4", buildClaudeReq(`[{"name":"`+longMCPToolName+`","input_schema":{"type":"object","properties":{}}}]`, `"tool_choice":{"type":"tool","name":"`+longMCPToolName+`"}`), []assertion{{"tool_choice", `{"type":"function","name":"mcp__execute_special_action"}`}}, "", nil, nil},

		{"chat->claude/none", claudeChat.ConvertOpenAIRequestToClaude, "claude-sonnet-4-6", buildChatReq(chatToolsTwo, `"tool_choice":"none"`), []assertion{{"tool_choice", `{"type":"none"}`}}, "", nil, nil},
		{"chat->claude/auto", claudeChat.ConvertOpenAIRequestToClaude, "claude-sonnet-4-6", buildChatReq(chatToolsTwo, `"tool_choice":"auto"`), []assertion{{"tool_choice", `{"type":"auto"}`}}, "", nil, nil},
		{"chat->claude/required", claudeChat.ConvertOpenAIRequestToClaude, "claude-sonnet-4-6", buildChatReq(chatToolsTwo, `"tool_choice":"required"`), []assertion{{"tool_choice", `{"type":"any"}`}}, "", nil, nil},
		{"chat->claude/named", claudeChat.ConvertOpenAIRequestToClaude, "claude-sonnet-4-6", buildChatReq(chatToolsTwo, `"tool_choice":{"type":"function","function":{"name":"tool_b"}}`), []assertion{{"tool_choice", `{"type":"tool","name":"tool_b"}`}}, "", nil, nil},

		{"responses->claude/none", claudeResponses.ConvertOpenAIResponsesRequestToClaude, "claude-sonnet-4-6", buildResponsesReq(responsesToolsTwo, `"tool_choice":"none"`), []assertion{{"tool_choice", `{"type":"none"}`}}, "", nil, nil},
		{"responses->claude/auto", claudeResponses.ConvertOpenAIResponsesRequestToClaude, "claude-sonnet-4-6", buildResponsesReq(responsesToolsTwo, `"tool_choice":"auto"`), []assertion{{"tool_choice", `{"type":"auto"}`}}, "", nil, nil},
		{"responses->claude/required", claudeResponses.ConvertOpenAIResponsesRequestToClaude, "claude-sonnet-4-6", buildResponsesReq(responsesToolsTwo, `"tool_choice":"required"`), []assertion{{"tool_choice", `{"type":"any"}`}}, "", nil, nil},
		{"responses->claude/named", claudeResponses.ConvertOpenAIResponsesRequestToClaude, "claude-sonnet-4-6", buildResponsesReq(responsesToolsTwo, `"tool_choice":{"type":"function","name":"tool_b"}`), []assertion{{"tool_choice", `{"type":"tool","name":"tool_b"}`}}, "", nil, nil},

		{"responses->chat/none", openaiResponses.ConvertOpenAIResponsesRequestToOpenAIChatCompletions, "gpt-5.4", buildResponsesReq(responsesToolsTwo, `"tool_choice":"none"`), []assertion{{"tool_choice", `"none"`}}, "", nil, nil},
		{"responses->chat/auto", openaiResponses.ConvertOpenAIResponsesRequestToOpenAIChatCompletions, "gpt-5.4", buildResponsesReq(responsesToolsTwo, `"tool_choice":"auto"`), []assertion{{"tool_choice", `"auto"`}}, "", nil, nil},
		{"responses->chat/required", openaiResponses.ConvertOpenAIResponsesRequestToOpenAIChatCompletions, "gpt-5.4", buildResponsesReq(responsesToolsTwo, `"tool_choice":"required"`), []assertion{{"tool_choice", `"required"`}}, "", nil, nil},
		{"responses->chat/named", openaiResponses.ConvertOpenAIResponsesRequestToOpenAIChatCompletions, "gpt-5.4", buildResponsesReq(responsesToolsTwo, `"tool_choice":{"type":"function","name":"tool_b"}`), []assertion{{"tool_choice", `{"type":"function","function":{"name":"tool_b"}}`}}, "", nil, nil},

		{"chat->codex/none", codexChat.ConvertOpenAIRequestToCodex, "gpt-5.4", buildChatReq(chatToolsTwo, `"tool_choice":"none"`), []assertion{{"tool_choice", `"none"`}}, "", nil, nil},
		{"chat->codex/auto", codexChat.ConvertOpenAIRequestToCodex, "gpt-5.4", buildChatReq(chatToolsTwo, `"tool_choice":"auto"`), []assertion{{"tool_choice", `"auto"`}}, "", nil, nil},
		{"chat->codex/required", codexChat.ConvertOpenAIRequestToCodex, "gpt-5.4", buildChatReq(chatToolsTwo, `"tool_choice":"required"`), []assertion{{"tool_choice", `"required"`}}, "", nil, nil},
		{"chat->codex/named", codexChat.ConvertOpenAIRequestToCodex, "gpt-5.4", buildChatReq(chatToolsTwo, `"tool_choice":{"type":"function","function":{"name":"tool_b"}}`), []assertion{{"tool_choice", `{"type":"function","name":"tool_b"}`}}, "", nil, nil},

		{"responses->codex/none", codexResponses.ConvertOpenAIResponsesRequestToCodex, "gpt-5.4", buildResponsesReq(responsesToolsTwo, `"tool_choice":"none"`), []assertion{{"tool_choice", `"none"`}}, "", nil, nil},
		{"responses->codex/auto", codexResponses.ConvertOpenAIResponsesRequestToCodex, "gpt-5.4", buildResponsesReq(responsesToolsTwo, `"tool_choice":"auto"`), []assertion{{"tool_choice", `"auto"`}}, "", nil, nil},
		{"responses->codex/required", codexResponses.ConvertOpenAIResponsesRequestToCodex, "gpt-5.4", buildResponsesReq(responsesToolsTwo, `"tool_choice":"required"`), []assertion{{"tool_choice", `"required"`}}, "", nil, nil},
		{"responses->codex/named", codexResponses.ConvertOpenAIResponsesRequestToCodex, "gpt-5.4", buildResponsesReq(responsesToolsTwo, `"tool_choice":{"type":"function","name":"tool_b"}`), []assertion{{"tool_choice", `{"type":"function","name":"tool_b"}`}}, "", nil, nil},
		{"responses->codex/strict", codexResponses.ConvertOpenAIResponsesRequestToCodex, "gpt-5.4", buildResponsesReq(responsesToolsStrict, ""), []assertion{{"tools.0.strict", "true"}, {"tools.1.strict", "false"}}, "", nil, nil},
		{"responses->codex/allowed_required", codexResponses.ConvertOpenAIResponsesRequestToCodex, "gpt-5.4", buildResponsesReq(responsesToolsTwo, `"tool_choice":{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"tool_a"}]}`), []assertion{{"tool_choice", `{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"tool_a"}]}`}}, "", nil, nil},
		{"responses->codex/lite_missing_tools_auto", codexResponses.ConvertOpenAIResponsesRequestToCodex, "gpt-5.4", []byte(`{"model":"gpt-5.4","input":` + responsesLiteInput + `,"tool_choice":"auto"}`), []assertion{{"tool_choice", `"auto"`}}, "", nil, nil},
		{"responses->codex/lite_missing_tools_none", codexResponses.ConvertOpenAIResponsesRequestToCodex, "gpt-5.4", []byte(`{"model":"gpt-5.4","input":` + responsesLiteInput + `,"tool_choice":"none"}`), []assertion{{"tool_choice", `"none"`}}, "", nil, nil},
		{"responses->codex/lite_missing_tools_required", codexResponses.ConvertOpenAIResponsesRequestToCodex, "gpt-5.4", []byte(`{"model":"gpt-5.4","input":` + responsesLiteInput + `,"tool_choice":"required"}`), []assertion{{"tool_choice", `"required"`}}, "", nil, nil},
		{"responses->codex/lite_missing_tools_named", codexResponses.ConvertOpenAIResponsesRequestToCodex, "gpt-5.4", []byte(`{"model":"gpt-5.4","input":` + responsesLiteInput + `,"tool_choice":{"type":"function","name":"tool_a"}}`), []assertion{{"tool_choice", `{"type":"function","name":"tool_a"}`}}, "", nil, nil},
		{"responses->codex/lite_empty_tools_auto", codexResponses.ConvertOpenAIResponsesRequestToCodex, "gpt-5.4", []byte(`{"model":"gpt-5.4","tools":[],"input":` + responsesLiteInput + `,"tool_choice":"auto"}`), []assertion{{"tool_choice", `"auto"`}}, "", nil, nil},
		{"responses->codex/lite_empty_tools_none", codexResponses.ConvertOpenAIResponsesRequestToCodex, "gpt-5.4", []byte(`{"model":"gpt-5.4","tools":[],"input":` + responsesLiteInput + `,"tool_choice":"none"}`), []assertion{{"tool_choice", `"none"`}}, "", nil, nil},
		{"responses->codex/lite_empty_tools_required", codexResponses.ConvertOpenAIResponsesRequestToCodex, "gpt-5.4", []byte(`{"model":"gpt-5.4","tools":[],"input":` + responsesLiteInput + `,"tool_choice":"required"}`), []assertion{{"tool_choice", `"required"`}}, "", nil, nil},
		{"responses->codex/lite_empty_tools_named", codexResponses.ConvertOpenAIResponsesRequestToCodex, "gpt-5.4", []byte(`{"model":"gpt-5.4","tools":[],"input":` + responsesLiteInput + `,"tool_choice":{"type":"function","name":"tool_a"}}`), []assertion{{"tool_choice", `{"type":"function","name":"tool_a"}`}}, "", nil, nil},
		{"responses->codex/lite_empty_additional_omits_choice", codexResponses.ConvertOpenAIResponsesRequestToCodex, "gpt-5.4", []byte(`{"model":"gpt-5.4","tools":[],"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]},{"type":"additional_tools","tools":[]}],"tool_choice":"required"}`), []assertion{{"tool_choice", ""}}, "", nil, nil},

		// --- Built-in web_search forced selection ---
		{"claude->codex/web_search_only", codexClaude.ConvertClaudeRequestToCodex, "gpt-5.4", buildClaudeReq(claudeWebSearchOnly, `"tool_choice":{"type":"tool","name":"web_search"}`), []assertion{{"tool_choice", `{"type":"web_search"}`}}, "", nil, nil},
		{"claude->codex/web_search_plus_tool", codexClaude.ConvertClaudeRequestToCodex, "gpt-5.4", buildClaudeReq(claudeWebSearchPlusTool, `"tool_choice":{"type":"tool","name":"web_search"}`), []assertion{{"tool_choice", `{"type":"web_search"}`}}, "", nil, nil},
		{"claude->gemini/web_search_only", geminiClaude.ConvertClaudeRequestToGemini, "gemini-2.5-pro", buildClaudeReq(claudeWebSearchOnly, `"tool_choice":{"type":"tool","name":"web_search"}`), []assertion{{"tools", ""}, {"toolConfig", ""}}, "", nil, nil},
		{"claude->gemini/web_search_plus_tool", geminiClaude.ConvertClaudeRequestToGemini, "gemini-2.5-pro", buildClaudeReq(claudeWebSearchPlusTool, `"tool_choice":{"type":"tool","name":"web_search"}`), []assertion{{"toolConfig", ""}}, "tools.0.functionDeclarations.#.name", []string{"tool_a"}, nil},
		{"claude->gemini_cli/web_search_only", geminiCLIClaude.ConvertClaudeRequestToCLI, "gemini-2.5-pro", buildClaudeReq(claudeWebSearchOnly, `"tool_choice":{"type":"tool","name":"web_search"}`), []assertion{{"request.tools", ""}, {"request.toolConfig", ""}}, "", nil, nil},
		{"claude->gemini_cli/web_search_plus_tool", geminiCLIClaude.ConvertClaudeRequestToCLI, "gemini-2.5-pro", buildClaudeReq(claudeWebSearchPlusTool, `"tool_choice":{"type":"tool","name":"web_search"}`), []assertion{{"request.toolConfig", ""}}, "request.tools.0.functionDeclarations.#.name", []string{"tool_a"}, nil},
		{"claude->antigravity/web_search_only", antigravityClaude.ConvertClaudeRequestToAntigravity, "claude-sonnet-4-5", buildClaudeReq(claudeWebSearchOnly, `"tool_choice":{"type":"tool","name":"web_search"}`), []assertion{{"request.tools", ""}, {"request.toolConfig", ""}}, "", nil, nil},
		{"claude->antigravity/web_search_plus_tool", antigravityClaude.ConvertClaudeRequestToAntigravity, "claude-sonnet-4-5", buildClaudeReq(claudeWebSearchPlusTool, `"tool_choice":{"type":"tool","name":"web_search"}`), []assertion{{"request.toolConfig", ""}}, "request.tools.0.functionDeclarations.#.name", []string{"tool_a"}, nil},

		// --- Gemini family toolConfig targets ---
		{"claude->gemini/none", geminiClaude.ConvertClaudeRequestToGemini, "gemini-2.5-pro", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"none"}`), []assertion{{"toolConfig.functionCallingConfig", `{"mode":"NONE"}`}}, "", nil, nil},
		{"claude->gemini/auto", geminiClaude.ConvertClaudeRequestToGemini, "gemini-2.5-pro", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"auto"}`), []assertion{{"toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, nil},
		{"claude->gemini/any", geminiClaude.ConvertClaudeRequestToGemini, "gemini-2.5-pro", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"any"}`), []assertion{{"toolConfig.functionCallingConfig", `{"mode":"ANY"}`}}, "", nil, nil},
		{"claude->gemini/named", geminiClaude.ConvertClaudeRequestToGemini, "gemini-2.5-pro", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"tool","name":"tool_b"}`), []assertion{{"toolConfig.functionCallingConfig", `{"mode":"ANY","allowedFunctionNames":["tool_b"]}`}}, "", nil, nil},

		{"claude->gemini_cli/none", geminiCLIClaude.ConvertClaudeRequestToCLI, "gemini-2.5-pro", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"none"}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"NONE"}`}}, "", nil, nil},
		{"claude->gemini_cli/auto", geminiCLIClaude.ConvertClaudeRequestToCLI, "gemini-2.5-pro", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"auto"}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, nil},
		{"claude->gemini_cli/any", geminiCLIClaude.ConvertClaudeRequestToCLI, "gemini-2.5-pro", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"any"}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY"}`}}, "", nil, nil},
		{"claude->gemini_cli/named", geminiCLIClaude.ConvertClaudeRequestToCLI, "gemini-2.5-pro", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"tool","name":"tool_a"}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY","allowedFunctionNames":["tool_a"]}`}}, "", nil, nil},

		{"claude->antigravity/none", antigravityClaude.ConvertClaudeRequestToAntigravity, "claude-sonnet-4-5", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"none"}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"NONE"}`}}, "", nil, nil},
		{"claude->antigravity/auto", antigravityClaude.ConvertClaudeRequestToAntigravity, "claude-sonnet-4-5", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"auto"}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, nil},
		{"claude->antigravity/any", antigravityClaude.ConvertClaudeRequestToAntigravity, "gemini-2.5-pro", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"any"}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY"}`}}, "", nil, nil},
		{"claude->antigravity/named", antigravityClaude.ConvertClaudeRequestToAntigravity, "claude-sonnet-4-5", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"tool","name":"tool_b"}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY","allowedFunctionNames":["tool_b"]}`}}, "", nil, nil},

		{"chat->gemini/none", geminiChat.ConvertOpenAIRequestToGemini, "gemini-2.5-pro", buildChatReq(chatToolsTwo, `"tool_choice":"none"`), []assertion{{"toolConfig.functionCallingConfig", `{"mode":"NONE"}`}}, "", nil, nil},
		{"chat->gemini/auto", geminiChat.ConvertOpenAIRequestToGemini, "gemini-2.5-pro", buildChatReq(chatToolsTwo, `"tool_choice":"auto"`), []assertion{{"toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, nil},
		{"chat->gemini/required", geminiChat.ConvertOpenAIRequestToGemini, "gemini-2.5-pro", buildChatReq(chatToolsTwo, `"tool_choice":"required"`), []assertion{{"toolConfig.functionCallingConfig", `{"mode":"ANY"}`}}, "", nil, nil},
		{"chat->gemini/named", geminiChat.ConvertOpenAIRequestToGemini, "gemini-2.5-pro", buildChatReq(chatToolsTwo, `"tool_choice":{"type":"function","function":{"name":"tool_b"}}`), []assertion{{"toolConfig.functionCallingConfig", `{"mode":"ANY","allowedFunctionNames":["tool_b"]}`}}, "", nil, nil},

		{"chat->gemini_cli/none", geminiCLIChat.ConvertOpenAIRequestToGeminiCLI, "gemini-2.5-pro", buildChatReq(chatToolsTwo, `"tool_choice":"none"`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"NONE"}`}}, "", nil, nil},
		{"chat->gemini_cli/auto", geminiCLIChat.ConvertOpenAIRequestToGeminiCLI, "gemini-2.5-pro", buildChatReq(chatToolsTwo, `"tool_choice":"auto"`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, nil},
		{"chat->gemini_cli/required", geminiCLIChat.ConvertOpenAIRequestToGeminiCLI, "gemini-2.5-pro", buildChatReq(chatToolsTwo, `"tool_choice":"required"`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY"}`}}, "", nil, nil},
		{"chat->gemini_cli/named", geminiCLIChat.ConvertOpenAIRequestToGeminiCLI, "gemini-2.5-pro", buildChatReq(chatToolsTwo, `"tool_choice":{"type":"function","function":{"name":"tool_a"}}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY","allowedFunctionNames":["tool_a"]}`}}, "", nil, nil},

		{"chat->antigravity/none", antigravityChat.ConvertOpenAIRequestToAntigravity, "gemini-2.5-pro", buildChatReq(chatToolsTwo, `"tool_choice":"none"`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"NONE"}`}}, "", nil, nil},
		{"chat->antigravity/auto", antigravityChat.ConvertOpenAIRequestToAntigravity, "gemini-2.5-pro", buildChatReq(chatToolsTwo, `"tool_choice":"auto"`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, nil},
		{"chat->antigravity/required", antigravityChat.ConvertOpenAIRequestToAntigravity, "gemini-2.5-pro", buildChatReq(chatToolsTwo, `"tool_choice":"required"`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY"}`}}, "", nil, nil},
		{"chat->antigravity/named", antigravityChat.ConvertOpenAIRequestToAntigravity, "claude-sonnet-4-5", buildChatReq(chatToolsTwo, `"tool_choice":{"type":"function","function":{"name":"tool_a"}}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY","allowedFunctionNames":["tool_a"]}`}}, "", nil, nil},

		{"responses->gemini/none", geminiResponses.ConvertOpenAIResponsesRequestToGemini, "gemini-2.5-pro", buildResponsesReq(responsesToolsTwo, `"tool_choice":"none"`), []assertion{{"toolConfig.functionCallingConfig", `{"mode":"NONE"}`}}, "", nil, nil},
		{"responses->gemini/auto", geminiResponses.ConvertOpenAIResponsesRequestToGemini, "gemini-2.5-pro", buildResponsesReq(responsesToolsTwo, `"tool_choice":"auto"`), []assertion{{"toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, nil},
		{"responses->gemini/required", geminiResponses.ConvertOpenAIResponsesRequestToGemini, "gemini-2.5-pro", buildResponsesReq(responsesToolsTwo, `"tool_choice":"required"`), []assertion{{"toolConfig.functionCallingConfig", `{"mode":"ANY"}`}}, "", nil, nil},
		{"responses->gemini/named", geminiResponses.ConvertOpenAIResponsesRequestToGemini, "gemini-2.5-pro", buildResponsesReq(responsesToolsTwo, `"tool_choice":{"type":"function","name":"tool_b"}`), []assertion{{"toolConfig.functionCallingConfig", `{"mode":"ANY","allowedFunctionNames":["tool_b"]}`}}, "", nil, nil},
		{"responses->gemini_cli/no_tools_required", geminiCLIResponses.ConvertOpenAIResponsesRequestToGeminiCLI, "gemini-2.5-pro", buildResponsesReq("", `"tool_choice":"required"`), []assertion{{"request.toolConfig", ""}}, "", nil, nil},
		{"responses->gemini_cli/none", geminiCLIResponses.ConvertOpenAIResponsesRequestToGeminiCLI, "gemini-2.5-pro", buildResponsesReq(responsesToolsTwo, `"tool_choice":"none"`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"NONE"}`}}, "", nil, nil},
		{"responses->gemini_cli/auto", geminiCLIResponses.ConvertOpenAIResponsesRequestToGeminiCLI, "gemini-2.5-pro", buildResponsesReq(responsesToolsTwo, `"tool_choice":"auto"`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, nil},
		{"responses->gemini_cli/required", geminiCLIResponses.ConvertOpenAIResponsesRequestToGeminiCLI, "gemini-2.5-pro", buildResponsesReq(responsesToolsTwo, `"tool_choice":"required"`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY"}`}}, "", nil, nil},
		{"responses->gemini_cli/named", geminiCLIResponses.ConvertOpenAIResponsesRequestToGeminiCLI, "gemini-2.5-pro", buildResponsesReq(responsesToolsTwo, `"tool_choice":{"type":"function","name":"tool_b"}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY","allowedFunctionNames":["tool_b"]}`}}, "", nil, nil},
		{"responses->gemini_cli/allowed_required", geminiCLIResponses.ConvertOpenAIResponsesRequestToGeminiCLI, "gemini-2.5-pro", buildResponsesReq(responsesToolsTwo, `"tool_choice":{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"tool_b"}]}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY"}`}}, "request.tools.0.functionDeclarations.#.name", []string{"tool_b"}, nil},
		{"responses->gemini_cli/parallel_dropped", geminiCLIResponses.ConvertOpenAIResponsesRequestToGeminiCLI, "gemini-2.5-pro", buildResponsesReq(responsesToolsTwo, `"parallel_tool_calls":false,"tool_choice":"auto"`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, []string{"parallel_tool_calls", "request.parallel_tool_calls"}},
		{"responses->gemini_cli/strict_not_mapped", geminiCLIResponses.ConvertOpenAIResponsesRequestToGeminiCLI, "gemini-2.5-pro", buildResponsesReq(responsesToolsStrict, ""), []assertion{{"request.tools.0.functionDeclarations.0.strict", ""}, {"request.toolConfig", ""}}, "", nil, nil},
		{"responses->antigravity/no_tools_required", antigravityResponses.ConvertOpenAIResponsesRequestToAntigravity, "claude-sonnet-4-5", buildResponsesReq("", `"tool_choice":"required"`), []assertion{{"request.toolConfig", ""}}, "", nil, nil},
		{"responses->antigravity/none", antigravityResponses.ConvertOpenAIResponsesRequestToAntigravity, "claude-sonnet-4-5", buildResponsesReq(responsesToolsTwo, `"tool_choice":"none"`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"NONE"}`}}, "", nil, nil},
		{"responses->antigravity/auto", antigravityResponses.ConvertOpenAIResponsesRequestToAntigravity, "claude-sonnet-4-5", buildResponsesReq(responsesToolsTwo, `"tool_choice":"auto"`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, nil},
		{"responses->antigravity/required", antigravityResponses.ConvertOpenAIResponsesRequestToAntigravity, "claude-sonnet-4-5", buildResponsesReq(responsesToolsTwo, `"tool_choice":"required"`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY"}`}}, "", nil, nil},
		{"responses->antigravity/named", antigravityResponses.ConvertOpenAIResponsesRequestToAntigravity, "claude-sonnet-4-5", buildResponsesReq(responsesToolsTwo, `"tool_choice":{"type":"function","name":"tool_b"}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY","allowedFunctionNames":["tool_b"]}`}}, "", nil, nil},
		{"responses->antigravity/allowed_required", antigravityResponses.ConvertOpenAIResponsesRequestToAntigravity, "claude-sonnet-4-5", buildResponsesReq(responsesToolsTwo, `"tool_choice":{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"tool_b"}]}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY"}`}}, "request.tools.0.functionDeclarations.#.name", []string{"tool_b"}, nil},
		{"responses->antigravity/parallel_dropped", antigravityResponses.ConvertOpenAIResponsesRequestToAntigravity, "claude-sonnet-4-5", buildResponsesReq(responsesToolsTwo, `"parallel_tool_calls":false,"tool_choice":"auto"`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, []string{"parallel_tool_calls", "request.parallel_tool_calls"}},
		{"responses->antigravity/strict_not_mapped", antigravityResponses.ConvertOpenAIResponsesRequestToAntigravity, "claude-sonnet-4-5", buildResponsesReq(responsesToolsStrict, ""), []assertion{{"request.tools.0.functionDeclarations.0.strict", ""}, {"request.toolConfig", ""}}, "", nil, nil},

		{"gemini->gemini_cli/none", geminiCLIGemini.ConvertGeminiRequestToGeminiCLI, "gemini-2.5-pro", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"NONE"}}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"NONE"}`}}, "", nil, nil},
		{"gemini->gemini_cli/auto", geminiCLIGemini.ConvertGeminiRequestToGeminiCLI, "gemini-2.5-pro", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"AUTO"}}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, nil},
		{"gemini->gemini_cli/any", geminiCLIGemini.ConvertGeminiRequestToGeminiCLI, "gemini-2.5-pro", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"ANY"}}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY"}`}}, "", nil, nil},
		{"gemini->gemini_cli/named", geminiCLIGemini.ConvertGeminiRequestToGeminiCLI, "gemini-2.5-pro", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["tool_b"]}}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY","allowedFunctionNames":["tool_b"]}`}}, "", nil, nil},
		{"gemini->gemini_cli/subset", geminiCLIGemini.ConvertGeminiRequestToGeminiCLI, "gemini-2.5-pro", buildGeminiReq(geminiToolsThree, `"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["tool_a","tool_c"]}}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY","allowedFunctionNames":["tool_a","tool_c"]}`}}, "", nil, nil},
		{"gemini->antigravity/none", antigravityGemini.ConvertGeminiRequestToAntigravity, "claude-sonnet-4-5", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"NONE"}}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"NONE"}`}}, "", nil, nil},
		{"gemini->antigravity/auto", antigravityGemini.ConvertGeminiRequestToAntigravity, "gemini-2.5-pro", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"AUTO"}}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, nil},
		{"gemini->antigravity/any", antigravityGemini.ConvertGeminiRequestToAntigravity, "gemini-2.5-pro", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"ANY"}}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY"}`}}, "", nil, nil},
		{"gemini->antigravity/named", antigravityGemini.ConvertGeminiRequestToAntigravity, "claude-sonnet-4-5", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["tool_b"]}}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY","allowedFunctionNames":["tool_b"]}`}}, "", nil, nil},
		{"gemini->antigravity/subset", antigravityGemini.ConvertGeminiRequestToAntigravity, "gemini-2.5-pro", buildGeminiReq(geminiToolsThree, `"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["tool_a","tool_c"]}}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY","allowedFunctionNames":["tool_a","tool_c"]}`}}, "", nil, nil},

		// --- Gemini source (camelCase and snake_case) ---
		{"gemini->claude/camel_none", claudeGemini.ConvertGeminiRequestToClaude, "claude-sonnet-4-6", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"NONE"}}`), []assertion{{"tool_choice", `{"type":"none"}`}}, "", nil, nil},
		{"gemini->claude/camel_auto", claudeGemini.ConvertGeminiRequestToClaude, "claude-sonnet-4-6", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"AUTO"}}`), []assertion{{"tool_choice", `{"type":"auto"}`}}, "", nil, nil},
		{"gemini->claude/camel_any", claudeGemini.ConvertGeminiRequestToClaude, "claude-sonnet-4-6", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"ANY"}}`), []assertion{{"tool_choice", `{"type":"any"}`}}, "", nil, nil},
		{"gemini->claude/camel_named", claudeGemini.ConvertGeminiRequestToClaude, "claude-sonnet-4-6", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["tool_b"]}}`), []assertion{{"tool_choice", `{"type":"tool","name":"tool_b"}`}}, "", nil, nil},
		{"gemini->claude/camel_subset", claudeGemini.ConvertGeminiRequestToClaude, "claude-sonnet-4-6", buildGeminiReq(geminiToolsThree, `"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["tool_a","tool_c"]}}`), []assertion{{"tool_choice", `{"type":"any"}`}}, "tools.#.name", []string{"tool_a", "tool_c"}, nil},
		{"gemini->claude/snake_named", claudeGemini.ConvertGeminiRequestToClaude, "claude-sonnet-4-6", buildGeminiReq(geminiToolsTwo, `"tool_config":{"function_calling_config":{"mode":"ANY","allowed_function_names":["tool_a"]}}`), []assertion{{"tool_choice", `{"type":"tool","name":"tool_a"}`}}, "", nil, nil},
		{"gemini->chat/camel_none", openaiGemini.ConvertGeminiRequestToOpenAI, "gpt-5.4", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"NONE"}}`), []assertion{{"tool_choice", `"none"`}}, "", nil, nil},
		{"gemini->chat/camel_auto", openaiGemini.ConvertGeminiRequestToOpenAI, "gpt-5.4", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"AUTO"}}`), []assertion{{"tool_choice", `"auto"`}}, "", nil, nil},
		{"gemini->chat/camel_any", openaiGemini.ConvertGeminiRequestToOpenAI, "gpt-5.4", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"ANY"}}`), []assertion{{"tool_choice", `"required"`}}, "", nil, nil},
		{"gemini->chat/camel_named", openaiGemini.ConvertGeminiRequestToOpenAI, "gpt-5.4", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["tool_b"]}}`), []assertion{{"tool_choice", `{"type":"function","function":{"name":"tool_b"}}`}}, "", nil, nil},
		{"gemini->chat/camel_subset", openaiGemini.ConvertGeminiRequestToOpenAI, "gpt-5.4", buildGeminiReq(geminiToolsThree, `"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["tool_a","tool_c"]}}`), []assertion{{"tool_choice", `"required"`}}, "tools.#.function.name", []string{"tool_a", "tool_c"}, nil},
		{"gemini->chat/snake_none", openaiGemini.ConvertGeminiRequestToOpenAI, "gpt-5.4", buildGeminiReq(geminiToolsTwo, `"tool_config":{"function_calling_config":{"mode":"NONE"}}`), []assertion{{"tool_choice", `"none"`}}, "", nil, nil},
		{"gemini->codex/camel_none", codexGemini.ConvertGeminiRequestToCodex, "gpt-5.4", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"NONE"}}`), []assertion{{"tool_choice", `"none"`}}, "", nil, nil},
		{"gemini->codex/camel_auto", codexGemini.ConvertGeminiRequestToCodex, "gpt-5.4", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"AUTO"}}`), []assertion{{"tool_choice", `"auto"`}}, "", nil, nil},
		{"gemini->codex/camel_any", codexGemini.ConvertGeminiRequestToCodex, "gpt-5.4", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"ANY"}}`), []assertion{{"tool_choice", `"required"`}}, "", nil, nil},
		{"gemini->codex/camel_named", codexGemini.ConvertGeminiRequestToCodex, "gpt-5.4", buildGeminiReq(geminiToolsTwo, `"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["tool_b"]}}`), []assertion{{"tool_choice", `{"type":"function","name":"tool_b"}`}}, "", nil, nil},
		{"gemini->codex/camel_subset", codexGemini.ConvertGeminiRequestToCodex, "gpt-5.4", buildGeminiReq(geminiToolsThree, `"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["tool_a","tool_c"]}}`), []assertion{{"tool_choice", `{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"tool_a"},{"type":"function","name":"tool_c"}]}`}}, "tools.#.name", []string{"tool_a", "tool_c"}, nil},

		// --- Parallel tool control ---
		{"claude->chat/parallel_false_with_named", openaiClaude.ConvertClaudeRequestToOpenAI, "gpt-5.4", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"tool","name":"tool_a","disable_parallel_tool_use":true}`), []assertion{{"tool_choice", `{"type":"function","function":{"name":"tool_a"}}`}, {"parallel_tool_calls", "false"}}, "", nil, nil},
		{"claude->chat/parallel_false_only", openaiClaude.ConvertClaudeRequestToOpenAI, "gpt-5.4", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"disable_parallel_tool_use":true}`), []assertion{{"tool_choice", ""}, {"parallel_tool_calls", "false"}}, "", nil, nil},
		{"claude->codex/parallel_false_with_any", codexClaude.ConvertClaudeRequestToCodex, "gpt-5.4", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"any","disable_parallel_tool_use":true}`), []assertion{{"tool_choice", `"required"`}, {"parallel_tool_calls", "false"}}, "", nil, nil},
		{"chat->claude/parallel_false_only", claudeChat.ConvertOpenAIRequestToClaude, "claude-sonnet-4-6", buildChatReq(chatToolsTwo, `"parallel_tool_calls":false`), []assertion{{"tool_choice", `{"type":"auto","disable_parallel_tool_use":true}`}}, "", nil, nil},
		{"chat->claude/parallel_false_with_named", claudeChat.ConvertOpenAIRequestToClaude, "claude-sonnet-4-6", buildChatReq(chatToolsTwo, `"parallel_tool_calls":false,"tool_choice":{"type":"function","function":{"name":"tool_a"}}`), []assertion{{"tool_choice", `{"type":"tool","name":"tool_a","disable_parallel_tool_use":true}`}}, "", nil, nil},
		{"chat->claude/parallel_false_with_none", claudeChat.ConvertOpenAIRequestToClaude, "claude-sonnet-4-6", buildChatReq(chatToolsTwo, `"parallel_tool_calls":false,"tool_choice":"none"`), []assertion{{"tool_choice", `{"type":"none"}`}}, "", nil, nil},
		{"responses->claude/parallel_false_with_named", claudeResponses.ConvertOpenAIResponsesRequestToClaude, "claude-sonnet-4-6", buildResponsesReq(responsesToolsTwo, `"parallel_tool_calls":false,"tool_choice":{"type":"function","name":"tool_a"}`), []assertion{{"tool_choice", `{"type":"tool","name":"tool_a","disable_parallel_tool_use":true}`}}, "", nil, nil},
		{"responses->claude/parallel_false_only", claudeResponses.ConvertOpenAIResponsesRequestToClaude, "claude-sonnet-4-6", buildResponsesReq(responsesToolsTwo, `"parallel_tool_calls":false`), []assertion{{"tool_choice", `{"type":"auto","disable_parallel_tool_use":true}`}}, "", nil, nil},
		{"responses->chat/parallel_false", openaiResponses.ConvertOpenAIResponsesRequestToOpenAIChatCompletions, "gpt-5.4", buildResponsesReq(responsesToolsTwo, `"parallel_tool_calls":false,"tool_choice":"auto"`), []assertion{{"parallel_tool_calls", "false"}, {"tool_choice", `"auto"`}}, "", nil, nil},
		{"chat->codex/parallel_false", codexChat.ConvertOpenAIRequestToCodex, "gpt-5.4", buildChatReq(chatToolsTwo, `"parallel_tool_calls":false,"tool_choice":"auto"`), []assertion{{"parallel_tool_calls", "false"}, {"tool_choice", `"auto"`}}, "", nil, nil},
		{"responses->codex/parallel_false", codexResponses.ConvertOpenAIResponsesRequestToCodex, "gpt-5.4", buildResponsesReq(responsesToolsTwo, `"parallel_tool_calls":false`), []assertion{{"parallel_tool_calls", "false"}}, "", nil, nil},
		{"claude->gemini/parallel_dropped", geminiClaude.ConvertClaudeRequestToGemini, "gemini-2.5-pro", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"auto","disable_parallel_tool_use":true}`), []assertion{{"toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, []string{"disable_parallel_tool_use", "parallel_tool_calls"}},
		{"claude->gemini_cli/parallel_dropped", geminiCLIClaude.ConvertClaudeRequestToCLI, "gemini-2.5-pro", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"auto","disable_parallel_tool_use":true}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, []string{"disable_parallel_tool_use", "parallel_tool_calls", "request.parallel_tool_calls"}},
		{"claude->antigravity/parallel_dropped", antigravityClaude.ConvertClaudeRequestToAntigravity, "claude-sonnet-4-5", buildClaudeReq(claudeToolsTwo, `"tool_choice":{"type":"auto","disable_parallel_tool_use":true}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, []string{"disable_parallel_tool_use", "parallel_tool_calls", "request.parallel_tool_calls"}},
		{"chat->gemini/parallel_dropped", geminiChat.ConvertOpenAIRequestToGemini, "gemini-2.5-pro", buildChatReq(chatToolsTwo, `"parallel_tool_calls":false,"tool_choice":"auto"`), []assertion{{"toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, []string{"parallel_tool_calls", "disable_parallel_tool_use"}},
		{"chat->gemini_cli/parallel_dropped", geminiCLIChat.ConvertOpenAIRequestToGeminiCLI, "gemini-2.5-pro", buildChatReq(chatToolsTwo, `"parallel_tool_calls":false,"tool_choice":"auto"`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, []string{"parallel_tool_calls", "request.parallel_tool_calls", "disable_parallel_tool_use"}},
		{"chat->antigravity/parallel_dropped", antigravityChat.ConvertOpenAIRequestToAntigravity, "gemini-2.5-pro", buildChatReq(chatToolsTwo, `"parallel_tool_calls":false,"tool_choice":"auto"`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, []string{"parallel_tool_calls", "request.parallel_tool_calls", "disable_parallel_tool_use"}},
		{"responses->gemini/parallel_dropped", geminiResponses.ConvertOpenAIResponsesRequestToGemini, "gemini-2.5-pro", buildResponsesReq(responsesToolsTwo, `"parallel_tool_calls":false,"tool_choice":"auto"`), []assertion{{"toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "", nil, []string{"parallel_tool_calls", "disable_parallel_tool_use"}},

		// --- strict ---
		{"claude->chat/strict", openaiClaude.ConvertClaudeRequestToOpenAI, "gpt-5.4", buildClaudeReq(claudeToolsStrict, ""), []assertion{{"tools.0.function.strict", "true"}, {"tools.1.function.strict", "false"}}, "", nil, nil},
		{"chat->claude/strict", claudeChat.ConvertOpenAIRequestToClaude, "claude-sonnet-4-6", buildChatReq(chatToolsStrict, ""), []assertion{{"tools.0.strict", "true"}, {"tools.1.strict", "false"}}, "", nil, nil},
		{"responses->claude/strict", claudeResponses.ConvertOpenAIResponsesRequestToClaude, "claude-sonnet-4-6", buildResponsesReq(responsesToolsStrict, ""), []assertion{{"tools.0.strict", "true"}, {"tools.1.strict", "false"}}, "", nil, nil},
		{"responses->chat/strict", openaiResponses.ConvertOpenAIResponsesRequestToOpenAIChatCompletions, "gpt-5.4", buildResponsesReq(responsesToolsStrict, ""), []assertion{{"tools.0.function.strict", "true"}, {"tools.1.function.strict", "false"}}, "", nil, nil},
		{"chat->codex/strict_preserved", codexChat.ConvertOpenAIRequestToCodex, "gpt-5.4", buildChatReq(chatToolsStrict, ""), []assertion{{"tools.0.strict", "true"}, {"tools.1.strict", "false"}}, "", nil, nil},
		{"claude->codex/strict_kept_false", codexClaude.ConvertClaudeRequestToCodex, "gpt-5.4", buildClaudeReq(claudeToolsStrict, ""), []assertion{{"tools.0.strict", "false"}, {"tools.1.strict", "false"}}, "", nil, nil},
		{"claude->gemini/strict_not_mapped", geminiClaude.ConvertClaudeRequestToGemini, "gemini-2.5-pro", buildClaudeReq(claudeToolsStrict, ""), []assertion{{"tools.0.functionDeclarations.0.strict", ""}, {"toolConfig", ""}}, "", nil, nil},
		{"claude->gemini_cli/strict_not_mapped", geminiCLIClaude.ConvertClaudeRequestToCLI, "gemini-2.5-pro", buildClaudeReq(claudeToolsStrict, ""), []assertion{{"request.tools.0.functionDeclarations.0.strict", ""}, {"request.toolConfig", ""}}, "", nil, nil},
		{"claude->antigravity/strict_not_mapped", antigravityClaude.ConvertClaudeRequestToAntigravity, "claude-sonnet-4-5", buildClaudeReq(claudeToolsStrict, ""), []assertion{{"request.tools.0.functionDeclarations.0.strict", ""}, {"request.toolConfig", ""}}, "", nil, nil},
		{"chat->gemini/strict_not_mapped", geminiChat.ConvertOpenAIRequestToGemini, "gemini-2.5-pro", buildChatReq(chatToolsStrict, ""), []assertion{{"tools.0.functionDeclarations.0.strict", ""}, {"toolConfig", ""}}, "", nil, nil},
		{"chat->gemini_cli/strict_not_mapped", geminiCLIChat.ConvertOpenAIRequestToGeminiCLI, "gemini-2.5-pro", buildChatReq(chatToolsStrict, ""), []assertion{{"request.tools.0.functionDeclarations.0.strict", ""}, {"request.toolConfig", ""}}, "", nil, nil},
		{"chat->antigravity/strict_not_mapped", antigravityChat.ConvertOpenAIRequestToAntigravity, "gemini-2.5-pro", buildChatReq(chatToolsStrict, ""), []assertion{{"request.tools.0.functionDeclarations.0.strict", ""}, {"request.toolConfig", ""}}, "", nil, nil},
		{"responses->gemini/strict_not_mapped", geminiResponses.ConvertOpenAIResponsesRequestToGemini, "gemini-2.5-pro", buildResponsesReq(responsesToolsStrict, ""), []assertion{{"tools.0.functionDeclarations.0.strict", ""}, {"toolConfig", ""}}, "", nil, nil},

		// --- allowed_tools ---
		{"chat->claude/allowed_required", claudeChat.ConvertOpenAIRequestToClaude, "claude-sonnet-4-6", buildChatReq(chatToolsTwo, `"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"required","tools":[{"type":"function","function":{"name":"tool_a"}}]}}`), []assertion{{"tool_choice", `{"type":"any"}`}}, "tools.#.name", []string{"tool_a"}, nil},
		{"chat->claude/allowed_auto", claudeChat.ConvertOpenAIRequestToClaude, "claude-sonnet-4-6", buildChatReq(chatToolsTwo, `"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"auto","tools":[{"type":"function","function":{"name":"tool_b"}}]}}`), []assertion{{"tool_choice", `{"type":"auto"}`}}, "tools.#.name", []string{"tool_b"}, nil},
		{"chat->claude/allowed_empty_omits_all", claudeChat.ConvertOpenAIRequestToClaude, "claude-sonnet-4-6", buildChatReq(chatToolsTwo, `"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"required","tools":[]}}`), []assertion{{"tools", ""}, {"tool_choice", ""}}, "", nil, nil},
		{"chat->claude/named_empty_downgrades_auto", claudeChat.ConvertOpenAIRequestToClaude, "claude-sonnet-4-6", buildChatReq(chatToolsTwo, `"tool_choice":{"type":"function","function":{"name":""}}`), []assertion{{"tool_choice", `{"type":"auto"}`}}, "", nil, nil},
		{"responses->claude/named_empty_downgrades_auto", claudeResponses.ConvertOpenAIResponsesRequestToClaude, "claude-sonnet-4-6", buildResponsesReq(responsesToolsTwo, `"tool_choice":{"type":"function","name":""}`), []assertion{{"tool_choice", `{"type":"auto"}`}}, "", nil, nil},
		{"responses->claude/allowed_required", claudeResponses.ConvertOpenAIResponsesRequestToClaude, "claude-sonnet-4-6", buildResponsesReq(responsesToolsTwo, `"tool_choice":{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"tool_a"}]}`), []assertion{{"tool_choice", `{"type":"any"}`}}, "tools.#.name", []string{"tool_a"}, nil},
		{"responses->chat/allowed_required", openaiResponses.ConvertOpenAIResponsesRequestToOpenAIChatCompletions, "gpt-5.4", buildResponsesReq(responsesToolsTwo, `"tool_choice":{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"tool_a"}]}`), []assertion{{"tool_choice", `"required"`}}, "tools.#.function.name", []string{"tool_a"}, nil},
		{"chat->codex/allowed_mapped", codexChat.ConvertOpenAIRequestToCodex, "gpt-5.4", buildChatReq(`[{"type":"function","function":{"name":"`+longMCPToolName+`","parameters":{"type":"object"}}},{"type":"function","function":{"name":"tool_b","parameters":{"type":"object"}}}]`, `"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"required","tools":[{"type":"function","function":{"name":"`+longMCPToolName+`"}}]}}`), []assertion{{"tool_choice", `{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"mcp__execute_special_action"}]}`}}, "", nil, nil},
		{"chat->codex/allowed_empty_omits_all", codexChat.ConvertOpenAIRequestToCodex, "gpt-5.4", buildChatReq(chatToolsTwo, `"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"required","tools":[]}}`), []assertion{{"tools", ""}, {"tool_choice", ""}}, "", nil, nil},
		{"gemini->codex/named_shortened", codexGemini.ConvertGeminiRequestToCodex, "gpt-5.4", buildGeminiReq(`[{"functionDeclarations":[{"name":"`+longMCPToolName+`","parameters":{"type":"object"}}]}]`, `"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["`+longMCPToolName+`"]}}`), []assertion{{"tool_choice", `{"type":"function","name":"mcp__execute_special_action"}`}}, "", nil, nil},
		{"chat->gemini/allowed_required", geminiChat.ConvertOpenAIRequestToGemini, "gemini-2.5-pro", buildChatReq(chatToolsWithSearch, `"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"required","tools":[{"type":"function","function":{"name":"tool_a"}}]}}`), []assertion{{"toolConfig.functionCallingConfig", `{"mode":"ANY"}`}, {"tools.1.googleSearch", `{}`}}, "tools.0.functionDeclarations.#.name", []string{"tool_a"}, nil},
		{"chat->gemini/allowed_auto", geminiChat.ConvertOpenAIRequestToGemini, "gemini-2.5-pro", buildChatReq(chatToolsTwo, `"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"auto","tools":[{"type":"function","function":{"name":"tool_b"}}]}}`), []assertion{{"toolConfig.functionCallingConfig", `{"mode":"AUTO"}`}}, "tools.0.functionDeclarations.#.name", []string{"tool_b"}, nil},
		{"chat->gemini_cli/allowed_required", geminiCLIChat.ConvertOpenAIRequestToGeminiCLI, "gemini-2.5-pro", buildChatReq(chatToolsTwo, `"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"required","tools":[{"type":"function","function":{"name":"tool_a"}}]}}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY"}`}}, "request.tools.0.functionDeclarations.#.name", []string{"tool_a"}, nil},
		{"chat->antigravity/allowed_required", antigravityChat.ConvertOpenAIRequestToAntigravity, "gemini-2.5-pro", buildChatReq(chatToolsTwo, `"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"required","tools":[{"type":"function","function":{"name":"tool_a"}}]}}`), []assertion{{"request.toolConfig.functionCallingConfig", `{"mode":"ANY"}`}}, "request.tools.0.functionDeclarations.#.name", []string{"tool_a"}, nil},
		{"responses->gemini/allowed_required", geminiResponses.ConvertOpenAIResponsesRequestToGemini, "gemini-2.5-pro", buildResponsesReq(responsesToolsTwo, `"tool_choice":{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"tool_b"}]}`), []assertion{{"toolConfig.functionCallingConfig", `{"mode":"ANY"}`}}, "tools.0.functionDeclarations.#.name", []string{"tool_b"}, nil},

		// --- Anthropic-only tool fields stripped from Gemini family ---
		{"claude->gemini/strip_anthropic_only", geminiClaude.ConvertClaudeRequestToGemini, "gemini-2.5-pro", buildClaudeReq(claudeToolsAnthropicOnly, ""), []assertion{{"tools.0.functionDeclarations.0.allowed_callers", ""}, {"tools.0.functionDeclarations.0.defer_loading", ""}, {"tools.0.functionDeclarations.0.eager_input_streaming", ""}, {"tools.0.functionDeclarations.0.strict", ""}}, "", nil, nil},
		{"claude->gemini_cli/strip_anthropic_only", geminiCLIClaude.ConvertClaudeRequestToCLI, "gemini-2.5-pro", buildClaudeReq(claudeToolsAnthropicOnly, ""), []assertion{{"request.tools.0.functionDeclarations.0.allowed_callers", ""}, {"request.tools.0.functionDeclarations.0.defer_loading", ""}, {"request.tools.0.functionDeclarations.0.eager_input_streaming", ""}, {"request.tools.0.functionDeclarations.0.strict", ""}}, "", nil, nil},
		{"claude->antigravity/strip_anthropic_only", antigravityClaude.ConvertClaudeRequestToAntigravity, "claude-sonnet-4-5", buildClaudeReq(claudeToolsAnthropicOnly, ""), []assertion{{"request.tools.0.functionDeclarations.0.allowed_callers", ""}, {"request.tools.0.functionDeclarations.0.defer_loading", ""}, {"request.tools.0.functionDeclarations.0.eager_input_streaming", ""}, {"request.tools.0.functionDeclarations.0.strict", ""}}, "", nil, nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inCopy := append([]byte(nil), tc.input...)
			out := tc.convert(tc.model, inCopy, false)
			if !gjson.ValidBytes(out) {
				t.Fatalf("invalid JSON: %s", out)
			}
			for _, chk := range tc.checks {
				assertJSONField(t, out, chk.path, chk.want)
			}
			if tc.toolPath != "" {
				assertToolNames(t, out, tc.toolPath, tc.wantTools)
			}
			for _, key := range tc.absent {
				if gjson.GetBytes(out, key).Exists() {
					t.Errorf("unexpected field %s present: %s", key, out)
				}
			}
		})
	}
}

func buildRegularClaudeCodeRequest() []byte {
	var b strings.Builder
	b.WriteString(`{"model":"claude-sonnet-4-6","max_tokens":8192,"system":[{"type":"text","text":"You are a coding assistant.","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":[{"type":"text","text":"List files in the current repo."}]}],"tools":[`)
	for i := 0; i < 30; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		n := strconv.Itoa(i)
		b.WriteString(`{"name":"Tool_`)
		b.WriteString(n)
		b.WriteString(`","description":"Standard tool number `)
		b.WriteString(n)
		b.WriteString(`","input_schema":{"type":"object","properties":{"path":{"type":"string","description":"File path"},"recursive":{"type":"boolean"}},"required":["path"]}}`)
	}
	b.WriteString(`]}`)
	return []byte(b.String())
}

func TestRegularClaudeCodeRequestBaselineBytes(t *testing.T) {
	in := buildRegularClaudeCodeRequest()
	targets := []struct {
		name string
		fn   converterFunc
		m    string
		want string // filled after capturing pre-change baseline
	}{
		{"claude->chat", openaiClaude.ConvertClaudeRequestToOpenAI, "gpt-5.4", "b523cc8b662558c6e127ad9f8be4ad1436f39338741f93882afc198f654bffd7"},
		{"claude->codex", codexClaude.ConvertClaudeRequestToCodex, "gpt-5.4", "ae95123f51b5dfb6af9070eb898a7b5f5c20c216b22fa2319f839a0d3fdbd220"},
		{"claude->gemini", geminiClaude.ConvertClaudeRequestToGemini, "gemini-2.5-pro", "47dc9f1e8e85dc8faf9d83fe780b733bf37c678027a2dad5b9738d250b822737"},
		{"claude->gemini_cli", geminiCLIClaude.ConvertClaudeRequestToCLI, "gemini-2.5-pro", "b6eec9c948db6dba428f6c69485b809629f6a4021e568c7ad584883cce0360cc"},
		{"claude->antigravity", antigravityClaude.ConvertClaudeRequestToAntigravity, "claude-sonnet-4-5", "50d27b52e76fb3a41fb7fd1d69fe8ede9ed3fe79288a85958a6c41c64b34c022"},
	}
	for _, tgt := range targets {
		got := tgt.fn(tgt.m, in, false)
		sum := sha256.Sum256(got)
		hexSum := hex.EncodeToString(sum[:])
		t.Logf("%s len=%d sha256=%s", tgt.name, len(got), hexSum)
		if tgt.want != "" && hexSum != tgt.want {
			t.Errorf("%s bytes changed: got sha256=%s len=%d, want %s", tgt.name, hexSum, len(got), tgt.want)
		}
	}
}
