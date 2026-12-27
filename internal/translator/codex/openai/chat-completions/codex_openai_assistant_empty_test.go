package chat_completions

import (
	"testing"

	"github.com/tidwall/gjson"
)

func TestConvertOpenAIRequestToCodexOmitsEmptyAssistantMessages(t *testing.T) {
	t.Run("3.1 five empty content shapes with tool_calls emit only function_call", func(t *testing.T) {
		cases := []struct {
			name    string
			message string
		}{
			{
				name:    "empty string",
				message: `{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.go\"}"}}]}`,
			},
			{
				name:    "null",
				message: `{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.go\"}"}}]}`,
			},
			{
				name:    "missing content",
				message: `{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.go\"}"}}]}`,
			},
			{
				name:    "empty array",
				message: `{"role":"assistant","content":[],"tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.go\"}"}}]}`,
			},
			{
				name:    "single empty text part",
				message: `{"role":"assistant","content":[{"type":"text","text":""}],"tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.go\"}"}}]}`,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				req := `{"model":"grok-4","messages":[{"role":"user","content":"go"},` + tc.message + `]}`
				out := ConvertOpenAIRequestToCodex("grok-4", []byte(req), true)
				inputs := gjson.GetBytes(out, "input").Array()
				if len(inputs) != 2 {
					t.Fatalf("input len = %d, want 2 (user message + function_call); out=%s", len(inputs), out)
				}
				if got := inputs[0].Get("type").String(); got != "message" {
					t.Fatalf("input[0].type = %q, want message", got)
				}
				if got := inputs[1].Get("type").String(); got != "function_call" {
					t.Fatalf("input[1].type = %q, want function_call; out=%s", got, out)
				}
				if got := inputs[1].Get("call_id").String(); got != "call_1" {
					t.Fatalf("input[1].call_id = %q, want call_1", got)
				}
			})
		}
	})

	t.Run("3.2 newline content with tool_calls keeps both message and function_call", func(t *testing.T) {
		req := `{"model":"grok-4","messages":[{"role":"user","content":"go"},{"role":"assistant","content":"\n","tool_calls":[{"id":"call_nl","type":"function","function":{"name":"read_file","arguments":"{}"}}]}]}`
		out := ConvertOpenAIRequestToCodex("grok-4", []byte(req), true)
		inputs := gjson.GetBytes(out, "input").Array()
		if len(inputs) != 3 {
			t.Fatalf("input len = %d, want 3; out=%s", len(inputs), out)
		}
		if inputs[1].Get("type").String() != "message" || inputs[1].Get("role").String() != "assistant" || inputs[1].Get("content.0.text").String() != "\n" {
			t.Fatalf("input[1] = %s, want assistant message with newline", inputs[1].Raw)
		}
		if inputs[2].Get("type").String() != "function_call" || inputs[2].Get("call_id").String() != "call_nl" {
			t.Fatalf("input[2] = %s, want function_call call_nl", inputs[2].Raw)
		}
	})

	t.Run("3.3 empty assistant message without tool_calls emits nothing", func(t *testing.T) {
		req := `{"model":"grok-4","messages":[{"role":"user","content":"first"},{"role":"assistant","content":""},{"role":"assistant","content":null},{"role":"assistant"},{"role":"assistant","content":[]},{"role":"assistant","content":[{"type":"text","text":""}]},{"role":"user","content":"second"}]}`
		out := ConvertOpenAIRequestToCodex("grok-4", []byte(req), true)
		inputs := gjson.GetBytes(out, "input").Array()
		if len(inputs) != 2 {
			t.Fatalf("input len = %d, want 2 (only the two user messages); out=%s", len(inputs), out)
		}
		if inputs[0].Get("content.0.text").String() != "first" || inputs[1].Get("content.0.text").String() != "second" {
			t.Fatalf("unexpected inputs: %s", out)
		}
	})

	t.Run("3.4 assistant text then three consecutive tool-only turns preserve order without empty messages", func(t *testing.T) {
		req := `{"model":"grok-4","messages":[` +
			`{"role":"user","content":"inspect"},` +
			`{"role":"assistant","content":"Let me check."},` +
			`{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"step1","arguments":"{\"n\":1}"}}]},` +
			`{"role":"tool","tool_call_id":"call_1","content":"res1"},` +
			`{"role":"assistant","content":"","tool_calls":[{"id":"call_2","type":"function","function":{"name":"step2","arguments":"{\"n\":2}"}}]},` +
			`{"role":"tool","tool_call_id":"call_2","content":"res2"},` +
			`{"role":"assistant","content":[{"type":"text","text":""}],"tool_calls":[{"id":"call_3","type":"function","function":{"name":"step3","arguments":"{\"n\":3}"}}]},` +
			`{"role":"tool","tool_call_id":"call_3","content":"res3"}` +
			`]}`
		out := ConvertOpenAIRequestToCodex("grok-4", []byte(req), true)
		inputs := gjson.GetBytes(out, "input").Array()

		want := []struct {
			typ    string
			role   string
			callID string
		}{
			{typ: "message", role: "user"},
			{typ: "message", role: "assistant"},
			{typ: "function_call", callID: "call_1"},
			{typ: "function_call_output", callID: "call_1"},
			{typ: "function_call", callID: "call_2"},
			{typ: "function_call_output", callID: "call_2"},
			{typ: "function_call", callID: "call_3"},
			{typ: "function_call_output", callID: "call_3"},
		}
		if len(inputs) != len(want) {
			t.Fatalf("input len = %d, want %d; out=%s", len(inputs), len(want), out)
		}
		for i, w := range want {
			if got := inputs[i].Get("type").String(); got != w.typ {
				t.Fatalf("input[%d].type = %q, want %q; item=%s", i, got, w.typ, inputs[i].Raw)
			}
			if w.role != "" && inputs[i].Get("role").String() != w.role {
				t.Fatalf("input[%d].role = %q, want %q", i, inputs[i].Get("role").String(), w.role)
			}
			if w.callID != "" && inputs[i].Get("call_id").String() != w.callID {
				t.Fatalf("input[%d].call_id = %q, want %q", i, inputs[i].Get("call_id").String(), w.callID)
			}
		}
		if got := inputs[1].Get("content.0.text").String(); got != "Let me check." {
			t.Fatalf("input[1] text = %q, want Let me check.", got)
		}
	})

	t.Run("mixed empty and non-empty text parts preserve all parts byte-for-byte", func(t *testing.T) {
		cases := []struct {
			name        string
			contentJSON string
			wantContent string
		}{
			{
				name:        "empty then non-empty",
				contentJSON: `[{"type":"text","text":""},{"type":"text","text":"hi"}]`,
				wantContent: `[{"type":"output_text","text":""},{"type":"output_text","text":"hi"}]`,
			},
			{
				name:        "non-empty then empty",
				contentJSON: `[{"type":"text","text":"hi"},{"type":"text","text":""}]`,
				wantContent: `[{"type":"output_text","text":"hi"},{"type":"output_text","text":""}]`,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				req := `{"model":"grok-4","messages":[{"role":"user","content":"go"},{"role":"assistant","content":` + tc.contentJSON + `}]}`
				out := ConvertOpenAIRequestToCodex("grok-4", []byte(req), true)
				inputs := gjson.GetBytes(out, "input").Array()
				if len(inputs) != 2 {
					t.Fatalf("input len = %d, want 2; out=%s", len(inputs), out)
				}
				if got := inputs[1].Get("content").Raw; got != tc.wantContent {
					t.Fatalf("assistant content = %s, want %s", got, tc.wantContent)
				}
			})
		}
	})
}
