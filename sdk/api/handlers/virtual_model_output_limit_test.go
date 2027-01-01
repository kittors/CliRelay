package handlers

import (
	"net/http"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/routetrace"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
)

func TestVirtualModelOutputLimit(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
	}{
		{"no limit", `{}`, "alpha,beta,gamma"},
		{"zero", `{"max_tokens":0}`, "alpha,beta,gamma"},
		{"negative", `{"max_tokens":-1}`, "alpha,beta,gamma"},
		{"at minimum", `{"max_tokens":100}`, "alpha,beta,gamma"},
		{"chat", `{"max_tokens":99}`, "alpha,gamma"},
		{"completion", `{"max_completion_tokens":99}`, "alpha,gamma"},
		{"responses", `{"max_output_tokens":99}`, "alpha,gamma"},
		{"smaller of limits", `{"max_tokens":200,"max_completion_tokens":99}`, "alpha,gamma"},
		{"larger", `{"max_tokens":101}`, "alpha,beta,gamma"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec := &vmExecutor{outcomes: map[string][]vmOutcome{"alpha": {vmFail(http.StatusTooManyRequests)}, "beta": {vmFail(http.StatusTooManyRequests)}}}
			handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, newVirtualModelManager(t, exec, "alpha", "beta", "gamma"))
			p := plan("smart", "alpha", "beta", "gamma")
			p.Members[1].MinOutputTokens = 100
			ctx, _, _, trace := virtualModelContext(p)
			_, _, errMsg := handler.ExecuteWithAuthManager(ctx, "openai", "smart", []byte(tc.body), "")
			if errMsg != nil {
				t.Fatal(errMsg.Error)
			}
			if got := strings.Join(exec.Calls(), ","); got != tc.want {
				t.Fatalf("calls = %s, want %s", got, tc.want)
			}
			if tc.want == "alpha,gamma" {
				steps := memberSteps(trace)
				if len(steps) == 0 || steps[0].Model != "beta" || steps[0].Reason != routetrace.MemberNotAllowed {
					t.Fatalf("missing skipped member: %+v", steps)
				}
			}
			if p.Members[1].Skip != "" {
				t.Fatal("request filtering mutated the shared plan")
			}
		})
	}
}

func TestVirtualModelOutputLimitStreaming(t *testing.T) {
	exec := &vmExecutor{}
	handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, newVirtualModelManager(t, exec, "alpha", "beta"))
	p := plan("smart", "alpha", "beta")
	p.Members[0].MinOutputTokens = 100
	ctx, _, _, _ := virtualModelContext(p)
	data, _, errs, startErr := handler.StartStreamWithAuthManager(ctx, "openai", "smart", []byte(`{"max_output_tokens":50}`), "")
	if startErr != nil {
		t.Fatal(startErr.Error)
	}
	for range data {
	}
	for err := range errs {
		if err != nil {
			t.Fatal(err.Error)
		}
	}
	if got := strings.Join(exec.Calls(), ","); got != "beta" {
		t.Fatalf("calls = %s, want beta", got)
	}
}

func TestVirtualModelOutputLimitExcludesEveryMember(t *testing.T) {
	exec := &vmExecutor{}
	handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, newVirtualModelManager(t, exec, "alpha", "beta"))
	p := plan("smart", "alpha", "beta")
	p.Members[0].MinOutputTokens = 100
	p.Members[1].MinOutputTokens = 200
	ctx, _, _, trace := virtualModelContext(p)

	_, _, errMsg := handler.ExecuteWithAuthManager(ctx, "openai", "smart", []byte(`{"max_tokens":50}`), "")
	if errMsg == nil || errMsg.StatusCode != http.StatusForbidden ||
		!strings.Contains(errMsg.Error.Error(), "no member this request can use") {
		t.Fatalf("error = %+v, want no eligible member", errMsg)
	}
	if calls := exec.Calls(); len(calls) != 0 {
		t.Fatalf("downstream calls = %v, want none", calls)
	}
	steps := memberSteps(trace)
	if len(steps) != 2 || steps[0].Reason != routetrace.MemberNotAllowed || steps[1].Reason != routetrace.MemberNotAllowed {
		t.Fatalf("trace = %+v, want both members skipped", steps)
	}
	for _, member := range p.Members {
		if member.Skip != "" || member.Detail != "" {
			t.Fatalf("shared plan mutated: %+v", member)
		}
	}
}
