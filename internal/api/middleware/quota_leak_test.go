package middleware

import (
	"fmt"
	"sync"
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
		quotaEntries.Delete(staleKey)
		quotaEntries.Delete(activeKey)
	})

	base := time.Now().Add(-quotaTrackerIdleTTL - time.Minute)
	getRPMTracker(staleKey).addAt(base)
	getTPMTracker(staleKey).addAt(base, 100)
	UpdateKeyLimits(staleKey, 60, 10000)

	getRPMTracker(activeKey).addAt(time.Now())
	UpdateKeyLimits(activeKey, 60, 10000)

	sweepIdleQuotaTrackersSync(time.Now())

	if _, ok := quotaEntries.Load(staleKey); ok {
		t.Fatal("stale quota entry was not evicted")
	}
	v, ok := quotaEntries.Load(activeKey)
	if !ok {
		t.Fatal("active quota entry was unexpectedly evicted")
	}
	activeEntry := v.(*subjectQuotaEntry)
	activeEntry.mu.Lock()
	hasLimits := activeEntry.hasLimits
	limits := activeEntry.limits
	activeEntry.mu.Unlock()
	if !hasLimits || limits != [2]int{60, 10000} {
		t.Fatalf("active entry limits = %v (has=%v), want [60 10000]", limits, hasLimits)
	}
}

func TestQuotaEntriesConcurrentEvictionAndActiveWritesNoLostUpdates(t *testing.T) {
	const subjects = 12
	const writersPerSubject = 4
	const opsPerWriter = 100

	keys := make([]string, subjects)
	for i := range keys {
		keys[i] = fmt.Sprintf("sk-race-evict-%d", i)
	}
	t.Cleanup(func() {
		for _, k := range keys {
			quotaEntries.Delete(k)
		}
	})

	now := time.Now()
	staleBase := now.Add(-quotaTrackerIdleTTL - time.Minute)
	// Seed every subject as stale so sweep immediately races with incoming writes.
	for _, k := range keys {
		getRPMTracker(k).addAt(staleBase)
	}

	var wg sync.WaitGroup
	// Sweeper goroutines aggressively evicting idle entries.
	for s := 0; s < 3; s++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 150; i++ {
				sweepIdleQuotaTrackersSync(now)
			}
		}()
	}

	// Concurrent writers recording RPM, TPM, and limit snapshots.
	for _, k := range keys {
		k := k
		for w := 0; w < writersPerSubject; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < opsPerWriter; i++ {
					getRPMTracker(k).addAt(now)
					getTPMTracker(k).addAt(now, 10)
					UpdateKeyLimits(k, 1000, 50000)
				}
			}()
		}
	}
	wg.Wait()

	wantRPM := writersPerSubject * opsPerWriter
	wantTPM := int64(writersPerSubject * opsPerWriter * 10)
	for _, k := range keys {
		if got := getRPMTracker(k).countAt(now); got != wantRPM {
			t.Fatalf("subject %s rpm = %d, want %d (lost update during concurrent sweep)", k, got, wantRPM)
		}
		if got := getTPMTracker(k).sumAt(now); got != wantTPM {
			t.Fatalf("subject %s tpm = %d, want %d (lost update during concurrent sweep)", k, got, wantTPM)
		}
	}
}
