package executor_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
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
	coreusage "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/usage"
	"github.com/tidwall/gjson"
)

type usageRecords chan coreusage.Record

func (r usageRecords) HandleUsage(_ context.Context, record coreusage.Record) {
	select {
	case r <- record:
	default:
	}
}

// TestUnsupportedContentIsTheGatewaysOwnRefusal posts a recording to a model
// that cannot hear one, through the client-facing endpoints. The client has to
// be told by code that the gateway refused it, no upstream may be asked, and the
// failure may not be filed under the account the scheduler had picked.
func TestUnsupportedContentIsTheGatewaysOwnRefusal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const model = "claude-unsupported-content-e2e"

	var calls atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		http.Error(w, `{"error":{"message":"should not be asked"}}`, http.StatusInternalServerError)
	}))
	t.Cleanup(upstream.Close)
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}

	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(executor.NewClaudeExecutor(&config.Config{}))
	manager.SetRoundTripperProvider(&rewriteToLocalUpstreamProvider{target: target, transport: upstream.Client().Transport})
	auth := &coreauth.Auth{
		ID: "claude-unsupported-content", Provider: "claude", Status: coreauth.StatusActive, Label: "picked-account",
		Attributes: map[string]string{"base_url": upstream.URL, "api_key": "key"},
	}
	if _, err := manager.Register(context.Background(), auth); err != nil {
		t.Fatal(err)
	}
	registry.GetGlobalRegistry().RegisterClient(auth.ID, "claude", []*registry.ModelInfo{{ID: model, Object: "model", OwnedBy: "anthropic"}})
	t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(auth.ID) })
	records := make(usageRecords, 64)
	coreusage.RegisterPlugin(records)

	base := handlers.NewBaseAPIHandlers(&config.SDKConfig{}, manager)
	router := gin.New()
	router.POST("/v1/chat/completions", openai.NewOpenAIAPIHandler(base).ChatCompletions)
	router.POST("/v1/responses", openai.NewOpenAIResponsesAPIHandler(base).Responses)
	downstream := httptest.NewServer(router)
	t.Cleanup(downstream.Close)

	const audio = `{"type":"input_audio","input_audio":{"data":"UklGRgAA","format":"wav"}}`
	for _, tc := range []struct{ name, path, body string }{
		{"chat stream", "/v1/chat/completions", `{"model":"` + model + `","stream":true,"messages":[{"role":"user","content":[` + audio + `]}]}`},
		{"chat", "/v1/chat/completions", `{"model":"` + model + `","messages":[{"role":"user","content":[` + audio + `]}]}`},
		{"responses stream", "/v1/responses", `{"model":"` + model + `","stream":true,"input":[{"role":"user","content":[` + audio + `]}]}`},
		{"responses", "/v1/responses", `{"model":"` + model + `","input":[{"role":"user","content":[` + audio + `]}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := http.Post(downstream.URL+tc.path, "application/json", strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body %s", resp.StatusCode, body)
			}
			checkUnsupportedContentError(t, string(body))

			record := awaitUsageRecord(t, records, model)
			if !record.Failed {
				t.Error("the request is not filed as failed")
			}
			if record.AuthID != "" || record.AuthIndex != "" || record.AuthSubjectID != "" || record.ChannelName != "" || record.Source != "" {
				t.Errorf("filed under account %q (%q, %q), channel %q, source %q; want none",
					record.AuthID, record.AuthIndex, record.AuthSubjectID, record.ChannelName, record.Source)
			}
			checkUnsupportedContentError(t, record.OutputContent)
		})
	}
	if got := calls.Load(); got != 0 {
		t.Errorf("upstream asked %d times, want none", got)
	}
}

func checkUnsupportedContentError(t *testing.T, body string) {
	t.Helper()
	failure := gjson.Get(body, "error")
	if failure.Get("code").String() != "unsupported_content" || failure.Get("type").String() != "invalid_request_error" {
		t.Errorf("error = %s, want code unsupported_content of type invalid_request_error", body)
	}
	if message := failure.Get("message").String(); !strings.Contains(message, `"input_audio" in message 1`) || !strings.Contains(message, "the gateway did not send this request") {
		t.Errorf("message = %q, want it to name the recording and the gateway", message)
	}
}

func awaitUsageRecord(t *testing.T, records usageRecords, model string) coreusage.Record {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case record := <-records:
			if record.Model == model {
				return record
			}
		case <-deadline:
			t.Fatal("no usage record")
		}
	}
}
