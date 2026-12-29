package executor

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/tidwall/gjson"
)

func TestCodexUpstreamMessageLimitFirstRequest(t *testing.T) {
	const mb = 1 << 20
	now := time.Date(2026, 12, 29, 21, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name                          string
		configured, announced, refuse int
		refusedAgo                    time.Duration
		want                          int
	}{
		{name: "nothing known", want: 15 * mb},
		{name: "announced", announced: 128 * mb, want: 128*mb - codexWebsocketMessageMargin},
		{name: "configured without an announcement", configured: 20 * mb, want: 20 * mb},
		{name: "configured below the announced limit", configured: 15 * mb, announced: 128 * mb, want: 15 * mb},
		{name: "announced below the configured limit", configured: 64 * mb, announced: 16 * mb, want: 16*mb - codexWebsocketMessageMargin},
		{name: "refused a minute ago", announced: 128 * mb, refuse: 30 * mb, refusedAgo: time.Minute, want: 30*mb - codexWebsocketMessageMargin},
		{name: "refused long ago", announced: 128 * mb, refuse: 30 * mb, refusedAgo: codexWebsocketRefusedFor, want: 128*mb - codexWebsocketMessageMargin},
		{name: "refused above the configured limit", configured: 15 * mb, announced: 128 * mb, refuse: 30 * mb, refusedAgo: time.Minute, want: 15 * mb},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limit := &codexUpstreamMessageLimit{}
			limit.announce(tc.announced)
			if tc.refuse > 0 {
				limit.refuse("auth-a", tc.refuse, now.Add(-tc.refusedAgo))
			}
			if got := limit.firstRequest("auth-a", tc.configured, now); got != tc.want {
				t.Fatalf("firstRequest() = %d, want %d", got, tc.want)
			}
		})
	}

	limit := &codexUpstreamMessageLimit{}
	limit.announce(128 * mb)
	limit.refuse("auth-a", 30*mb, now)
	if got := limit.firstRequest("auth-b", 0, now); got != 128*mb-codexWebsocketMessageMargin {
		t.Fatalf("another account's limit = %d, want it unaffected", got)
	}
	limit.refuse("auth-a", 40*mb, now.Add(time.Minute))
	if got := limit.refused["auth-a"].size; got != 30*mb {
		t.Fatalf("refused = %d, want the smaller recent size kept", got)
	}
	limit.refuse("auth-b", 40*mb, now.Add(time.Minute+codexWebsocketRefusedFor))
	if got, ok := limit.refused["auth-a"]; ok {
		t.Fatalf("refused = %+v, want an expired size dropped", got)
	}
}

func TestParseCodexWebsocketMaxMessage(t *testing.T) {
	for value, want := range map[string]int{
		"134217728": 134217728, " 16777216 ": 16777216,
		"": 0, "0": 0, "-1": 0, "1": 0, "many": 0, "99999999999999": 0,
	} {
		header := http.Header{}
		header.Set("x-codex-websocket-max-message-bytes", value)
		if got := parseCodexWebsocketMaxMessage(header); got != want {
			t.Errorf("parse(%q) = %d, want %d", value, got, want)
		}
	}
}

// largeChatMessage is a user message no 15 MB bound lets through.
func largeChatMessage(fill string) string {
	return `{"role":"user","content":"` + strings.Repeat(fill, 16<<20) + `"}`
}

// The point of following the announced limit: a conversation over the old bound
// uploads itself once, and every later turn sends only what it adds.
func TestCodexIncrementalLargeConversationFollowsAnnouncedLimit(t *testing.T) {
	upstream := newIncUpstream(t, []string{incReplyText1})
	upstream.announce = "134217728"
	exec, _ := newIncExecutor(t, config.CodexUpstreamIncrementalConfig{Mode: "on"})
	auth := upstream.auth()

	// Nothing is known before the first handshake.
	small := []string{`{"role":"user","content":"hi"}`}
	runChatTurn(t, exec, auth, small)

	history := []string{largeChatMessage("x")}
	first := runChatTurn(t, exec, auth, history)
	history = append(history, `{"role":"assistant","content":"`+first.content+`"}`, `{"role":"user","content":"and now?"}`)
	runChatTurn(t, exec, auth, history)

	messages := upstream.websocketMessages()
	if _, _, httpRequests := upstream.counts(); httpRequests != 0 || len(messages) != 3 {
		t.Fatalf("http=%d websocket=%d, want every turn over the websocket", httpRequests, len(messages))
	}
	if len(messages[1].raw) < 16<<20 {
		t.Fatalf("large turn sent %d bytes, want the whole request", len(messages[1].raw))
	}
	if last := messages[2]; len(last.raw) > 64<<10 || gjson.Get(last.raw, "previous_response_id").String() == "" {
		t.Fatalf("next turn sent %d bytes, want only the increment", len(last.raw))
	}
}

func TestCodexIncrementalLargeConversationWithoutAnnouncement(t *testing.T) {
	upstream := newIncUpstream(t, []string{incReplyText1})
	exec, _ := newIncExecutor(t, config.CodexUpstreamIncrementalConfig{Mode: "on"})
	runChatTurn(t, exec, upstream.auth(), []string{`{"role":"user","content":"hi"}`})
	runChatTurn(t, exec, upstream.auth(), []string{largeChatMessage("x")})
	if conns, messages, httpRequests := upstream.counts(); conns != 1 || messages != 1 || httpRequests != 1 {
		t.Fatalf("conns=%d websocket=%d http=%d, want the large request over HTTP", conns, messages, httpRequests)
	}
}

// A backend that does not take what it announced costs one upload, not one per
// attempt and per turn.
func TestCodexIncrementalLargeMessageRefusedOnce(t *testing.T) {
	upstream := newIncUpstream(t, []string{incReplyText1})
	upstream.announce = "134217728"
	upstream.readLimit = 16 << 20
	exec, pool := newIncExecutor(t, config.CodexUpstreamIncrementalConfig{Mode: "on"})
	auth := upstream.auth()
	runChatTurn(t, exec, auth, []string{`{"role":"user","content":"hi"}`})

	history := []string{largeChatMessage("x")}
	first := runChatTurn(t, exec, auth, history)
	if first.content != "Checking." {
		t.Fatalf("turn = %+v, want the reply HTTP got", first)
	}
	if conns, _, httpRequests := upstream.counts(); conns != 2 || httpRequests != 1 {
		t.Fatalf("conns=%d http=%d, want one attempt and then HTTP", conns, httpRequests)
	}
	history = append(history, `{"role":"assistant","content":"`+first.content+`"}`, `{"role":"user","content":"and now?"}`)
	runChatTurn(t, exec, auth, history)
	if conns, _, httpRequests := upstream.counts(); conns != 2 || httpRequests != 2 {
		t.Fatalf("conns=%d http=%d, want the size remembered", conns, httpRequests)
	}
	if got := pool.stats.byMode["on"]; got == nil || got.reasons["fallback:first_request_too_large"] != 1 {
		t.Fatalf("stats = %+v, want the second turn kept off the websocket", got)
	}
}

func TestCodexIncrementalMaxFirstRequestExemptKeys(t *testing.T) {
	for name, tc := range map[string]struct {
		exempt   []string
		wantHTTP int
	}{
		"exempt":    {exempt: []string{"sk-incremental-test"}, wantHTTP: 0},
		"other key": {exempt: []string{"sk-someone-else"}, wantHTTP: 1},
	} {
		t.Run(name, func(t *testing.T) {
			upstream := newIncUpstream(t, []string{incReplyText1})
			upstream.announce = "134217728"
			exec, _ := newIncExecutor(t, config.CodexUpstreamIncrementalConfig{Mode: "on", MaxFirstRequestMB: 1, MaxFirstRequestExemptKeys: tc.exempt})
			runChatTurn(t, exec, upstream.auth(), []string{`{"role":"user","content":"` + strings.Repeat("x", 2<<20) + `"}`})
			if _, _, httpRequests := upstream.counts(); httpRequests != tc.wantHTTP {
				t.Fatalf("http = %d, want %d", httpRequests, tc.wantHTTP)
			}
		})
	}
}
