package grokclientver

import (
	"context"
	"errors"
	"testing"
	"time"
)

func setFetcher(t *testing.T, fetch func(context.Context) (string, error)) {
	t.Helper()
	t.Cleanup(SetOfficialForTest(""))
	mu.Lock()
	previous := fetchRelease
	fetchRelease, fetchedAt = fetch, time.Time{}
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		fetchRelease = previous
		mu.Unlock()
	})
}

func expire() {
	mu.Lock()
	fetchedAt = time.Now().Add(-refreshEvery - time.Second)
	mu.Unlock()
}

func TestCurrentFollowsTheStableChannelAndNeverGoesBack(t *testing.T) {
	answer, errFetch, calls := "1.0.130\n", error(nil), 0
	setFetcher(t, func(context.Context) (string, error) { calls++; return answer, errFetch })

	if got := Current(); got != floor {
		t.Fatalf("before the channel answered: Current() = %q, want %q", got, floor)
	}
	Refresh(context.Background())
	Refresh(context.Background())
	if got := Current(); got != "1.0.130" || calls != 1 {
		t.Fatalf("Current() = %q after %d requests, want 1.0.130 after one", got, calls)
	}
	for _, bad := range []string{"1.0.125", "", "<html>1.0.999</html>", "1.0.200-beta.1", "v1.0.200"} {
		answer = bad
		expire()
		Refresh(context.Background())
		if got := Current(); got != "1.0.130" {
			t.Fatalf("after the answer %q: Current() = %q, want 1.0.130", bad, got)
		}
	}
	answer, errFetch = "1.0.200", errors.New("offline")
	expire()
	Refresh(context.Background())
	if got := Current(); got != "1.0.130" {
		t.Fatalf("after a failed request: Current() = %q, want 1.0.130", got)
	}
}
