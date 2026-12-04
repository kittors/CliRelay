package middleware

import (
	"testing"
	"time"
)

func TestSlidingAndTokenWindowsPruneOnAddAndShrinkAfterSpike(t *testing.T) {
	base := time.Date(2026, 12, 5, 1, 0, 0, 0, time.UTC)

	rpm := &slidingWindow{}
	for i := 0; i < 300; i++ {
		rpm.addAt(base)
	}
	if cap(rpm.events) < 300 {
		t.Fatalf("expected spike capacity >= 300, got %d", cap(rpm.events))
	}
	// Even if count() is never called (cluster mode / unlimited key), addAt after
	// the 60s window must prune expired timestamps and release the spike buffer.
	rpm.addAt(base.Add(2 * windowDuration))
	if got := len(rpm.events); got != 1 {
		t.Fatalf("rpm len after window rollover = %d, want 1", got)
	}
	if got := cap(rpm.events); got > 16 {
		t.Fatalf("rpm capacity after rollover = %d, expected shrunken slice", got)
	}

	tpm := &tokenWindow{}
	for i := 0; i < 300; i++ {
		tpm.addAt(base, 10)
	}
	tpm.addAt(base.Add(2*windowDuration), 42)
	if got := len(tpm.entries); got != 1 {
		t.Fatalf("tpm len after window rollover = %d, want 1", got)
	}
	if got := tpm.total.Load(); got != 42 {
		t.Fatalf("tpm total after window rollover = %d, want 42", got)
	}
	if got := cap(tpm.entries); got > 16 {
		t.Fatalf("tpm capacity after rollover = %d, expected shrunken slice", got)
	}
}

func TestSweepIdleQuotaTrackersEvictsStaleAndKeepsActive(t *testing.T) {
	staleKey := "sk-stale-sweep-XXXX"
	activeKey := "sk-active-sweep-XXXX"
	t.Cleanup(func() {
		rpmTrackers.Delete(staleKey)
		tpmTrackers.Delete(staleKey)
		snapshotLimits.Delete(staleKey)
		rpmTrackers.Delete(activeKey)
		tpmTrackers.Delete(activeKey)
		snapshotLimits.Delete(activeKey)
	})

	base := time.Now().Add(-quotaTrackerIdleTTL - time.Minute)
	staleRPM := &slidingWindow{}
	staleRPM.addAt(base)
	staleTPM := &tokenWindow{}
	staleTPM.addAt(base, 100)
	rpmTrackers.Store(staleKey, staleRPM)
	tpmTrackers.Store(staleKey, staleTPM)
	UpdateKeyLimits(staleKey, 60, 10000)

	activeRPM := &slidingWindow{}
	activeRPM.addAt(time.Now())
	rpmTrackers.Store(activeKey, activeRPM)
	UpdateKeyLimits(activeKey, 60, 10000)

	sweepIdleQuotaTrackers(time.Now())

	if _, ok := rpmTrackers.Load(staleKey); ok {
		t.Fatal("stale RPM tracker was not evicted")
	}
	if _, ok := tpmTrackers.Load(staleKey); ok {
		t.Fatal("stale TPM tracker was not evicted")
	}
	if _, ok := snapshotLimits.Load(staleKey); ok {
		t.Fatal("stale snapshotLimits entry was not evicted")
	}
	if _, ok := rpmTrackers.Load(activeKey); !ok {
		t.Fatal("active RPM tracker was unexpectedly evicted")
	}
}
