package executor

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
)

// Incremental Codex requests: how large one websocket message may be.
//
// A conversation whose full request does not fit in one message can never open
// a chain, so it goes out in full over HTTP on every turn. That is where most
// of the upload went: conversations over the old fixed 15 MB bound were 78% of
// the bytes sent on 2026-12-29.

const (
	// codexWebsocketMaxMessageHeader is how the ChatGPT backend announces, on the
	// websocket handshake, the largest message it takes. The official client
	// (codex-rs 0.179.0) reads it and never sends more. Before the header existed
	// the backend closed anything over 16 MiB with 1009 (openai/codex#55730). It
	// announced 128 MiB at the start of December 2026 and 256 MiB at the end.
	codexWebsocketMaxMessageHeader = "X-Codex-Websocket-Max-Message-Bytes"
	// codexWebsocketMessageMargin is what turning a request body into a
	// response.create message may add to it.
	codexWebsocketMessageMargin = 1 << 10
	// codexWebsocketRefusedFor is how long a size that did not get through is
	// remembered. Trying it again costs one upload that is thrown away.
	codexWebsocketRefusedFor = 10 * time.Minute

	codexIncrementalDefaultFirstRequest = config.DefaultCodexUpstreamIncrementalMaxFirstRequestMB << 20
)

// codexUpstreamMessageLimit is what the relay knows about how large a message
// may be.
type codexUpstreamMessageLimit struct {
	mu sync.Mutex
	// announced is the latest handshake's header, 0 when it carried none. The
	// limit belongs to the backend, so one value serves every account.
	announced int
	// refused holds, per account, the smallest recent message that lost a fresh
	// connection. Per account, because the account's proxy may be what cannot
	// carry it.
	refused map[string]codexRefusedMessage
}

type codexRefusedMessage struct {
	size int
	at   time.Time
}

// parseCodexWebsocketMaxMessage returns the announced limit, 0 when the
// handshake carries none that makes sense.
func parseCodexWebsocketMaxMessage(header http.Header) int {
	value, err := strconv.ParseInt(strings.TrimSpace(header.Get(codexWebsocketMaxMessageHeader)), 10, 64)
	if err != nil || value <= codexWebsocketMessageMargin || value > 1<<30 {
		return 0
	}
	return int(value)
}

// announce records the limit a handshake carried. One without it withdraws the
// earlier value, so the relay goes back to the bound that needs no announcement.
func (l *codexUpstreamMessageLimit) announce(limit int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.announced = limit
}

// refuse records a message that did not get through on an account.
func (l *codexUpstreamMessageLimit) refuse(authID string, size int, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for id, earlier := range l.refused {
		if now.Sub(earlier.at) >= codexWebsocketRefusedFor {
			delete(l.refused, id)
		}
	}
	if earlier, ok := l.refused[authID]; ok {
		size = min(size, earlier.size)
	}
	if l.refused == nil {
		l.refused = make(map[string]codexRefusedMessage)
	}
	l.refused[authID] = codexRefusedMessage{size: size, at: now}
}

// firstRequest returns the largest request body that may open a chain on an
// account. configured is the operator's bound, 0 for none.
func (l *codexUpstreamMessageLimit) firstRequest(authID string, configured int, now time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	limit := configured
	if l.announced > 0 {
		announced := l.announced - codexWebsocketMessageMargin
		if limit <= 0 || announced < limit {
			limit = announced
		}
	}
	if limit <= 0 {
		limit = codexIncrementalDefaultFirstRequest
	}
	if refused, ok := l.refused[authID]; ok && now.Sub(refused.at) < codexWebsocketRefusedFor {
		limit = min(limit, refused.size-codexWebsocketMessageMargin)
	}
	return limit
}

// firstRequestLimit is the largest full request this turn may send over the
// websocket. It is read again after dialling, which may have moved it.
func (t *codexIncrementalTurn) firstRequestLimit() int {
	return t.pool.messageLimit.firstRequest(t.identity.authID, t.maxFirst, time.Now())
}

// lostLargeMessage reports whether a connection opened for this message was
// lost while carrying it, and remembers its size. The backend stops reading at
// its limit, so its 1009 is often lost to the reset that follows, and a slow
// path loses the socket to the keepalive (1011) where HTTP has none to miss.
// Either way, sending tens of megabytes over a second websocket to find out
// costs more than handing the turn to HTTP. A reused connection says nothing
// about the size: the backend may have closed it while it was idle.
func (t *codexIncrementalTurn) lostLargeMessage(size int, reused bool) bool {
	if reused || size <= codexIncrementalDefaultFirstRequest {
		return false
	}
	t.pool.messageLimit.refuse(t.identity.authID, size, time.Now())
	return true
}
