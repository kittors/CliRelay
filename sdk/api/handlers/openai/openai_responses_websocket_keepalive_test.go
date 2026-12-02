package openai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
	"github.com/tidwall/gjson"
)

type wsBlockingExecutor struct {
	provider string
	started  chan struct{}
	release  chan struct{}
	canceled chan struct{}
}

func (e *wsBlockingExecutor) Identifier() string { return e.provider }

func (e *wsBlockingExecutor) Execute(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (coreexecutor.Response, error) {
	return coreexecutor.Response{}, errors.New("not used")
}

func (e *wsBlockingExecutor) ExecuteStream(ctx context.Context, _ *coreauth.Auth, _ coreexecutor.Request, _ coreexecutor.Options) (*coreexecutor.StreamResult, error) {
	select {
	case e.started <- struct{}{}:
	default:
	}
	chunks := make(chan coreexecutor.StreamChunk, 2)
	go func() {
		defer close(chunks)
		select {
		case <-e.release:
			chunks <- coreexecutor.StreamChunk{Payload: []byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_slow_ok\",\"output\":[]}}\n\n")}
		case <-ctx.Done():
			select {
			case e.canceled <- struct{}{}:
			default:
			}
			chunks <- coreexecutor.StreamChunk{Err: ctx.Err()}
		}
	}()
	return &coreexecutor.StreamResult{Chunks: chunks}, nil
}

func (e *wsBlockingExecutor) Refresh(_ context.Context, auth *coreauth.Auth) (*coreauth.Auth, error) {
	return auth, nil
}

func (e *wsBlockingExecutor) CountTokens(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (coreexecutor.Response, error) {
	return coreexecutor.Response{}, errors.New("not used")
}

func (e *wsBlockingExecutor) HttpRequest(context.Context, *coreauth.Auth, *http.Request) (*http.Response, error) {
	return nil, errors.New("not used")
}

func newWSBlockingServer(t *testing.T, exec coreauth.ProviderExecutor, cfg *sdkconfig.SDKConfig, authIDs []string, model string) (string, chan struct{}) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(exec)
	for _, id := range authIDs {
		auth := &coreauth.Auth{ID: id, Provider: exec.Identifier(), Status: coreauth.StatusActive}
		if _, err := manager.Register(context.Background(), auth); err != nil {
			t.Fatalf("register %s: %v", id, err)
		}
		registry.GetGlobalRegistry().RegisterClient(id, exec.Identifier(), []*registry.ModelInfo{{ID: model}})
		authID := id
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(authID) })
	}
	if cfg == nil {
		cfg = &sdkconfig.SDKConfig{}
	}
	h := NewOpenAIResponsesAPIHandler(handlers.NewBaseAPIHandlers(cfg, manager))
	done := make(chan struct{}, 4)
	engine := gin.New()
	engine.GET("/v1/responses", func(c *gin.Context) {
		h.ResponsesWebsocket(c)
		done <- struct{}{}
	})
	srv := httptest.NewServer(engine)
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/responses", done
}

// During a long in-flight turn, the server must keep reading control frames so
// client Ping frames receive timely Pong replies instead of timing out the
// socket.
func TestResponsesWebsocketRepliesToClientPingDuringLongTurn(t *testing.T) {
	provider := wsPinName(t, "codex")
	model := wsPinName(t, "model")
	exec := &wsBlockingExecutor{
		provider: provider,
		started:  make(chan struct{}, 1),
		release:  make(chan struct{}),
		canceled: make(chan struct{}, 1),
	}
	url, handlerDone := newWSBlockingServer(t, exec, nil, []string{wsPinName(t, "auth")}, model)

	conn, resp, err := (&websocket.Dialer{HandshakeTimeout: 5 * time.Second}).Dial(url, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	pongs := make(chan string, 4)
	conn.SetPongHandler(func(appData string) error {
		pongs <- appData
		return nil
	})
	// Client reader pumps control frames and collects turn replies.
	replies := make(chan []byte, 4)
	go func() {
		for {
			_, msg, errRead := conn.ReadMessage()
			if errRead != nil {
				close(replies)
				return
			}
			replies <- msg
		}
	}()

	if err := conn.WriteMessage(websocket.TextMessage, []byte(wsPinCreate(model))); err != nil {
		t.Fatalf("send turn: %v", err)
	}
	select {
	case <-exec.started:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream turn did not start")
	}

	// Send three Pings while the upstream turn is still blocked; each must draw
	// a Pong immediately without waiting for the turn to finish.
	for _, token := range []string{"p1", "p2", "p3"} {
		if err := conn.WriteControl(websocket.PingMessage, []byte(token), time.Now().Add(time.Second)); err != nil {
			t.Fatalf("write ping %s: %v", token, err)
		}
		select {
		case got := <-pongs:
			if got != token {
				t.Fatalf("pong payload = %q, want %q", got, token)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for pong %s while turn was in flight", token)
		}
	}

	close(exec.release)
	select {
	case reply := <-replies:
		if gjson.GetBytes(reply, "type").String() != "response.completed" {
			t.Fatalf("reply = %s, want response.completed", reply)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for response.completed")
	}

	_ = conn.Close()
	select {
	case <-handlerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("websocket handler did not exit after close")
	}
}

// Idle connections must receive periodic server Ping frames so edge proxies
// (e.g. Cloudflare ~125s idle timeout) do not sever the socket.
func TestResponsesWebsocketSendsPeriodicServerPings(t *testing.T) {
	prev := responsesWebsocketPingIntervalOverride
	responsesWebsocketPingIntervalOverride = 40 * time.Millisecond
	t.Cleanup(func() { responsesWebsocketPingIntervalOverride = prev })

	provider := wsPinName(t, "codex")
	model := wsPinName(t, "model")
	exec := &wsBlockingExecutor{
		provider: provider,
		started:  make(chan struct{}, 1),
		release:  make(chan struct{}),
		canceled: make(chan struct{}, 1),
	}
	url, handlerDone := newWSBlockingServer(t, exec, nil, []string{wsPinName(t, "auth")}, model)

	conn, resp, err := (&websocket.Dialer{HandshakeTimeout: 5 * time.Second}).Dial(url, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	var pingCount atomic.Int32
	pingReceived := make(chan struct{}, 8)
	conn.SetPingHandler(func(appData string) error {
		pingCount.Add(1)
		select {
		case pingReceived <- struct{}{}:
		default:
		}
		return conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(time.Second))
	})
	go func() {
		for {
			if _, _, errRead := conn.ReadMessage(); errRead != nil {
				return
			}
		}
	}()

	deadline := time.After(2 * time.Second)
	for pingCount.Load() < 2 {
		select {
		case <-pingReceived:
		case <-deadline:
			t.Fatalf("received %d server pings, want at least 2", pingCount.Load())
		}
	}

	_ = conn.Close()
	select {
	case <-handlerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("websocket handler did not exit after close")
	}
}

// Closing the websocket during an in-flight turn must cancel the upstream
// request promptly instead of waiting for the next outbound delta to fail with
// broken pipe.
func TestResponsesWebsocketCancelsInFlightTurnOnClientClose(t *testing.T) {
	provider := wsPinName(t, "codex")
	model := wsPinName(t, "model")
	exec := &wsBlockingExecutor{
		provider: provider,
		started:  make(chan struct{}, 1),
		release:  make(chan struct{}),
		canceled: make(chan struct{}, 1),
	}
	url, handlerDone := newWSBlockingServer(t, exec, nil, []string{wsPinName(t, "auth")}, model)

	conn, resp, err := (&websocket.Dialer{HandshakeTimeout: 5 * time.Second}).Dial(url, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, []byte(wsPinCreate(model))); err != nil {
		t.Fatalf("send turn: %v", err)
	}
	select {
	case <-exec.started:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream turn did not start")
	}

	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, "client gone"), time.Now().Add(time.Second))
	_ = conn.Close()

	select {
	case <-exec.canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream turn context was not cancelled after client close")
	}
	select {
	case <-handlerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("websocket handler did not exit after client close")
	}
}

type wsOverloadFailoverExecutor struct {
	provider string
	mu       sync.Mutex
	calls    []string
}

func (e *wsOverloadFailoverExecutor) Identifier() string { return e.provider }

func (e *wsOverloadFailoverExecutor) Execute(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (coreexecutor.Response, error) {
	return coreexecutor.Response{}, errors.New("not used")
}

func (e *wsOverloadFailoverExecutor) ExecuteStream(_ context.Context, auth *coreauth.Auth, _ coreexecutor.Request, _ coreexecutor.Options) (*coreexecutor.StreamResult, error) {
	e.mu.Lock()
	e.calls = append(e.calls, auth.ID)
	call := len(e.calls)
	e.mu.Unlock()

	ch := make(chan coreexecutor.StreamChunk, 5)
	if call == 1 {
		// Mirror ChatGPT's real failure pattern: preamble shells followed by
		// server_is_overloaded before any output tokens.
		ch <- coreexecutor.StreamChunk{Payload: []byte("event: codex.rate_limits\ndata: {\"type\":\"codex.rate_limits\"}\n\n")}
		ch <- coreexecutor.StreamChunk{Payload: []byte("event: codex.response.metadata\ndata: {\"type\":\"codex.response.metadata\"}\n\n")}
		ch <- coreexecutor.StreamChunk{Payload: []byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_overloaded\"}}\n\n")}
		ch <- coreexecutor.StreamChunk{Payload: []byte("event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"error\":{\"code\":\"server_is_overloaded\",\"message\":\"overloaded\"}}}\n\n")}
		ch <- coreexecutor.StreamChunk{Err: &coreauth.Error{Code: "server_is_overloaded", Message: "overloaded", HTTPStatus: http.StatusBadGateway}}
		close(ch)
		return &coreexecutor.StreamResult{Chunks: ch}, nil
	}
	ch <- coreexecutor.StreamChunk{Payload: []byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_healthy\"}}\n\n")}
	ch <- coreexecutor.StreamChunk{Payload: []byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n")}
	ch <- coreexecutor.StreamChunk{Payload: []byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_healthy\",\"output\":[]}}\n\n")}
	close(ch)
	return &coreexecutor.StreamResult{Chunks: ch}, nil
}

func (e *wsOverloadFailoverExecutor) Refresh(_ context.Context, auth *coreauth.Auth) (*coreauth.Auth, error) {
	return auth, nil
}

func (e *wsOverloadFailoverExecutor) CountTokens(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (coreexecutor.Response, error) {
	return coreexecutor.Response{}, errors.New("not used")
}

func (e *wsOverloadFailoverExecutor) HttpRequest(context.Context, *coreauth.Auth, *http.Request) (*http.Response, error) {
	return nil, errors.New("not used")
}

// A downstream WebSocket turn that receives only zero-content preamble events
// before server_is_overloaded must fail over silently to a healthy account
// without leaking duplicate response.created or error frames to the client.
func TestResponsesWebsocketFailsOverSilentlyAfterPreambleOverload(t *testing.T) {
	provider := wsPinName(t, "codex")
	model := wsPinName(t, "model")
	exec := &wsOverloadFailoverExecutor{provider: provider}
	url, handlerDone := newWSBlockingServer(
		t,
		exec,
		nil,
		[]string{wsPinName(t, "auth-a"), wsPinName(t, "auth-b")},
		model,
	)

	conn, resp, err := (&websocket.Dialer{HandshakeTimeout: 5 * time.Second}).Dial(url, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if err := conn.WriteMessage(websocket.TextMessage, []byte(wsPinCreate(model))); err != nil {
		t.Fatalf("send turn: %v", err)
	}

	var events []string
	for {
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, msg, errRead := conn.ReadMessage()
		if errRead != nil {
			t.Fatalf("read turn event: %v (events so far: %v)", errRead, events)
		}
		evType := gjson.GetBytes(msg, "type").String()
		events = append(events, evType)
		if evType == "response.created" && gjson.GetBytes(msg, "response.id").String() != "resp_healthy" {
			t.Fatalf("leaked failed attempt response.created: %s", msg)
		}
		if evType == "error" || evType == "response.failed" {
			t.Fatalf("unexpected error frame reached client: %s", msg)
		}
		if evType == "response.completed" {
			break
		}
	}
	if got := strings.Join(events, ","); got != "response.created,response.output_text.delta,response.completed" {
		t.Fatalf("events = %s, want single clean healthy turn", got)
	}
	exec.mu.Lock()
	calls := append([]string(nil), exec.calls...)
	exec.mu.Unlock()
	if len(calls) != 2 || calls[0] == calls[1] {
		t.Fatalf("calls = %v, want failover across two distinct accounts", calls)
	}

	_ = conn.Close()
	select {
	case <-handlerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("websocket handler did not exit after close")
	}
}
