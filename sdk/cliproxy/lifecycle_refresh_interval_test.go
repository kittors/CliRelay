package cliproxy

import (
	"testing"
	"time"
)

func TestCoreAuthAutoRefreshIntervalStaysWithinShortLeadWindow(t *testing.T) {
	// Providers such as antigravity and kimi use a 5m RefreshLead and Codex/xAI
	// use a 30s refresh_pending cooldown. Keeping the background scan interval
	// well under both prevents blind spots after restarts or transient lease timeouts.
	if coreAuthAutoRefreshInterval <= 0 || coreAuthAutoRefreshInterval > 30*time.Second {
		t.Fatalf("coreAuthAutoRefreshInterval = %v, want (0, 30s]", coreAuthAutoRefreshInterval)
	}
}
