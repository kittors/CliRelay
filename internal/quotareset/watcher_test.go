package quotareset

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type memoryStore struct {
	feed  Feed
	has   bool
	saves int
}

func (m *memoryStore) Load(context.Context) (Feed, bool, error) { return m.feed, m.has, nil }
func (m *memoryStore) Save(_ context.Context, feed Feed) error {
	m.feed, m.has, m.saves = feed, true, m.saves+1
	return nil
}

const watcherPage = `<html><body>
<section id="quota-reset-status"><p class="qr-updated"><time datetime="2026-12-26T09:00:00+08:00">x</time></p></section>
<section id="reset-ledger"><ol><li data-ledger-event="one" data-ledger-kind="direct"><time datetime="2026-12-25">x</time><h3 class="qr-ledger-title">TITLE</h3><p>detail</p></li></ol></section>
</body></html>`

func TestWatcherReadsOnlyWhenWantedAndDue(t *testing.T) {
	requests, broken := map[string]int{}, false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests[r.URL.Path]++
		if broken {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		title := "已重置"
		if r.URL.Path == "/en/" {
			title = "Reset"
		}
		_, _ = w.Write([]byte(strings.Replace(watcherPage, "TITLE", title, 1)))
	}))
	defer server.Close()

	store := &memoryStore{}
	wanted, leader := false, true
	now := time.Date(2026, 12, 27, 4, 0, 0, 0, time.UTC)
	w := NewWatcher(WatcherOptions{
		Store:    store,
		Wanted:   func(context.Context) (bool, error) { return wanted, nil },
		IsLeader: func() bool { return leader },
		Client:   server.Client,
		Now:      func() time.Time { return now },
		PageZH:   server.URL + "/", PageEN: server.URL + "/en/",
	})
	run := func() { w.RunOnce(context.Background()) }

	run()
	wanted, leader = true, false
	run()
	if len(requests) != 0 {
		t.Fatalf("requests = %v: nobody wants the news, or another node reads it", requests)
	}

	leader = true
	run()
	if len(store.feed.Events) != 1 || store.feed.Events[0].Title != (Text{ZH: "已重置", EN: "Reset"}) || !store.feed.CheckedAt.Equal(now) {
		t.Fatalf("feed = %+v", store.feed)
	}
	now = now.Add(5 * time.Minute)
	run()
	if requests["/"] != 1 || requests["/en/"] != 1 {
		t.Fatalf("requests = %v, want no second reading after five minutes", requests)
	}

	// A failure keeps what was read, says why, and is not retried every minute.
	broken = true
	now = now.Add(readEvery)
	run()
	failedAt := now
	now = now.Add(time.Minute)
	run()
	if requests["/"] != 2 {
		t.Fatalf("requests = %v, want one failed reading", requests)
	}
	if len(store.feed.Events) != 1 || store.feed.FailedAt == nil || !store.feed.FailedAt.Equal(failedAt) || !strings.Contains(store.feed.Error, "502") {
		t.Fatalf("feed after a failure = %+v", store.feed)
	}
	if store.feed.Stale(now) || !store.feed.Stale(now.Add(StaleAfter)) {
		t.Fatal("staleness does not follow the last good reading")
	}

	broken = false
	now = now.Add(readEvery)
	run()
	if store.feed.FailedAt != nil || store.feed.Error != "" || !store.feed.CheckedAt.Equal(now) {
		t.Fatalf("feed after recovering = %+v", store.feed)
	}
}
