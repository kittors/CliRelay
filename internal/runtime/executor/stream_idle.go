package executor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
)

// ErrUpstreamStreamIdleTimeout reports that an upstream HTTP stream stopped
// sending bytes for longer than streaming.idle-timeout-seconds.
var ErrUpstreamStreamIdleTimeout = errors.New("upstream stream idle timeout")

// upstreamStreamIdleTimeoutError exposes HTTP 504 so bootstrap retry treats it
// as retryable while avoiding unwrapping to context.Canceled or
// context.DeadlineExceeded (which downstream handlers map to 499).
type upstreamStreamIdleTimeoutError struct {
	timeout time.Duration
}

func (e upstreamStreamIdleTimeoutError) Error() string {
	return fmt.Sprintf("upstream stream idle timeout after %s", e.timeout)
}

func (e upstreamStreamIdleTimeoutError) StatusCode() int {
	return http.StatusGatewayTimeout
}

func (e upstreamStreamIdleTimeoutError) Is(target error) bool {
	return target == ErrUpstreamStreamIdleTimeout
}

func isUpstreamStreamIdleTimeout(err error) bool {
	return errors.Is(err, ErrUpstreamStreamIdleTimeout)
}

type streamIdleTimer interface {
	Stop() bool
}

var streamIdleAfterFunc = func(d time.Duration, f func()) streamIdleTimer {
	return time.AfterFunc(d, f)
}

type streamIdleAttempt struct {
	timeout time.Duration
	cancel  context.CancelFunc
	owned   bool
}

// newStreamIdleAttempt derives a per-attempt upstream context so firing an
// idle timeout cancels only the stalled upstream HTTP stream and never cancels
// the caller's outer execution context.
func newStreamIdleAttempt(parent context.Context, cfg *config.Config) (context.Context, streamIdleAttempt) {
	if parent == nil {
		parent = context.Background()
	}
	timeout := config.DefaultStreamingIdleTimeout
	if cfg != nil {
		timeout = cfg.Streaming.IdleTimeout()
	}
	if timeout <= 0 {
		return parent, streamIdleAttempt{}
	}
	streamCtx, cancel := context.WithCancel(parent)
	return streamCtx, streamIdleAttempt{
		timeout: timeout,
		cancel:  cancel,
		owned:   true,
	}
}

// Release cancels the derived stream context if ownership has not yet been
// transferred to a wrapped response body.
func (a *streamIdleAttempt) Release() {
	if a.owned && a.cancel != nil {
		a.owned = false
		a.cancel()
	}
}

// Wrap transfers cancellation ownership to a read-idle-guarded response body.
// When idle timeout is disabled (timeout <= 0), rc is returned unchanged.
func (a *streamIdleAttempt) Wrap(rc io.ReadCloser) io.ReadCloser {
	if rc == nil || a.timeout <= 0 || !a.owned {
		return rc
	}
	cancel := a.cancel
	a.owned = false
	return &streamIdleBody{
		rc:         rc,
		cancel:     cancel,
		timeout:    a.timeout,
		timeoutErr: upstreamStreamIdleTimeoutError{timeout: a.timeout},
	}
}

// streamIdleBody arms its idle timer solely while an underlying Read call is
// waiting for upstream bytes. Time spent blocked writing to a slow downstream
// client never counts toward the timeout, and any bytes returned by Read
// (including SSE comments or heartbeats) stop the timer until the next Read.
type streamIdleBody struct {
	rc         io.ReadCloser
	cancel     context.CancelFunc
	timeout    time.Duration
	timeoutErr error

	mu        sync.Mutex
	timer     streamIdleTimer
	gen       uint64
	active    bool
	closed    bool
	timedOut  bool
	closeOnce sync.Once
	closeErr  error
}

func (b *streamIdleBody) Read(p []byte) (int, error) {
	gen, ok := b.arm()
	if !ok {
		if b.isTimedOut() {
			return 0, b.timeoutErr
		}
		return b.rc.Read(p)
	}
	n, err := b.rc.Read(p)
	b.disarm(gen)
	if b.isTimedOut() && (err != nil || n == 0) {
		return n, b.timeoutErr
	}
	return n, err
}

func (b *streamIdleBody) arm() (uint64, bool) {
	b.mu.Lock()
	if b.closed || b.timedOut {
		b.mu.Unlock()
		return 0, false
	}
	b.gen++
	gen := b.gen
	b.active = true
	old := b.timer
	b.timer = nil
	b.mu.Unlock()

	if old != nil {
		old.Stop()
	}

	// Call streamIdleAfterFunc outside b.mu so synchronous fake clocks cannot
	// deadlock when invoking fire(gen) inline.
	t := streamIdleAfterFunc(b.timeout, func() {
		b.fire(gen)
	})

	b.mu.Lock()
	keep := b.active && b.gen == gen && !b.closed && !b.timedOut
	if keep {
		b.timer = t
	}
	b.mu.Unlock()

	if !keep && t != nil {
		t.Stop()
	}
	return gen, keep
}

func (b *streamIdleBody) disarm(gen uint64) {
	b.mu.Lock()
	var t streamIdleTimer
	if b.gen == gen {
		b.active = false
		t = b.timer
		b.timer = nil
	}
	b.mu.Unlock()
	if t != nil {
		t.Stop()
	}
}

func (b *streamIdleBody) fire(gen uint64) {
	b.mu.Lock()
	if !b.active || b.gen != gen || b.closed || b.timedOut {
		b.mu.Unlock()
		return
	}
	b.timedOut = true
	b.active = false
	b.timer = nil
	b.mu.Unlock()

	_ = b.closeUnderlying()
}

func (b *streamIdleBody) isTimedOut() bool {
	b.mu.Lock()
	timedOut := b.timedOut
	b.mu.Unlock()
	return timedOut
}

func (b *streamIdleBody) Close() error {
	b.mu.Lock()
	b.closed = true
	b.active = false
	t := b.timer
	b.timer = nil
	b.mu.Unlock()
	if t != nil {
		t.Stop()
	}
	return b.closeUnderlying()
}

func (b *streamIdleBody) closeUnderlying() error {
	b.closeOnce.Do(func() {
		if b.cancel != nil {
			b.cancel()
		}
		b.closeErr = b.rc.Close()
	})
	return b.closeErr
}
