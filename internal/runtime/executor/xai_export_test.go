package executor

import "time"

// SetXAISlowUploadAfterForTest shortens the wait after which a 401 counts as a
// slow upload.
func SetXAISlowUploadAfterForTest(d time.Duration) func() {
	previous := xaiSlowUploadAfter
	xaiSlowUploadAfter = d
	return func() { xaiSlowUploadAfter = previous }
}

// SetXAIProxyZstdForTest sets whether cli-chat-proxy is known to take zstd.
func SetXAIProxyZstdForTest(zstd bool) func() {
	set := func(zstd bool, askAgainAt, refusedUntil time.Time) (bool, time.Time, time.Time) {
		xaiProxyEncodings.mu.Lock()
		defer xaiProxyEncodings.mu.Unlock()
		z, a, r := xaiProxyEncodings.zstd, xaiProxyEncodings.askAgainAt, xaiProxyEncodings.refusedUntil
		xaiProxyEncodings.zstd, xaiProxyEncodings.askAgainAt, xaiProxyEncodings.refusedUntil = zstd, askAgainAt, refusedUntil
		return z, a, r
	}
	z, a, r := set(zstd, time.Time{}, time.Time{})
	return func() { set(z, a, r) }
}
