package openai

import (
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	sdkrequestctx "github.com/router-for-me/CLIProxyAPI/v6/sdk/requestctx"
	"github.com/tidwall/gjson"
)

// Every turn on a socket records its own first response. The turns share one gin
// context, so a turn that is still waiting must not show the previous one's.
func TestResponsesWebsocketRecordsTheFirstResponseOfEachTurn(t *testing.T) {
	exec := newWSTurnExecutor(t)
	contexts := make(chan *gin.Context, 1)
	s := newWSTurnServerWith(t, exec, func(c *gin.Context) { contexts <- c })
	conn := s.dial()
	defer s.hangUp(conn)
	c := <-contexts

	for turn := 1; turn <= 2; turn++ {
		hold := make(chan struct{})
		exec.mu.Lock()
		exec.hold = hold
		exec.mu.Unlock()

		wsTurnSend(t, conn, wsTurnCreate)
		<-exec.started
		if at := c.GetTime(sdkrequestctx.GinKeyFirstResponseAt); !at.IsZero() {
			t.Fatalf("turn %d has a first response at %v before the upstream answered", turn, at)
		}

		answered := time.Now()
		close(hold)
		if reply := wsTurnRead(t, conn); gjson.GetBytes(reply, "type").String() != "response.completed" {
			t.Fatalf("turn %d reply = %s", turn, reply)
		}
		if at := c.GetTime(sdkrequestctx.GinKeyFirstResponseAt); at.Before(answered) {
			t.Fatalf("turn %d first response = %v, want it after the upstream answered at %v", turn, at, answered)
		}
	}
}
