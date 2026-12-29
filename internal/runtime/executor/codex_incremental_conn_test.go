package executor

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// A reply drained slowly must not stop the connection answering pings: the
// reader that answers them is the same one that queues the reply.
func TestCodexIncrementalConnAnswersPingsWhileTheTurnIsNotRead(t *testing.T) {
	var pongs atomic.Int64
	const messages = 500
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetPongHandler(func(string) error { pongs.Add(1); return nil })
		// The reply follows the request, as on the backend: between turns the
		// connection drops what arrives.
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		clientGone := make(chan struct{})
		go func() {
			defer close(clientGone)
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
			}
		}()
		for i := 0; i < messages; i++ {
			payload := fmt.Sprintf(`{"type":"response.output_text.delta","delta":"%s"}`, strings.Repeat("x", 1024))
			if err := conn.WriteMessage(websocket.TextMessage, []byte(payload)); err != nil {
				return
			}
		}
		for i := 0; i < 20; i++ {
			_ = conn.WriteControl(websocket.PingMessage, []byte("p"), time.Now().Add(time.Second))
			time.Sleep(10 * time.Millisecond)
		}
		<-clientGone
	}))
	defer server.Close()

	auth := &cliproxyauth.Auth{ID: "conn-test", Provider: "codex"}
	conn, resp, err := dialCodexIncrementalConn(context.Background(), &config.Config{}, auth, "ws"+strings.TrimPrefix(server.URL, "http"), codexIncrementalConnIdentity{authID: auth.ID}, http.Header{})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	closeHTTPResponseBody(resp, "test")
	defer conn.close("test_done")
	sink, err := conn.beginTurn()
	if err != nil {
		t.Fatalf("beginTurn: %v", err)
	}
	if err := conn.send(context.Background(), []byte(`{"type":"response.create"}`)); err != nil {
		t.Fatalf("send: %v", err)
	}

	// Nobody reads the turn while the backend pings.
	waitFor(t, func() bool { return pongs.Load() >= 15 }, "pongs while the reply sits unread")

	for i := 0; i < messages; i++ {
		if _, err := sink.next(context.Background(), conn.done); err != nil {
			t.Fatalf("message %d: %v", i, err)
		}
	}
	conn.endTurn(sink)
}

// slowConn takes at most one write every delay, or nothing at all once stuck,
// and honours write deadlines like a socket whose buffer is full.
type slowConn struct {
	net.Conn
	delay    time.Duration
	stuck    atomic.Bool
	deadline atomic.Int64
}

func (c *slowConn) SetWriteDeadline(t time.Time) error {
	c.deadline.Store(t.UnixNano())
	return nil
}

func (c *slowConn) Write(p []byte) (int, error) {
	left := time.Until(time.Unix(0, c.deadline.Load()))
	if c.stuck.Load() || c.delay > left {
		time.Sleep(left)
		return 0, os.ErrDeadlineExceeded
	}
	time.Sleep(c.delay)
	return c.Conn.Write(p)
}

// An upload that keeps moving is not cut off, however long it takes in all;
// one that stops moving is.
func TestCodexIncrementalConnSendWaitsForProgress(t *testing.T) {
	received := make(chan int, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			received <- len(msg)
		}
	}))
	defer server.Close()

	slow := &slowConn{delay: 20 * time.Millisecond}
	dialer := websocket.Dialer{
		WriteBufferSize: codexIncrementalWriteBuffer,
		NetDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			raw, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			slow.Conn = raw
			slow.deadline.Store(time.Now().Add(time.Minute).UnixNano())
			return slow, err
		},
	}
	ws, resp, err := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	closeHTTPResponseBody(resp, "test")
	const stall = 200 * time.Millisecond
	conn := &codexIncrementalConn{ws: ws, writeStall: stall, done: make(chan struct{})}
	defer conn.close("test_done")

	const size = 2 << 20 // 32 frames, 640 ms in all
	started := time.Now()
	if err := conn.send(context.Background(), []byte(strings.Repeat("x", size))); err != nil {
		t.Fatalf("send() = %v, want a slow upload to finish", err)
	}
	if took := time.Since(started); took <= stall {
		t.Fatalf("the upload took %s, too fast to show anything about a %s bound", took, stall)
	}
	if got := <-received; got != size {
		t.Fatalf("server got %d bytes, want %d", got, size)
	}

	slow.stuck.Store(true)
	if err := conn.send(context.Background(), []byte(strings.Repeat("x", size))); err == nil {
		t.Fatal("send() succeeded on a path that takes nothing")
	}
	if !conn.isClosed() {
		t.Fatal("a stalled connection was kept")
	}
}
