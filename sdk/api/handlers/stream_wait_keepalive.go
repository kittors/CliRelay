package handlers

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
)

// sseKeepAliveComment is the heartbeat ForwardStream sends by default; waits
// before the stream has started send the same one.
const sseKeepAliveComment = ": keep-alive\n\n"

// streamStartWaits keeps a streaming client informed while the stream is still
// starting — covering both cooling-account waits and slow upstream request
// uploads / response-header waits (e.g. multi-MB requests behind a ~125s edge
// proxy read timeout).
//
// The trade-off: as long as nothing has been written, a request that finally
// fails can still answer with its real status and Retry-After header; once a
// keep-alive has gone out, the response is committed to 200 and a failure can
// only be reported as the protocol's in-stream error event. So the start stays
// silent for up to one keep-alive interval, and only a longer wait commits the
// response and sends the same heartbeat ForwardStream sends, at the same
// interval. Short waits keep the exact error; long ones keep the connection.
//
// Only SSE responses get heartbeats: not the Gemini non-SSE stream (alt set),
// not a downstream websocket, and nothing when keep-alives are switched off.
// Once StartStreamWithAuthManager hands the stream to the protocol handler,
// handOver stops the start-phase ticker synchronously before ForwardStream
// takes ownership of the writer.
type streamStartWaits struct {
	h        *BaseAPIHandler
	c        *gin.Context
	flusher  http.Flusher
	interval time.Duration

	mu         sync.Mutex
	handedOver bool
	committed  bool
	stop       chan struct{}
	done       chan struct{}
	stopOnce   sync.Once
}

// startStreamWaits prepares ctx for a streaming request: every scheduling pass
// shares one busy-wait budget, and an SSE start-phase heartbeat covers both
// cooling waits and slow upstream stream setup until handOver is called.
func (h *BaseAPIHandler) startStreamWaits(ctx context.Context, alt string) (context.Context, *streamStartWaits) {
	w := &streamStartWaits{h: h}
	if c := ginContextFrom(ctx); c != nil && alt == "" && !coreexecutor.DownstreamWebsocket(ctx) {
		if flusher, ok := c.Writer.(http.Flusher); ok {
			if interval := StreamingKeepAliveInterval(h.Cfg); interval > 0 {
				w.c, w.flusher, w.interval = c, flusher, interval
				w.stop = make(chan struct{})
				w.done = make(chan struct{})
				go w.run(ctx, w.stop, w.done)
			}
		}
	}
	ctx = coreauth.WithRetryWaitBudget(ctx)
	return coreauth.WithRetryWaiter(ctx, w.wait), w
}

// handOver ends the tracker's part synchronously: once it returns, no start
// heartbeat will touch the writer again. Safe to call more than once.
// It reports whether the response was already committed by a heartbeat.
func (w *streamStartWaits) handOver() bool {
	w.mu.Lock()
	w.handedOver = true
	w.mu.Unlock()
	if w.stop != nil {
		w.stopOnce.Do(func() { close(w.stop) })
	}
	if w.done != nil {
		<-w.done
	}
	w.mu.Lock()
	committed := w.committed
	w.mu.Unlock()
	return committed
}

func (w *streamStartWaits) run(ctx context.Context, stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.emitHeartbeat()
		}
	}
}

func (w *streamStartWaits) emitHeartbeat() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.c == nil || w.handedOver {
		return
	}
	if !w.committed {
		PrepareStreamingResponse(w.c)
		w.committed = true
	}
	_, _ = w.c.Writer.Write([]byte(sseKeepAliveComment))
	w.flusher.Flush()
}

func (w *streamStartWaits) wait(ctx context.Context, wait time.Duration) error {
	w.note(ctx, wait)
	return sleepContext(ctx, wait)
}

// note records the wait in the request log, next to the attempts around it.
func (w *streamStartWaits) note(ctx context.Context, wait time.Duration) {
	if w.h == nil || w.h.Cfg == nil || !w.h.Cfg.RequestLog {
		return
	}
	appendAPIResponse(ginContextFrom(ctx), []byte(fmt.Sprintf(
		"[retry wait] every account that can take this request is cooling down; waiting %s for the soonest to recover",
		wait.Round(100*time.Millisecond),
	)))
}

// failedAfterCommit delivers a start failure as an in-stream error: a
// heartbeat already committed the response, so the protocol handler must
// write its terminal error event instead of a JSON error with a status code.
func failedAfterCommit(msg *StreamErrorMessage) (<-chan []byte, http.Header, <-chan *StreamErrorMessage, *StreamErrorMessage) {
	dataChan := make(chan []byte)
	close(dataChan)
	errChan := make(chan *StreamErrorMessage, 1)
	errChan <- msg
	close(errChan)
	return dataChan, nil, errChan, nil
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
