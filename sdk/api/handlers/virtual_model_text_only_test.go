package handlers

import (
	"net/http"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/routetrace"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
)

func TestVirtualModelTextRequest(t *testing.T) {
	for _, tc := range []struct {
		name, format, body string
		want               bool
	}{
		{"chat text", "openai", `{"messages":[{"role":"user","content":"hello"}],"stream":false}`, true},
		{"claude text", "claude", `{"system":[{"type":"text","text":"answer clearly","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":[{"type":"text","text":"hello"}]}],"max_tokens":64}`, true},
		{"responses text", "openai-response", `{"input":"hello","instructions":"answer clearly"}`, true},
		{"responses conversation", "openai-response", `{"input":[{"role":"assistant","type":"message","content":[{"type":"output_text","text":"hello"}]},{"role":"user","type":"message","content":[{"type":"input_text","text":"hi"}]}]}`, true},
		{"stream", "openai", `{"messages":[{"role":"user","content":"hello"}],"stream":true}`, false},
		{"invalid stream flag", "openai", `{"messages":[{"role":"user","content":"hello"}],"stream":"false"}`, false},
		{"tool definitions", "openai", `{"messages":[{"role":"user","content":"hello"}],"tools":[{"type":"function"}]}`, false},
		{"tool result", "openai", `{"messages":[{"role":"tool","content":"result"},{"role":"user","content":"hello"}]}`, false},
		{"tool call", "openai", `{"messages":[{"role":"assistant","content":"hello","tool_calls":[{}]},{"role":"user","content":"hello"}]}`, false},
		{"old function call", "openai", `{"messages":[{"role":"assistant","content":"hello","function_call":{"name":"demo"}},{"role":"user","content":"world"}]}`, false},
		{"claude tool result", "claude", `{"messages":[{"role":"user","content":[{"type":"tool_result","content":"result"}]}]}`, false},
		{"claude tool use", "claude", `{"messages":[{"role":"assistant","content":[{"type":"tool_use","name":"demo"}]},{"role":"user","content":"hello"}]}`, false},
		{"responses tool call", "openai-response", `{"input":[{"type":"function_call","name":"demo"},{"type":"message","role":"user","content":"hello"}]}`, false},
		{"responses tool output", "openai-response", `{"input":[{"type":"function_call_output","call_id":"1","output":"result"}]}`, false},
		{"responses stored context", "openai-response", `{"input":"hello","previous_response_id":"response_1"}`, false},
		{"media block", "openai", `{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"example"}}]}]}`, false},
		{"unknown block", "claude", `{"messages":[{"role":"user","content":[{"type":"custom","text":"hello"}]}]}`, false},
		{"unknown format", "gemini", `{"messages":[{"role":"user","content":"hello"}]}`, false},
		{"duplicate body field", "openai", `{"messages":[{"role":"tool","content":"x"}],"messages":[{"role":"user","content":"hello"}]}`, false},
		{"duplicate nested field", "claude", `{"messages":[{"role":"user","content":[{"type":"tool_result","type":"text","text":"hello"}]}]}`, false},
		{"neutral sampling", "openai", `{"messages":[{"role":"user","content":"hello"}],"temperature":1,"top_p":1,"n":1,"frequency_penalty":0,"presence_penalty":0}`, true},
		{"sampling unsupported", "openai", `{"messages":[{"role":"user","content":"hello"}],"temperature":0}`, false},
		{"malformed sampling", "openai", `{"messages":[{"role":"user","content":"hello"}],"frequency_penalty":null}`, false},
		{"malformed token limit", "openai", `{"messages":[{"role":"user","content":"hello"}],"max_tokens":"64"}`, false},
		{"stop unsupported", "claude", `{"messages":[{"role":"user","content":"hello"}],"stop_sequences":["end"]}`, false},
		{"explicit no store", "openai-response", `{"input":"hello","store":false}`, false},
		{"explicit cache key", "openai-response", `{"input":"hello","prompt_cache_key":"sample"}`, false},
		{"server state requested", "openai-response", `{"input":"hello","store":true}`, false},
		{"unknown shape", "openai", `{"messages":[{"role":"user","content":{"text":"hello"}}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := virtualModelTextRequest(tc.format, []byte(tc.body)); got != tc.want {
				t.Fatalf("eligible = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestVirtualModelTextOnlyFallback(t *testing.T) {
	for _, tc := range []struct{ name, format, body, want string }{
		{"eligible text", "openai", `{"messages":[{"role":"user","content":"hello"}]}`, "alpha,beta"},
		{"tool request", "claude", `{"messages":[{"role":"user","content":"hello"}],"tools":[{}]}`, "alpha,gamma"},
		{"unknown request", "openai-response", `{"input":[{"type":"other"}]}`, "alpha,gamma"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec := &vmExecutor{outcomes: map[string][]vmOutcome{"alpha": {vmFail(http.StatusTooManyRequests)}}}
			handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, newVirtualModelManager(t, exec, "alpha", "beta", "gamma"))
			p := plan("coding", "alpha", "beta", "gamma")
			p.Members[1].TextOnly = true
			ctx, _, _, trace := virtualModelContext(p)
			_, _, errMsg := handler.ExecuteWithAuthManager(ctx, tc.format, "coding", []byte(tc.body), "")
			if errMsg != nil {
				t.Fatal(errMsg.Error)
			}
			if got := strings.Join(exec.Calls(), ","); got != tc.want {
				t.Fatalf("attempted %s, want %s", got, tc.want)
			}
			if strings.HasSuffix(tc.want, "gamma") {
				steps := memberSteps(trace)
				if len(steps) == 0 || steps[0].Model != "beta" || steps[0].Reason != routetrace.MemberNotAllowed {
					t.Fatalf("missing skip step before execution: %+v", steps)
				}
			}
		})
	}
}

func TestVirtualModelTextOnlyStreamingSkipped(t *testing.T) {
	exec := &vmExecutor{}
	handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, newVirtualModelManager(t, exec, "beta", "gamma"))
	p := plan("coding", "beta", "gamma")
	p.Members[0].TextOnly = true
	ctx, _, _, trace := virtualModelContext(p)
	data, _, errors, startErr := handler.StartStreamWithAuthManager(ctx, "openai", "coding", []byte(`{"messages":[{"role":"user","content":"hello"}]}`), "")
	if startErr != nil {
		t.Fatal(startErr.Error)
	}
	for range data {
	}
	for event := range errors {
		if event != nil {
			t.Fatal(event.Error)
		}
	}
	if got := strings.Join(exec.Calls(), ","); got != "gamma" {
		t.Fatalf("attempted %s, want gamma", got)
	}
	if steps := memberSteps(trace); len(steps) < 2 || steps[0].Model != "beta" || steps[0].Reason != routetrace.MemberNotAllowed {
		t.Fatalf("missing streaming skip step: %+v", steps)
	}
}
