package executor

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	"github.com/tidwall/gjson"
)

func TestCodexIncrementalRotatesConnectionAtMaxTurns(t *testing.T) {
	upstream := newIncUpstream(t,
		[]string{incReplyText1},
		[]string{incReplyText2},
		[]string{incReplyText3},
		[]string{incReplyText1},
	)
	exec, pool := newIncExecutor(t, config.CodexUpstreamIncrementalConfig{
		Mode:         "on",
		ConnMaxTurns: 2,
	})
	auth := upstream.auth()

	messages := []string{`{"role":"system","content":"be brief"}`, `{"role":"user","content":"turn 1"}`}
	t1 := runChatTurn(t, exec, auth, messages)
	messages = append(messages, t1.message(), `{"role":"user","content":"turn 2"}`)
	t2 := runChatTurn(t, exec, auth, messages)
	messages = append(messages, t2.message(), `{"role":"user","content":"turn 3"}`)
	t3 := runChatTurn(t, exec, auth, messages)
	messages = append(messages, t3.message(), `{"role":"user","content":"turn 4"}`)
	t4 := runChatTurn(t, exec, auth, messages)

	if t4.content != "Checking." {
		t.Fatalf("turn 4 content = %q, want Checking.", t4.content)
	}
	msgs := upstream.websocketMessages()
	if conns, wsCount, httpCount := upstream.counts(); conns != 2 || wsCount != 4 || httpCount != 0 {
		t.Fatalf("conns=%d ws=%d http=%d, want 2 connections across 4 turns", conns, wsCount, httpCount)
	}
	if msgs[0].conn != 1 || msgs[1].conn != 1 || msgs[2].conn != 1 {
		t.Fatalf("turns 1..3 should share conn 1, got conns [%d,%d,%d]", msgs[0].conn, msgs[1].conn, msgs[2].conn)
	}
	if !gjson.Get(msgs[1].raw, "previous_response_id").Exists() || !gjson.Get(msgs[2].raw, "previous_response_id").Exists() {
		t.Fatalf("turns 2..3 must go as increments: %+v", msgs[1:3])
	}
	if msgs[3].conn != 2 || gjson.Get(msgs[3].raw, "previous_response_id").Exists() {
		t.Fatalf("turn 4 = conn %d raw=%s, want fresh conn 2 in full after ConnMaxTurns=2", msgs[3].conn, msgs[3].raw)
	}
	if got := pool.stats.byMode["on"]; got == nil || got.reasons["connection_max_turns"] != 1 {
		t.Fatalf("stats = %+v, want connection_max_turns=1", got)
	}
}

func TestCodexIncrementalConnEffectiveMaxAgeAndPrune(t *testing.T) {
	limit := 8 * time.Minute
	minSeen, maxSeen := limit, time.Duration(0)
	for serial := uint64(1); serial <= 20; serial++ {
		c := &codexIncrementalConn{serial: serial}
		eff := c.effectiveMaxAge(limit)
		if eff < (limit*90)/100 || eff > limit {
			t.Fatalf("serial=%d effectiveMaxAge=%s outside [90%%,100%%] of %s", serial, eff, limit)
		}
		if eff < minSeen {
			minSeen = eff
		}
		if eff > maxSeen {
			maxSeen = eff
		}
	}
	if minSeen == maxSeen {
		t.Fatalf("expected deterministic jitter spread, got constant %s", minSeen)
	}

	pool, clock := newTestIncrementalPool()
	limits := codexIncrementalLimits{
		idleTimeout:  30 * time.Minute,
		maxConns:     4,
		maxConnsAuth: 2,
		connMaxAge:   5 * time.Minute,
		connMaxTurns: 20,
	}
	req := mustParseIncremental(t, incBody(incDeveloper, incUser1))
	chain, _, _ := pool.acquire("conv-age", "", "auth-a", req, limits)
	if !pool.reserveConn(chain, limits) {
		t.Fatal("reserveConn refused")
	}
	conn := &codexIncrementalConn{
		serial:    11, // 11 % 11 == 0 -> exact 5m cap
		identity:  codexIncrementalConnIdentity{authID: "auth-a"},
		createdAt: clock.now,
		done:      make(chan struct{}),
	}
	conn.lastSeen.Store(clock.now.UnixNano())
	pool.attachConn(chain, conn)
	completeTurn(t, pool, chain, req)

	clock.now = clock.now.Add(4 * time.Minute)
	pool.sweep(limits)
	if conn.isClosed() {
		t.Fatal("idle connection retired before max age")
	}

	clock.now = clock.now.Add(2 * time.Minute)
	pool.sweep(limits)
	if !conn.isClosed() {
		t.Fatal("idle connection was not proactively retired after exceeding max age")
	}
	if size := pool.size(); size.conns != 0 {
		t.Fatalf("conns after sweep = %d, want 0", size.conns)
	}
}

func TestCodexIncrementalMidStreamCloseReturnsRetryable502(t *testing.T) {
	runCase := func(t *testing.T, closeCode int, onReused bool) {
		t.Helper()
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !websocket.IsWebSocketUpgrade(r) {
				http.Error(w, "unexpected http", http.StatusBadRequest)
				return
			}
			conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
				n := calls.Add(1)
				if !onReused || n == 2 {
					_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"resp_cut","object":"response","status":"in_progress","output":[]}}`))
					_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(closeCode, ""), time.Now().Add(time.Second))
					return
				}
				_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"resp_1","object":"response","status":"in_progress","output":[]}}`))
				_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.output_item.done","output_index":0,"item":`+incReplyText1+`}`))
				_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"resp_1","object":"response","status":"completed","output":[`+incReplyText1+`]}}`))
			}
		}))
		defer server.Close()

		exec, _ := newIncExecutor(t, config.CodexUpstreamIncrementalConfig{Mode: "on"})
		auth := &cliproxyauth.Auth{
			ID:         "codex-close-auth",
			Provider:   "codex",
			Status:     cliproxyauth.StatusActive,
			Attributes: map[string]string{"base_url": server.URL + "/backend-api/codex"},
			Metadata:   map[string]any{"access_token": "token", "account_id": "account-1"},
		}

		format := sdktranslator.FromString("openai-response")
		if onReused {
			first := runResponsesTurn(t, exec, incCtx(), auth, cliproxyexecutor.Options{}, responsesBody(incResponsesUser1))
			echoed := []string{incResponsesUser1}
			for _, item := range first.Get("response.output").Array() {
				echoed = append(echoed, item.Raw)
			}
			gin.SetMode(gin.TestMode)
			ginCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx := context.WithValue(incCtx(), util.ContextKeyGin, ginCtx)
			stream, err := exec.ExecuteStream(ctx, auth, cliproxyexecutor.Request{
				Model:   "gpt-5.4",
				Payload: []byte(responsesBody(append(echoed, incResponsesUser2)...)),
				Format:  format,
			}, cliproxyexecutor.Options{SourceFormat: format, Stream: true})
			if err != nil {
				t.Fatalf("second ExecuteStream() error = %v", err)
			}
			var gotErr error
			for chunk := range stream.Chunks {
				if chunk.Err != nil {
					gotErr = chunk.Err
				}
			}
			assertNormalizedClose502(t, gotErr, true)
			rec := codexIncrementalRecordFromContext(ginCtx)
			if rec == nil || rec["conn_reused"] != true {
				t.Fatalf("record = %+v, want conn_reused=true", rec)
			}
			return
		}

		stream, err := exec.ExecuteStream(incCtx(), auth, cliproxyexecutor.Request{
			Model:   "gpt-5.4",
			Payload: []byte(responsesBody(incResponsesUser1)),
			Format:  format,
		}, cliproxyexecutor.Options{SourceFormat: format, Stream: true})
		if err != nil {
			t.Fatalf("first ExecuteStream() error = %v", err)
		}
		var gotErr error
		for chunk := range stream.Chunks {
			if chunk.Err != nil {
				gotErr = chunk.Err
			}
		}
		assertNormalizedClose502(t, gotErr, false)
	}

	t.Run("reused_close_1000", func(t *testing.T) { runCase(t, websocket.CloseNormalClosure, true) })
	t.Run("reused_close_1012", func(t *testing.T) { runCase(t, websocket.CloseServiceRestart, true) })
	t.Run("fresh_close_1000_no_same_auth_retry", func(t *testing.T) { runCase(t, websocket.CloseNormalClosure, false) })
}

func assertNormalizedClose502(t *testing.T, err error, wantSameAuth bool) {
	t.Helper()
	if err == nil {
		t.Fatal("expected stream error, got nil")
	}
	var authErr *cliproxyauth.Error
	if !errors.As(err, &authErr) || authErr == nil {
		t.Fatalf("err %T (%v) does not unwrap to *cliproxyauth.Error", err, err)
	}
	if authErr.HTTPStatus != http.StatusBadGateway || authErr.Code != "response_stream_incomplete" || !authErr.Retryable {
		t.Fatalf("authErr = %+v, want 502 response_stream_incomplete Retryable=true", authErr)
	}
	if !strings.Contains(authErr.Message, "websocket: close") {
		t.Fatalf("authErr.Message = %q, want underlying close code preserved", authErr.Message)
	}
	type sameAuthRetryer interface {
		RetrySameAuthOnce() bool
	}
	var retryer sameAuthRetryer
	gotSameAuth := errors.As(err, &retryer) && retryer.RetrySameAuthOnce()
	if gotSameAuth != wantSameAuth {
		t.Fatalf("RetrySameAuthOnce() = %t, want %t", gotSameAuth, wantSameAuth)
	}
}

func TestNormalizeCodexIncrementalStreamErrPreservesContextCancel(t *testing.T) {
	turn := &codexIncrementalTurn{conn: &codexIncrementalConn{serial: 1}, connReused: true}
	if got := normalizeCodexIncrementalStreamErr(turn, context.Canceled); !errors.Is(got, context.Canceled) {
		t.Fatalf("context.Canceled altered to %v", got)
	}
	if got := normalizeCodexIncrementalStreamErr(turn, context.DeadlineExceeded); !errors.Is(got, context.DeadlineExceeded) {
		t.Fatalf("context.DeadlineExceeded altered to %v", got)
	}
}

func TestCodexIncrementalForceFreshTransportSkipsWebsocket(t *testing.T) {
	upstream := newIncUpstream(t, []string{incReplyText1})
	exec, pool := newIncExecutor(t, config.CodexUpstreamIncrementalConfig{Mode: "on"})
	opts := cliproxyexecutor.Options{
		Metadata: map[string]any{cliproxyexecutor.ForceFreshTransportMetadataKey: true},
	}
	turn := runChatTurnIn(t, exec, incCtx(), upstream.auth(), opts, []string{`{"role":"user","content":"retry over http"}`})
	if turn.content != "Checking." {
		t.Fatalf("turn = %+v", turn)
	}
	if conns, wsCount, httpCount := upstream.counts(); conns != 0 || wsCount != 0 || httpCount != 1 {
		t.Fatalf("conns=%d ws=%d http=%d, want direct HTTP retry without opening websocket", conns, wsCount, httpCount)
	}
	if got := pool.stats.byMode["on"]; got == nil || got.reasons["retry_force_http"] != 1 {
		t.Fatalf("stats = %+v, want reason retry_force_http=1", got)
	}
}
