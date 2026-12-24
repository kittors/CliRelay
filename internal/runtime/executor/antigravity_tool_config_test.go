package executor

import (
	"context"
	"testing"

	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	"github.com/tidwall/gjson"
)

func TestAntigravityBuildRequestClaudeToolMode(t *testing.T) {
	cases := []struct {
		name           string
		toolConfigJSON string
		wantMode       string
		wantAllowed    []string
	}{
		{name: "missing_defaults_validated", toolConfigJSON: ``, wantMode: "VALIDATED"},
		{name: "auto_becomes_validated", toolConfigJSON: `,"toolConfig":{"functionCallingConfig":{"mode":"AUTO"}}`, wantMode: "VALIDATED"},
		{name: "any_without_names_becomes_validated", toolConfigJSON: `,"toolConfig":{"functionCallingConfig":{"mode":"ANY"}}`, wantMode: "VALIDATED"},
		{name: "none_preserved", toolConfigJSON: `,"toolConfig":{"functionCallingConfig":{"mode":"NONE"}}`, wantMode: "NONE"},
		{name: "named_preserved", toolConfigJSON: `,"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["tool_b"]}}`, wantMode: "ANY", wantAllowed: []string{"tool_b"}},
		{name: "validated_preserved", toolConfigJSON: `,"toolConfig":{"functionCallingConfig":{"mode":"VALIDATED"}}`, wantMode: "VALIDATED"},
	}

	executor := &AntigravityExecutor{}
	auth := &cliproxyauth.Auth{Metadata: map[string]any{"project_id": "test-project"}}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload := `{"request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"tool_a","parameters":{"type":"object"}},{"name":"tool_b","parameters":{"type":"object"}}]}]` + tc.toolConfigJSON + `}}`
			_, body, err := executor.buildRequest(context.Background(), auth, "token", "claude-sonnet-4-5", []byte(payload), true, "", "https://example.com", 0)
			if err != nil {
				t.Fatalf("buildRequest failed: %v", err)
			}
			fc := gjson.GetBytes(body, "request.toolConfig.functionCallingConfig")
			if got := fc.Get("mode").String(); got != tc.wantMode {
				t.Fatalf("mode = %q, want %q; body=%s", got, tc.wantMode, fc.Raw)
			}
			if len(tc.wantAllowed) > 0 {
				var got []string
				for _, item := range fc.Get("allowedFunctionNames").Array() {
					got = append(got, item.String())
				}
				if len(got) != len(tc.wantAllowed) || got[0] != tc.wantAllowed[0] {
					t.Fatalf("allowedFunctionNames = %v, want %v; body=%s", got, tc.wantAllowed, fc.Raw)
				}
			}
		})
	}
}
