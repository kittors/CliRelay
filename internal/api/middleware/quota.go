package middleware

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
)

// ─── Sliding window counters ────────────────────────────────────────────────

const (
	windowDuration          = 60 * time.Second
	quotaTrackerIdleTTL     = 10 * time.Minute
	quotaSweepInterval      = 5 * time.Minute
	quotaWindowShrinkMinCap = 64
)

// compactWindowSlice drops the expired prefix [0:start) from a sliding-window
// slice. Small slices compact in place; slices whose capacity outgrew active
// traffic by >4x reallocate so traffic spikes never pin huge backing arrays.
func compactWindowSlice[T any](s []T, start int) []T {
	if start <= 0 {
		return s
	}
	rem := len(s) - start
	if rem <= 0 {
		return nil
	}
	if cap(s) > quotaWindowShrinkMinCap && rem <= cap(s)/4 {
		compacted := make([]T, rem)
		copy(compacted, s[start:])
		return compacted
	}
	copy(s, s[start:])
	var zero T
	for k := rem; k < len(s); k++ {
		s[k] = zero
	}
	return s[:rem]
}

// slidingWindow tracks timestamped events within the last 60 seconds.
type slidingWindow struct {
	mu     sync.Mutex
	events []time.Time
}

func (w *slidingWindow) pruneLocked(cutoff time.Time) {
	i := 0
	for i < len(w.events) && w.events[i].Before(cutoff) {
		i++
	}
	w.events = compactWindowSlice(w.events, i)
}

func (w *slidingWindow) addAtLocked(now time.Time) {
	w.pruneLocked(now.Add(-windowDuration))
	w.events = append(w.events, now)
}

func (w *slidingWindow) countAtLocked(now time.Time) int {
	w.pruneLocked(now.Add(-windowDuration))
	return len(w.events)
}

func (w *slidingWindow) add() {
	w.addAt(time.Now())
}

func (w *slidingWindow) addAt(now time.Time) {
	w.mu.Lock()
	w.addAtLocked(now)
	w.mu.Unlock()
}

func (w *slidingWindow) count() int {
	return w.countAt(time.Now())
}

func (w *slidingWindow) countAt(now time.Time) int {
	w.mu.Lock()
	n := w.countAtLocked(now)
	w.mu.Unlock()
	return n
}

// tokenWindow tracks timestamped token counts within the last 60 seconds.
type tokenWindow struct {
	mu      sync.Mutex
	entries []tokenEntry
	total   atomic.Int64 // cached total for fast reads
}

type tokenEntry struct {
	ts     time.Time
	tokens int64
}

func (w *tokenWindow) pruneLocked(cutoff time.Time) {
	i := 0
	var expired int64
	for i < len(w.entries) && w.entries[i].ts.Before(cutoff) {
		expired += w.entries[i].tokens
		i++
	}
	if i == 0 {
		return
	}
	w.total.Add(-expired)
	w.entries = compactWindowSlice(w.entries, i)
}

func (w *tokenWindow) addAtLocked(now time.Time, tokens int64) {
	w.pruneLocked(now.Add(-windowDuration))
	w.entries = append(w.entries, tokenEntry{ts: now, tokens: tokens})
	w.total.Add(tokens)
}

func (w *tokenWindow) sumAtLocked(now time.Time) int64 {
	w.pruneLocked(now.Add(-windowDuration))
	return w.total.Load()
}

func (w *tokenWindow) add(tokens int64) {
	w.addAt(time.Now(), tokens)
}

func (w *tokenWindow) addAt(now time.Time, tokens int64) {
	w.mu.Lock()
	w.addAtLocked(now, tokens)
	w.mu.Unlock()
}

func (w *tokenWindow) sum() int64 {
	return w.sumAt(time.Now())
}

func (w *tokenWindow) sumAt(now time.Time) int64 {
	w.mu.Lock()
	total := w.sumAtLocked(now)
	w.mu.Unlock()
	return total
}

// subjectQuotaEntry unifies RPM, TPM, and dashboard limit snapshots for one
// subject under a single mutex so idle eviction cannot race across maps or
// drop concurrent writes/limit updates.
type subjectQuotaEntry struct {
	mu             sync.Mutex
	rpm            slidingWindow
	tpm            tokenWindow
	limits         [2]int // {rpmLimit, tpmLimit}
	hasLimits      bool
	lastActiveUnix int64
	evicted        bool
}

var (
	quotaEntries       sync.Map // map[string]*subjectQuotaEntry
	lastQuotaSweepUnix atomic.Int64
	quotaSweepRunning  atomic.Bool

	inFlightMu    sync.Mutex
	inFlightByKey = map[string]int{}
)

func loadOrCreateQuotaEntry(subject string) *subjectQuotaEntry {
	if v, ok := quotaEntries.Load(subject); ok {
		return v.(*subjectQuotaEntry)
	}
	entry := &subjectQuotaEntry{}
	actual, _ := quotaEntries.LoadOrStore(subject, entry)
	return actual.(*subjectQuotaEntry)
}

// withQuotaEntry acquires subject's active entry under e.mu. If a concurrent
// idle sweep marked the loaded entry evicted before we acquired its lock, we
// loop and create/load a fresh entry so writes are never lost to an orphan.
func withQuotaEntry(subject string, fn func(e *subjectQuotaEntry)) {
	maybeSweepIdleQuotaTrackers(time.Now())
	for {
		entry := loadOrCreateQuotaEntry(subject)
		entry.mu.Lock()
		if entry.evicted {
			entry.mu.Unlock()
			continue
		}
		fn(entry)
		entry.mu.Unlock()
		return
	}
}

func maybeSweepIdleQuotaTrackers(now time.Time) {
	nowUnix := now.UnixNano()
	prev := lastQuotaSweepUnix.Load()
	if prev != 0 && nowUnix-prev < int64(quotaSweepInterval) {
		return
	}
	if !quotaSweepRunning.CompareAndSwap(false, true) {
		return
	}
	if !lastQuotaSweepUnix.CompareAndSwap(prev, nowUnix) {
		quotaSweepRunning.Store(false)
		return
	}
	go func(sweepAt time.Time) {
		defer quotaSweepRunning.Store(false)
		sweepIdleQuotaTrackersSync(sweepAt)
	}(now)
}

func sweepIdleQuotaTrackersSync(now time.Time) {
	cutoff := now.Add(-windowDuration)
	quotaEntries.Range(func(key, value any) bool {
		entry := value.(*subjectQuotaEntry)
		entry.mu.Lock()
		if entry.evicted {
			entry.mu.Unlock()
			return true
		}
		entry.rpm.pruneLocked(cutoff)
		entry.tpm.pruneLocked(cutoff)
		stale := entry.lastActiveUnix != 0 &&
			now.Sub(time.Unix(0, entry.lastActiveUnix)) >= quotaTrackerIdleTTL &&
			len(entry.rpm.events) == 0 &&
			len(entry.tpm.entries) == 0
		if stale {
			entry.evicted = true
			quotaEntries.CompareAndDelete(key, entry)
		}
		entry.mu.Unlock()
		return true
	})
}

// ─── Per-subject tracker registry ───────────────────────────────────────────
// Tracker keys are end-user ids when present, else the API key secret.
// Owned keys therefore share one RPM/TPM/concurrency pool per account.

func quotaSubjectKey(apiKey string, metadata map[string]string) string {
	if metadata != nil {
		if id := strings.TrimSpace(metadata["end-user-id"]); id != "" {
			return "eu:" + id
		}
	}
	return apiKey
}

type subjectRPMHandle struct {
	subject string
}

func (h subjectRPMHandle) add() {
	h.addAt(time.Now())
}

func (h subjectRPMHandle) addAt(now time.Time) {
	withQuotaEntry(h.subject, func(e *subjectQuotaEntry) {
		e.rpm.addAtLocked(now)
		e.lastActiveUnix = now.UnixNano()
	})
}

func (h subjectRPMHandle) count() int {
	return h.countAt(time.Now())
}

func (h subjectRPMHandle) countAt(now time.Time) int {
	var n int
	withQuotaEntry(h.subject, func(e *subjectQuotaEntry) {
		n = e.rpm.countAtLocked(now)
	})
	return n
}

func (h subjectRPMHandle) retryAfter(limit int, now time.Time) (time.Duration, bool) {
	var (
		wait time.Duration
		ok   bool
	)
	withQuotaEntry(h.subject, func(e *subjectQuotaEntry) {
		wait, ok = e.rpm.retryAfterLocked(limit, now)
	})
	return wait, ok
}

type subjectTPMHandle struct {
	subject string
}

func (h subjectTPMHandle) add(tokens int64) {
	h.addAt(time.Now(), tokens)
}

func (h subjectTPMHandle) addAt(now time.Time, tokens int64) {
	withQuotaEntry(h.subject, func(e *subjectQuotaEntry) {
		e.tpm.addAtLocked(now, tokens)
		e.lastActiveUnix = now.UnixNano()
	})
}

func (h subjectTPMHandle) sum() int64 {
	return h.sumAt(time.Now())
}

func (h subjectTPMHandle) sumAt(now time.Time) int64 {
	var total int64
	withQuotaEntry(h.subject, func(e *subjectQuotaEntry) {
		total = e.tpm.sumAtLocked(now)
	})
	return total
}

func (h subjectTPMHandle) retryAfter(limit int64, now time.Time) (time.Duration, bool) {
	var (
		wait time.Duration
		ok   bool
	)
	withQuotaEntry(h.subject, func(e *subjectQuotaEntry) {
		wait, ok = e.tpm.retryAfterLocked(limit, now)
	})
	return wait, ok
}

func getRPMTracker(subject string) subjectRPMHandle {
	return subjectRPMHandle{subject: subject}
}

func getTPMTracker(subject string) subjectTPMHandle {
	return subjectTPMHandle{subject: subject}
}

// RecordTokenUsage records token consumption for TPM tracking.
// This should be called by the usage reporter after a request completes.
// subject should be the same key used by QuotaMiddleware (eu:<id> or api key).
func RecordTokenUsage(subject string, totalTokens int64) {
	if subject == "" || totalTokens <= 0 {
		return
	}
	getTPMTracker(subject).add(totalTokens)
	recordClusterTokens(subject, totalTokens)
}

// RecordTokenUsageForRequest records TPM against the end-user pool when known.
// Without an end user it uses the subject the key was admitted under, which
// is how a usage record spooled during a database outage still lands in its
// account's pool.
func RecordTokenUsageForRequest(apiKey, endUserID string, totalTokens int64) {
	if totalTokens <= 0 {
		return
	}
	if id := strings.TrimSpace(endUserID); id != "" {
		RecordTokenUsage("eu:"+id, totalTokens)
		return
	}
	if subject, ok := admissionSubjectFor(apiKey); ok {
		RecordTokenUsage(subject, totalTokens)
		return
	}
	RecordTokenUsage(apiKey, totalTokens)
}

// ─── Quota Middleware ───────────────────────────────────────────────────────

// QuotaMiddleware enforces daily-limit, total-quota, RPM (requests per minute),
// TPM (tokens per minute), and spending restrictions for authenticated API keys.
//
// It reads the limits from the accessMetadata set by the auth provider.
// This middleware MUST be placed after AuthMiddleware and before route handlers.
// POST requests are checked; other methods pass unchecked (GET /models etc.
// don't consume quota). The exception is a WebSocket upgrade, whose turns are
// billed like POST requests: see admitWebsocketHandshake. The checks themselves
// live in quota_admission.go and are shared by both transports.
func QuotaMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		// Enforce on POST requests (actual API calls) and on WebSocket upgrades,
		// whose turns are API calls too. Anything else passes unchecked.
		if c.Request.Method != http.MethodPost {
			if IsWebsocketUpgrade(c.Request) {
				admitWebsocketHandshake(c)
				return
			}
			c.Next()
			return
		}

		apiKey, metadata, ok := quotaCredentials(c)
		if !ok {
			c.Next()
			return
		}
		policy := parseQuotaPolicy(apiKey, metadata)
		rememberAdmissionSubject(apiKey, policy.subject)

		// ── Always record this request for system-wide RPM tracking ──
		// This must happen before any metadata checks so ALL authenticated
		// POST requests are counted for the dashboard RPM display.
		policy.countRequest()

		if metadata == nil {
			c.Next()
			return
		}

		// Diagnostics, and cached limits for the dashboard snapshot
		policy.record(c)

		// No limits configured — skip all checks
		if !policy.hasLimits() {
			// Per-model rules are checked by the model policy middleware once
			// the model is known; the reservation lets it count this key's
			// other requests in flight.
			if policy.hasModelRules() {
				policy.requestID = ensureRequestLoggingRequestID(c)
				defer policy.reserve().Finish()
				c.Set(quotaReservationContextKey, policy.inflight)
			}
			c.Next()
			return
		}

		policy.requestID = ensureRequestLoggingRequestID(c)
		release, verdict := policy.admit()
		if verdict != nil {
			verdict.abort(c)
			return
		}
		defer release()
		// The model policy middleware records the routed model on it, so rules
		// that cap one model count only that model's requests in flight.
		c.Set(quotaReservationContextKey, policy.inflight)
		c.Next()
	}
}

// quotaReservationContextKey holds the request's *inflight.Reservation.
const quotaReservationContextKey = "cliproxy.quotaReservation"

// quotaCredentials returns the authenticated API key and the access metadata
// holding its limits.
func quotaCredentials(c *gin.Context) (apiKey string, metadata map[string]string, ok bool) {
	// Get the authenticated API key
	apiKeyVal, exists := c.Get("apiKey")
	if !exists {
		return "", nil, false
	}
	apiKey, ok = apiKeyVal.(string)
	if !ok || apiKey == "" {
		return "", nil, false
	}
	// Get access metadata containing limits (needed for end-user subject).
	if metadataVal, exists := c.Get("accessMetadata"); exists {
		metadata, _ = metadataVal.(map[string]string)
	}
	return apiKey, metadata, true
}

func quotaScope(endUserID string) string {
	if strings.TrimSpace(endUserID) != "" {
		return "account"
	}
	return "key"
}

func stableQuotaSubject(apiKeyID, endUserID string) string {
	if strings.TrimSpace(endUserID) != "" {
		return strings.TrimSpace(endUserID)
	}
	return strings.TrimSpace(apiKeyID)
}

func parsePeriodLimitsMetadata(metadata map[string]string, prefix string) quota.PeriodSpendingLimits {
	return quota.PeriodSpendingLimits{
		FiveHour: parseFloatMetadata(metadata, prefix+"5h"),
		Day:      parseFloatMetadata(metadata, prefix+"day"),
		Week:     parseFloatMetadata(metadata, prefix+"week"),
		Month:    parseFloatMetadata(metadata, prefix+"month"),
	}
}

func hasPeriodLimits(limits quota.PeriodSpendingLimits) bool {
	return limits.FiveHour > 0 || limits.Day > 0 || limits.Week > 0 || limits.Month > 0
}

func formatQuotaNumber(v float64) string {
	if v == float64(int64(v)) {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// ─── Usage DB query functions (injected to avoid import cycle) ──────────────

var errQuotaUsageUnavailable = errors.New("quota usage unavailable")

// Key-scoped defaults; InitQuotaUsageFuncs wires real implementations.
// When endUserID is set, InitQuotaUsageFuncs also wires account-scoped aggregators.
var (
	countTodayByKeyFunc     = func(string) (int64, error) { return 0, errQuotaUsageUnavailable }
	countTotalByKeyFunc     = func(string) (int64, error) { return 0, errQuotaUsageUnavailable }
	queryTotalCostByKeyFunc = func(string) (float64, error) { return 0, errQuotaUsageUnavailable }
	queryTodayCostByKeyFunc = func(string) (float64, error) { return 0, errQuotaUsageUnavailable }

	countTodayByEndUserFunc     = func(string) (int64, error) { return 0, errQuotaUsageUnavailable }
	countTotalByEndUserFunc     = func(string) (int64, error) { return 0, errQuotaUsageUnavailable }
	queryTotalCostByEndUserFunc = func(string) (float64, error) { return 0, errQuotaUsageUnavailable }
	queryTodayCostByEndUserFunc = func(string) (float64, error) { return 0, errQuotaUsageUnavailable }
	queryPeriodByKeyFunc        = func(string, string) (quota.PeriodSpendingUsage, error) {
		return quota.PeriodSpendingUsage{}, errQuotaUsageUnavailable
	}
	queryPeriodByEndUserFunc = func(string, string) (quota.PeriodSpendingUsage, error) {
		return quota.PeriodSpendingUsage{}, errQuotaUsageUnavailable
	}
)

// InitQuotaUsageFuncs injects the usage DB query functions into the middleware.
// This avoids a direct import of the usage package which would cause cycles.
func InitQuotaUsageFuncs(
	countToday func(string) (int64, error),
	countTotal func(string) (int64, error),
	totalCost func(string) (float64, error),
	todayCost func(string) (float64, error),
) {
	countTodayByKeyFunc = countToday
	countTotalByKeyFunc = countTotal
	queryTotalCostByKeyFunc = totalCost
	queryTodayCostByKeyFunc = todayCost
}

// InitQuotaEndUserUsageFuncs injects end-user-scoped usage aggregators.
// Owned keys share one account pool for daily/total/spending checks.
func InitQuotaEndUserUsageFuncs(
	countToday func(string) (int64, error),
	countTotal func(string) (int64, error),
	totalCost func(string) (float64, error),
	todayCost func(string) (float64, error),
) {
	countTodayByEndUserFunc = countToday
	countTotalByEndUserFunc = countTotal
	queryTotalCostByEndUserFunc = totalCost
	queryTodayCostByEndUserFunc = todayCost
}

func InitQuotaPeriodUsageFuncs(
	keyUsage func(string, string) (quota.PeriodSpendingUsage, error),
	endUserUsage func(string, string) (quota.PeriodSpendingUsage, error),
) {
	queryPeriodByKeyFunc = keyUsage
	queryPeriodByEndUserFunc = endUserUsage
}

func countTodayUsage(apiKey, endUserID string) (int64, error) {
	if endUserID != "" {
		return countTodayByEndUserFunc(endUserID)
	}
	return countTodayByKeyFunc(apiKey)
}

func countTotalUsage(apiKey, endUserID string) (int64, error) {
	if endUserID != "" {
		return countTotalByEndUserFunc(endUserID)
	}
	return countTotalByKeyFunc(apiKey)
}

func queryTotalCostUsage(apiKey, endUserID string) (float64, error) {
	if endUserID != "" {
		return queryTotalCostByEndUserFunc(endUserID)
	}
	return queryTotalCostByKeyFunc(apiKey)
}

func queryTodayCostUsage(apiKey, endUserID string) (float64, error) {
	if endUserID != "" {
		return queryTodayCostByEndUserFunc(endUserID)
	}
	return queryTodayCostByKeyFunc(apiKey)
}

// ─── Helpers ────────────────────────────────────────────────────────────────

func parseIntMetadata(metadata map[string]string, key string) int {
	v, ok := metadata[key]
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return 0
	}
	return n
}

func acquireKeyConcurrency(apiKey string, limit int) (func(), bool) {
	if apiKey == "" || limit <= 0 {
		return func() {}, true
	}

	inFlightMu.Lock()
	defer inFlightMu.Unlock()

	if inFlightByKey[apiKey] >= limit {
		return nil, false
	}
	inFlightByKey[apiKey]++

	return func() { releaseKeyConcurrency(apiKey) }, true
}

func releaseKeyConcurrency(apiKey string) {
	inFlightMu.Lock()
	defer inFlightMu.Unlock()

	current := inFlightByKey[apiKey]
	if current <= 1 {
		delete(inFlightByKey, apiKey)
		return
	}
	inFlightByKey[apiKey] = current - 1
}

func keyConcurrencyCount(apiKey string) int {
	if apiKey == "" {
		return 0
	}
	inFlightMu.Lock()
	defer inFlightMu.Unlock()
	return inFlightByKey[apiKey]
}

func maskKey(key string) string {
	if len(key) <= 8 {
		return "***"
	}
	return key[:4] + "..." + key[len(key)-4:]
}

func parseFloatMetadata(metadata map[string]string, key string) float64 {
	v, ok := metadata[key]
	if !ok {
		return 0
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil {
		return 0
	}
	return n
}

// ─── Dashboard snapshot (for system_stats) ──────────────────────────────────

// ConcurrencySnapshot represents real-time rate info for a single API key.
type ConcurrencySnapshot struct {
	APIKey   string `json:"api_key"`
	RPM      int    `json:"rpm"`       // current requests in the last 60s
	TPM      int64  `json:"tpm"`       // current tokens in the last 60s
	RPMLimit int    `json:"rpm_limit"` // configured limit (0 = unlimited)
	TPMLimit int    `json:"tpm_limit"` // configured limit (0 = unlimited)
}

// UpdateKeyLimits stores the configured RPM/TPM limits for a key so the
// dashboard snapshot can display them. Called during auth.
func UpdateKeyLimits(apiKey string, rpmLimit, tpmLimit int) {
	if apiKey == "" {
		return
	}
	nowUnix := time.Now().UnixNano()
	withQuotaEntry(apiKey, func(e *subjectQuotaEntry) {
		e.limits = [2]int{rpmLimit, tpmLimit}
		e.hasLimits = true
		if e.lastActiveUnix == 0 {
			e.lastActiveUnix = nowUnix
		}
	})
}

// GetConcurrencySnapshot returns a list of API keys with active RPM/TPM usage
// and the total in-flight request count (sum of all RPM counters).
func GetConcurrencySnapshot() ([]ConcurrencySnapshot, int64) {
	var snapshots []ConcurrencySnapshot
	var totalInFlight int64
	now := time.Now()

	quotaEntries.Range(func(key, value any) bool {
		apiKey := key.(string)
		entry := value.(*subjectQuotaEntry)

		entry.mu.Lock()
		if entry.evicted {
			entry.mu.Unlock()
			return true
		}
		rpm := entry.rpm.countAtLocked(now)
		tpm := entry.tpm.sumAtLocked(now)
		limits := entry.limits
		hasLimits := entry.hasLimits
		entry.mu.Unlock()

		if rpm > 0 || tpm > 0 {
			snap := ConcurrencySnapshot{
				APIKey: apiKey,
				RPM:    rpm,
				TPM:    tpm,
			}
			if hasLimits {
				snap.RPMLimit = limits[0]
				snap.TPMLimit = limits[1]
			}
			snapshots = append(snapshots, snap)
			totalInFlight += int64(rpm)
		}
		return true
	})

	return applyClusterRates(snapshots, totalInFlight)
}
