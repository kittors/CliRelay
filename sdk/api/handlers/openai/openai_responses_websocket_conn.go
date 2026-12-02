package openai

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	// wsControlWriteTimeout bounds control frames (Ping/Close) so a half-open
	// TCP socket cannot stall the keepalive loop or shutdown path.
	wsControlWriteTimeout = 5 * time.Second

	// wsDataWriteTimeout bounds outbound text frames to a stalled client.
	wsDataWriteTimeout = 30 * time.Second

	// wsMaxPendingMessages bounds pipelined client messages queued while a turn
	// is still streaming, preventing unbounded memory growth if a client floods
	// frames before reading replies.
	wsMaxPendingMessages = 16
)

// responsesWebsocketPingIntervalOverride lets tests shorten the server-to-client
// Ping interval without changing StreamingKeepAliveInterval globally.
var responsesWebsocketPingIntervalOverride time.Duration

var (
	errResponsesWebsocketIdleTimeout  = errors.New("responses websocket: idle timeout")
	errResponsesWebsocketPendingLimit = errors.New("responses websocket: too many pipelined messages")
)

type wsIncomingMessage struct {
	msgType int
	payload []byte
}

// responsesWebsocketConn owns the gorilla/websocket connection for one
// /v1/responses session.
//
// gorilla/websocket requires two invariants that a single request/response loop
// violates during long turns:
//  1. A reader must stay active continuously so client Ping frames are answered
//     with Pong and peer Close frames are observed immediately rather than
//     discovered later as "write: broken pipe".
//  2. All writes (text frames, periodic server Ping keepalives, Close frames)
//     must be serialized, especially when permessage-deflate is negotiated.
type responsesWebsocketConn struct {
	raw          *websocket.Conn
	maxMessage   int64
	pingInterval time.Duration

	ctx    context.Context
	cancel context.CancelFunc

	writeMu sync.Mutex

	mu      sync.Mutex
	queue   []wsIncomingMessage
	readErr error
	pingErr error

	notify    chan struct{}
	readDone  chan struct{}
	pingDone  chan struct{}
	closeOnce sync.Once
}

func newResponsesWebsocketConn(parentCtx context.Context, raw *websocket.Conn, maxMessage int64, pingInterval time.Duration) *responsesWebsocketConn {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	c := &responsesWebsocketConn{
		raw:          raw,
		maxMessage:   maxMessage,
		pingInterval: pingInterval,
		ctx:          ctx,
		cancel:       cancel,
		notify:       make(chan struct{}, 1),
		readDone:     make(chan struct{}),
		pingDone:     make(chan struct{}),
	}
	go c.readLoop()
	if pingInterval > 0 {
		go c.pingLoop()
	} else {
		close(c.pingDone)
	}
	return c
}

// Context is cancelled as soon as the parent request context ends, the peer
// closes/errors on read, or a keepalive ping write fails.
func (c *responsesWebsocketConn) Context() context.Context {
	return c.ctx
}

// ReadErr returns the terminal read or ping error observed on the socket, if any.
func (c *responsesWebsocketConn) ReadErr() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.readErr != nil {
		return c.readErr
	}
	return c.pingErr
}

func (c *responsesWebsocketConn) readLoop() {
	defer close(c.readDone)
	for {
		msgType, payload, err := c.readOneMessage()
		if err != nil {
			if errors.Is(err, websocket.ErrReadLimit) {
				_ = c.WriteClose(websocket.CloseMessageTooBig, "")
			}
			c.finishRead(err)
			return
		}
		if !c.enqueue(wsIncomingMessage{msgType: msgType, payload: payload}) {
			_ = c.WriteClose(websocket.ClosePolicyViolation, "too many pending messages")
			c.finishRead(errResponsesWebsocketPendingLimit)
			return
		}
	}
}

// readOneMessage mirrors readResponsesWebsocketMessage while deferring the
// CloseMessageTooBig control frame to the serialized WriteClose path.
func (c *responsesWebsocketConn) readOneMessage() (int, []byte, error) {
	msgType, reader, err := c.raw.NextReader()
	if err != nil {
		return msgType, nil, err
	}
	if c.maxMessage > 0 {
		payload, errRead := io.ReadAll(io.LimitReader(reader, c.maxMessage+1))
		if int64(len(payload)) > c.maxMessage {
			return msgType, nil, websocket.ErrReadLimit
		}
		return msgType, payload, errRead
	}
	payload, errRead := io.ReadAll(reader)
	return msgType, payload, errRead
}

func (c *responsesWebsocketConn) pingLoop() {
	defer close(c.pingDone)
	ticker := time.NewTicker(c.pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			if err := c.writePing(); err != nil {
				c.mu.Lock()
				if c.pingErr == nil {
					c.pingErr = err
				}
				c.mu.Unlock()
				c.signalNotify()
				c.cancel()
				_ = c.raw.Close()
				return
			}
		}
	}
}

func (c *responsesWebsocketConn) enqueue(msg wsIncomingMessage) bool {
	c.mu.Lock()
	if len(c.queue) >= wsMaxPendingMessages {
		c.mu.Unlock()
		return false
	}
	c.queue = append(c.queue, msg)
	c.mu.Unlock()
	c.signalNotify()
	return true
}

func (c *responsesWebsocketConn) finishRead(err error) {
	c.mu.Lock()
	if c.readErr == nil {
		c.readErr = err
	}
	c.mu.Unlock()
	c.signalNotify()
	c.cancel()
}

func (c *responsesWebsocketConn) signalNotify() {
	select {
	case c.notify <- struct{}{}:
	default:
	}
}

// NextMessage waits for the next client message between turns, enforcing
// idleTimeout only while idle rather than across an active streaming turn.
func (c *responsesWebsocketConn) NextMessage(idleTimeout time.Duration) (int, []byte, error) {
	var idleTimer *time.Timer
	var idleC <-chan time.Time
	if idleTimeout > 0 {
		idleTimer = time.NewTimer(idleTimeout)
		defer idleTimer.Stop()
		idleC = idleTimer.C
	}
	for {
		c.mu.Lock()
		if len(c.queue) > 0 {
			msg := c.queue[0]
			c.queue = c.queue[1:]
			c.mu.Unlock()
			return msg.msgType, msg.payload, nil
		}
		err := c.readErr
		if err == nil {
			err = c.pingErr
		}
		c.mu.Unlock()
		if err != nil {
			return 0, nil, err
		}
		select {
		case <-c.notify:
		case <-idleC:
			return 0, nil, errResponsesWebsocketIdleTimeout
		case <-c.ctx.Done():
			if err := c.ReadErr(); err != nil {
				return 0, nil, err
			}
			return 0, nil, c.ctx.Err()
		}
	}
}

func (c *responsesWebsocketConn) WriteText(payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.raw.SetWriteDeadline(time.Now().Add(wsDataWriteTimeout))
	return c.raw.WriteMessage(websocket.TextMessage, payload)
}

func (c *responsesWebsocketConn) writePing() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.raw.WriteControl(websocket.PingMessage, nil, time.Now().Add(wsControlWriteTimeout))
}

func (c *responsesWebsocketConn) WriteClose(code int, reason string) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	msg := websocket.FormatCloseMessage(code, reason)
	return c.raw.WriteControl(websocket.CloseMessage, msg, time.Now().Add(wsControlWriteTimeout))
}

func (c *responsesWebsocketConn) Close() error {
	var closeErr error
	c.closeOnce.Do(func() {
		c.cancel()
		closeErr = c.raw.Close()
		<-c.readDone
		<-c.pingDone
	})
	return closeErr
}
