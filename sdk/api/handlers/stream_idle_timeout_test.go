package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
	bridgeinterfaces "github.com/router-for-me/CLIProxyAPI/v6/sdkbridge/interfaces"
)

type testIdleTimeoutErr struct{}

func (testIdleTimeoutErr) Error() string   { return "upstream stream idle timeout after 10m0s" }
func (testIdleTimeoutErr) StatusCode() int { return http.StatusGatewayTimeout }

type idleFailOnceExecutor struct {
	mu    sync.Mutex
	calls int
}

func (e *idleFailOnceExecutor) Identifier() string { return "codex" }

func (e *idleFailOnceExecutor) Execute(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (coreexecutor.Response, error) {
	return coreexecutor.Response{}, &coreauth.Error{Code: "not_implemented", Message: "Execute not implemented"}
}

func (e *idleFailOnceExecutor) ExecuteStream(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (*coreexecutor.StreamResult, error) {
	e.mu.Lock()
	e.calls++
	call := e.calls
	e.mu.Unlock()

	ch := make(chan coreexecutor.StreamChunk, 1)
	if call == 1 {
		ch <- coreexecutor.StreamChunk{Err: testIdleTimeoutErr{}}
		close(ch)
		return &coreexecutor.StreamResult{Chunks: ch}, nil
	}
	ch <- coreexecutor.StreamChunk{Payload: []byte("recovered")}
	close(ch)
	return &coreexecutor.StreamResult{Chunks: ch}, nil
}

func (e *idleFailOnceExecutor) Refresh(_ context.Context, auth *coreauth.Auth) (*coreauth.Auth, error) {
	return auth, nil
}

func (e *idleFailOnceExecutor) CountTokens(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (coreexecutor.Response, error) {
	return coreexecutor.Response{}, &coreauth.Error{Code: "not_implemented", Message: "CountTokens not implemented"}
}

func (e *idleFailOnceExecutor) HttpRequest(context.Context, *coreauth.Auth, *http.Request) (*http.Response, error) {
	return nil, &coreauth.Error{Code: "not_implemented", Message: "HttpRequest not implemented", HTTPStatus: http.StatusNotImplemented}
}

func TestStreamIdleTimeout_RetriesOnAnotherAccountBeforeFirstByte(t *testing.T) {
	executor := &idleFailOnceExecutor{}
	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(executor)

	auth1 := &coreauth.Auth{
		ID:       "idle-auth-1",
		Provider: "codex",
		Status:   coreauth.StatusActive,
		Metadata: map[string]any{"email": "idle1@example.com"},
	}
	auth2 := &coreauth.Auth{
		ID:       "idle-auth-2",
		Provider: "codex",
		Status:   coreauth.StatusActive,
		Metadata: map[string]any{"email": "idle2@example.com"},
	}
	if _, err := manager.Register(context.Background(), auth1); err != nil {
		t.Fatalf("manager.Register(auth1): %v", err)
	}
	if _, err := manager.Register(context.Background(), auth2); err != nil {
		t.Fatalf("manager.Register(auth2): %v", err)
	}
	registry.GetGlobalRegistry().RegisterClient(auth1.ID, auth1.Provider, []*registry.ModelInfo{{ID: "idle-test-model"}})
	registry.GetGlobalRegistry().RegisterClient(auth2.ID, auth2.Provider, []*registry.ModelInfo{{ID: "idle-test-model"}})
	t.Cleanup(func() {
		registry.GetGlobalRegistry().UnregisterClient(auth1.ID)
		registry.GetGlobalRegistry().UnregisterClient(auth2.ID)
	})

	handler := NewBaseAPIHandlers(&sdkconfig.SDKConfig{
		Streaming: sdkconfig.StreamingConfig{
			BootstrapRetries: new(1),
		},
	}, manager)

	dataChan, _, errChan := handler.ExecuteStreamWithAuthManager(context.Background(), "openai", "idle-test-model", []byte(`{"model":"idle-test-model"}`), "")
	var got []byte
	for chunk := range dataChan {
		got = append(got, chunk...)
	}
	for msg := range errChan {
		if msg != nil {
			t.Fatalf("unexpected error after bootstrap retry: %+v", msg)
		}
	}
	if string(got) != "recovered" {
		t.Fatalf("expected payload recovered, got %q", got)
	}
	if executor.calls != 2 {
		t.Fatalf("expected 2 attempts across accounts, got %d", executor.calls)
	}
}

func TestStreamIdleTimeout_TerminalErrorEventsPreserveCommittedStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name      string
		writeErr  func(c *gin.Context, errMsg *bridgeinterfaces.ErrorMessage)
		checkBody func(t *testing.T, body string)
	}{
		{
			name: "claude",
			writeErr: func(c *gin.Context, errMsg *bridgeinterfaces.ErrorMessage) {
				status, body := FormatErrorMessage(ErrorFormatClaude, errMsg)
				c.Status(status)
				_, _ = fmt.Fprintf(c.Writer, "event: error\ndata: %s\n\n", body)
			},
			checkBody: func(t *testing.T, body string) {
				if !strings.Contains(body, "event: error\n") || !strings.Contains(body, "timeout_error") {
					t.Fatalf("unexpected claude terminal error event: %q", body)
				}
			},
		},
		{
			name: "openai-chat",
			writeErr: func(c *gin.Context, errMsg *bridgeinterfaces.ErrorMessage) {
				_, body := FormatErrorMessage(ErrorFormatOpenAI, errMsg)
				_, _ = fmt.Fprintf(c.Writer, "data: %s\n\n", body)
			},
			checkBody: func(t *testing.T, body string) {
				if !strings.Contains(body, `data: {"error":`) || !strings.Contains(body, "idle timeout") {
					t.Fatalf("unexpected openai chat terminal error event: %q", body)
				}
			},
		},
		{
			name: "openai-responses",
			writeErr: func(c *gin.Context, errMsg *bridgeinterfaces.ErrorMessage) {
				chunk := BuildOpenAIResponsesStreamErrorChunk(errMsg.StatusCode, errMsg.Error.Error(), 0)
				_, _ = fmt.Fprintf(c.Writer, "event: error\ndata: %s\n\n", chunk)
			},
			checkBody: func(t *testing.T, body string) {
				if !strings.Contains(body, "event: error\n") || !strings.Contains(body, "idle timeout") {
					t.Fatalf("unexpected openai responses terminal error event: %q", body)
				}
			},
		},
		{
			name: "gemini",
			writeErr: func(c *gin.Context, errMsg *bridgeinterfaces.ErrorMessage) {
				_, body := FormatErrorMessage(ErrorFormatGemini, errMsg)
				_, _ = fmt.Fprintf(c.Writer, "event: error\ndata: %s\n\n", body)
			},
			checkBody: func(t *testing.T, body string) {
				if !strings.Contains(body, "event: error\n") || !strings.Contains(body, "DEADLINE_EXCEEDED") {
					t.Fatalf("unexpected gemini terminal error event: %q", body)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/stream", nil)
			c.Writer.Header().Set("Content-Type", "text/event-stream")
			c.Writer.WriteHeader(http.StatusOK)
			_, _ = c.Writer.WriteString("data: {\"partial\":true}\n\n")
			rec.Flush()

			data := make(chan []byte)
			errs := make(chan *bridgeinterfaces.ErrorMessage, 1)
			msg := streamErrorMessageFromErr(testIdleTimeoutErr{})
			if msg.StatusCode != http.StatusGatewayTimeout {
				t.Fatalf("streamErrorMessageFromErr status = %d, want 504", msg.StatusCode)
			}
			errs <- msg
			close(data)
			close(errs)

			h := NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, nil)
			h.ForwardStream(c, rec, func(error) {}, data, errs, StreamForwardOptions{
				WriteTerminalError: func(errMsg *bridgeinterfaces.ErrorMessage) {
					tc.writeErr(c, errMsg)
				},
			})

			if rec.Code != http.StatusOK {
				t.Fatalf("committed HTTP status changed: got %d, want 200", rec.Code)
			}
			body := rec.Body.String()
			tc.checkBody(t, body)
			if strings.Contains(body, "[DONE]") {
				t.Fatalf("unexpected [DONE] after idle timeout: %q", body)
			}
			if idx := strings.LastIndex(body, "data: "); idx >= 0 {
				rawJSON := strings.TrimSpace(body[idx+len("data: "):])
				if !json.Valid([]byte(rawJSON)) {
					t.Fatalf("terminal error data is not valid JSON: %q", rawJSON)
				}
			}
		})
	}
}
