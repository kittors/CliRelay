package executor_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/runtime/executor"
	_ "github.com/router-for-me/CLIProxyAPI/v6/internal/translator"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers/openai"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
	"github.com/tidwall/gjson"
)

type capturedUpstreamRequest struct {
	path  string
	model string
}

func newVirtualResponsesTestServer(t *testing.T, failFirstMember bool) (*httptest.Server, func() []capturedUpstreamRequest) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	var mu sync.Mutex
	var captured []capturedUpstreamRequest
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read upstream body: %v", err)
			http.Error(w, "read body failed", http.StatusInternalServerError)
			return
		}
		model := gjson.GetBytes(body, "model").String()
		mu.Lock()
		captured = append(captured, capturedUpstreamRequest{path: r.URL.Path, model: model})
		mu.Unlock()

		if failFirstMember && model == "gpt-alpha" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":{"message":"alpha unavailable","type":"server_error"}}`)
			return
		}
		if r.URL.Path == "/backend-api/codex/responses/compact" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"id":"resp_cmp_%s","object":"response.compaction","model":%q,"output":[]}`, model, model)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_%s\",\"object\":\"response\",\"status\":\"completed\",\"model\":%q,\"output\":[]}}\n\n", model, model)
	}))
	t.Cleanup(upstream.Close)

	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(executor.NewCodexExecutor(&config.Config{}))
	for _, model := range []string{"gpt-alpha", "gpt-beta"} {
		authID := fmt.Sprintf("vm-responses-%s-%s", t.Name(), model)
		auth := &coreauth.Auth{
			ID:       authID,
			Provider: "codex",
			Status:   coreauth.StatusActive,
			Attributes: map[string]string{
				"base_url": upstream.URL + "/backend-api/codex",
			},
			Metadata: map[string]any{
				"access_token": "fixture-" + model,
				"account_id":   "account-" + model,
			},
		}
		if _, err := manager.Register(context.Background(), auth); err != nil {
			t.Fatalf("register %s: %v", authID, err)
		}
		registry.GetGlobalRegistry().RegisterClient(authID, "codex", []*registry.ModelInfo{{
			ID:      model,
			Object:  "model",
			OwnedBy: "openai",
		}})
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(authID) })
	}

	handler := openai.NewOpenAIResponsesAPIHandler(handlers.NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, manager))
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(handlers.VirtualModelPlannerContextKey, handlers.VirtualModelPlanner(func(model string) *handlers.VirtualModelPlan {
			if model != "virtual-coding" {
				return nil
			}
			return &handlers.VirtualModelPlan{
				Name: "virtual-coding",
				Members: []handlers.VirtualModelMember{
					{Model: "gpt-alpha"},
					{Model: "gpt-beta"},
				},
			}
		}))
		c.Next()
	})
	router.POST("/v1/responses", handler.Responses)
	router.POST("/v1/responses/compact", handler.Compact)

	downstream := httptest.NewServer(router)
	t.Cleanup(downstream.Close)

	return downstream, func() []capturedUpstreamRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]capturedUpstreamRequest(nil), captured...)
	}
}

func TestVirtualModelResponsesPathsSendSelectedBackingModel(t *testing.T) {
	paths := []struct {
		name         string
		endpoint     string
		upstreamPath string
		body         string
	}{
		{
			name:         "stream",
			endpoint:     "/v1/responses",
			upstreamPath: "/backend-api/codex/responses",
			body:         `{"model":"virtual-coding","input":"hello","stream":true}`,
		},
		{
			name:         "nonstream",
			endpoint:     "/v1/responses",
			upstreamPath: "/backend-api/codex/responses",
			body:         `{"model":"virtual-coding","input":"hello","stream":false}`,
		},
		{
			name:         "compact",
			endpoint:     "/v1/responses/compact",
			upstreamPath: "/backend-api/codex/responses/compact",
			body:         `{"model":"virtual-coding","input":"hello"}`,
		},
	}

	for _, p := range paths {
		for _, failFirst := range []bool{false, true} {
			name := p.name + "/primary"
			wantModels := []string{"gpt-alpha"}
			wantRouted := "gpt-alpha"
			wantFallback := ""
			if failFirst {
				name = p.name + "/fallback"
				wantModels = []string{"gpt-alpha", "gpt-beta"}
				wantRouted = "gpt-beta"
				wantFallback = "gpt-alpha"
			}
			t.Run(name, func(t *testing.T) {
				server, requests := newVirtualResponsesTestServer(t, failFirst)
				client := &http.Client{Timeout: 5 * time.Second}
				resp, err := client.Post(server.URL+p.endpoint, "application/json", strings.NewReader(p.body))
				if err != nil {
					t.Fatalf("POST %s: %v", p.endpoint, err)
				}
				defer func() { _ = resp.Body.Close() }()
				respBody, err := io.ReadAll(resp.Body)
				if err != nil {
					t.Fatalf("read response: %v", err)
				}
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status = %d, want 200; body=%s", resp.StatusCode, respBody)
				}
				if got := resp.Header.Get("X-CliRelay-Model-Routed"); got != wantRouted {
					t.Fatalf("X-CliRelay-Model-Routed = %q, want %q", got, wantRouted)
				}
				if got := resp.Header.Get("X-CliRelay-Model-Fallback"); got != wantFallback {
					t.Fatalf("X-CliRelay-Model-Fallback = %q, want %q", got, wantFallback)
				}

				gotReqs := requests()
				if len(gotReqs) != len(wantModels) {
					t.Fatalf("upstream requests = %+v, want models %v", gotReqs, wantModels)
				}
				for i, wantModel := range wantModels {
					if gotReqs[i].path != p.upstreamPath {
						t.Fatalf("request[%d].path = %q, want %q", i, gotReqs[i].path, p.upstreamPath)
					}
					if gotReqs[i].model != wantModel {
						t.Fatalf("request[%d].model = %q, want %q", i, gotReqs[i].model, wantModel)
					}
				}
			})
		}
	}
}
