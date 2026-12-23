package executor

import (
	"container/list"
	"context"
	"crypto/sha256"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const (
	codexImageFileMaxEntries    = 20000
	codexImageFileTTL           = 12 * time.Hour
	codexImageMaxGlobalUploads  = 4
	codexImageMaxQueuedBytes    = 64 << 20
	codexImageMaxSingleBytes    = 20 << 20
	codexImageUploadRateWindow  = time.Hour
	codexImageRejectPause       = 30 * time.Minute
	codexImageRejectLongPause   = 24 * time.Hour
	codexImageRejectWindow      = 24 * time.Hour
	codexImageRejectThreshold   = 3
	codexImagePauseRateLimitMin = time.Hour
	codexImagePauseAuth         = 6 * time.Hour
	codexImagePauseTransient    = 5 * time.Minute
	codexImagePauseTransientMax = time.Hour
)

type codexImageAccountKey struct {
	authID    string
	accountID string
}

func codexImageAccountKeyFromAuth(auth *cliproxyauth.Auth) (codexImageAccountKey, bool) {
	if auth == nil {
		return codexImageAccountKey{}, false
	}
	authID := strings.TrimSpace(auth.ID)
	accountID := ""
	if auth.Metadata != nil {
		if raw, ok := auth.Metadata["account_id"].(string); ok {
			accountID = strings.TrimSpace(raw)
		}
	}
	if authID == "" && accountID == "" {
		return codexImageAccountKey{}, false
	}
	return codexImageAccountKey{authID: authID, accountID: accountID}, true
}

type codexImageCacheKey struct {
	account codexImageAccountKey
	digest  [sha256.Size]byte
}

// codexImageFileRef pairs an image digest with the file_id sent for it so a
// rejection only forgets the rejected id.
type codexImageFileRef struct {
	digest [sha256.Size]byte
	fileID string
}

type codexImageCacheEntry struct {
	key       codexImageCacheKey
	fileID    string
	expiresAt time.Time
	inflight  bool
}

type codexImageAccountState struct {
	uploading           bool
	queue               []*codexImageUploadTask
	uploadTimes         []time.Time
	uploadPausedUntil   time.Time
	consecutiveFailures int
	disabledUntil       time.Time
	rejectTimes         []time.Time
}

type codexImageUploadTask struct {
	account           codexImageAccountKey
	digest            [sha256.Size]byte
	data              []byte
	ext               string
	filesURL          string
	headers           http.Header
	client            *http.Client
	maxUploadsPerHour int
}

type codexImageUploadOutcome struct {
	fileID     string
	statusCode int
	retryAfter http.Header
	reason     string
	ok         bool
	rateLimit  bool
	authError  bool
}

type codexImageFilePool struct {
	mu          sync.Mutex
	entries     map[codexImageCacheKey]*list.Element
	lru         *list.List
	accounts    map[codexImageAccountKey]*codexImageAccountState
	queuedBytes int
	active      int

	maxEntries       int
	ttl              time.Duration
	maxGlobalUploads int
	maxQueuedBytes   int
	maxSingleBytes   int

	now                    func() time.Time
	decodeImage            func([]byte) ([]byte, string, string, error)
	retryInterval          time.Duration
	retryTimeout           time.Duration
	step1Timeout           time.Duration
	step2Timeout           time.Duration
	allowInsecureUploadURL bool

	idleCh chan struct{}
}

var (
	codexImageFileSharedOnce sync.Once
	codexImageFileShared     atomic.Pointer[codexImageFilePool]
)

// sharedCodexImageFilePool is the process-wide uploaded image pool. It outlives
// executors replaced by config reloads and starts no background goroutines or
// timers when idle.
func sharedCodexImageFilePool() *codexImageFilePool {
	codexImageFileSharedOnce.Do(func() {
		codexImageFileShared.Store(newCodexImageFilePool())
	})
	return codexImageFileShared.Load()
}

func newCodexImageFilePool() *codexImageFilePool {
	return &codexImageFilePool{
		entries:          make(map[codexImageCacheKey]*list.Element),
		lru:              list.New(),
		accounts:         make(map[codexImageAccountKey]*codexImageAccountState),
		maxEntries:       codexImageFileMaxEntries,
		ttl:              codexImageFileTTL,
		maxGlobalUploads: codexImageMaxGlobalUploads,
		maxQueuedBytes:   codexImageMaxQueuedBytes,
		maxSingleBytes:   codexImageMaxSingleBytes,
		now:              time.Now,
		decodeImage:      decodeCodexImageDataURL,
		retryInterval:    codexImageStep3RetryInterval,
		retryTimeout:     codexImageStep3MaxWait,
		step1Timeout:     codexImageStep1Timeout,
		step2Timeout:     codexImageStep2Timeout,
	}
}

func (e *CodexExecutor) imageFilePool() *codexImageFilePool {
	if e != nil && e.imageFiles != nil {
		return e.imageFiles
	}
	return sharedCodexImageFilePool()
}

func (p *codexImageFilePool) accountStateLocked(account codexImageAccountKey) *codexImageAccountState {
	state := p.accounts[account]
	if state == nil {
		state = &codexImageAccountState{}
		p.accounts[account] = state
	}
	return state
}

// lookup returns image index -> file_id mappings for images already uploaded
// for auth and not yet expired. An upload pause still allows reusing existing
// IDs, while a rejection pause disables both reuse and upload.
func (p *codexImageFilePool) lookup(auth *cliproxyauth.Auth, images []codexInlineImage) map[int]string {
	if p == nil || len(images) == 0 {
		return nil
	}
	account, ok := codexImageAccountKeyFromAuth(auth)
	if !ok {
		return nil
	}
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if state := p.accounts[account]; state != nil && now.Before(state.disabledUntil) {
		return nil
	}
	var out map[int]string
	for i, img := range images {
		key := codexImageCacheKey{account: account, digest: img.digest}
		elem := p.entries[key]
		if elem == nil {
			continue
		}
		entry := elem.Value.(*codexImageCacheEntry)
		if entry.fileID == "" {
			continue
		}
		if !now.Before(entry.expiresAt) {
			if !entry.inflight {
				p.lru.Remove(elem)
				delete(p.entries, key)
			} else {
				entry.fileID = ""
				entry.expiresAt = time.Time{}
			}
			continue
		}
		p.lru.MoveToFront(elem)
		if out == nil {
			out = make(map[int]string)
		}
		out[i] = entry.fileID
	}
	return out
}

// enqueue decodes eligible images from body and schedules background uploads
// for auth without retaining references to body, ctx, gin.Context, or auth.
// It returns how many images were newly queued.
func (p *codexImageFilePool) enqueue(
	ctx context.Context,
	cfg *config.Config,
	auth *cliproxyauth.Auth,
	requestURL string,
	reqHeaders http.Header,
	body []byte,
	images []codexInlineImage,
) int {
	if p == nil || len(images) == 0 || len(body) == 0 {
		return 0
	}
	// Skip uploading when the triggering request carries no User-Agent so
	// Go's HTTP client never substitutes its default identifier.
	if reqHeaders == nil || strings.TrimSpace(reqHeaders.Get("User-Agent")) == "" {
		return 0
	}
	account, ok := codexImageAccountKeyFromAuth(auth)
	if !ok {
		return 0
	}
	filesURL, ok := codexImageFilesURL(requestURL)
	if !ok {
		return 0
	}
	minBytes := cfg.CodexImageFilesMinBytes()
	maxUploadsPerHour := cfg.CodexImageFilesMaxUploadsPerHour()
	now := p.now()

	// Filter candidates before decoding base64 or building an HTTP client.
	p.mu.Lock()
	if !p.accountCanQueueLocked(account, now, maxUploadsPerHour) {
		p.mu.Unlock()
		return 0
	}
	state := p.accounts[account]
	remainingSlots := maxUploadsPerHour
	if state != nil {
		remainingSlots = maxUploadsPerHour - len(state.uploadTimes) - len(state.queue)
	}
	remainingBytes := p.maxQueuedBytes - p.queuedBytes
	seen := make(map[[sha256.Size]byte]struct{}, len(images))
	candidates := make([]codexInlineImage, 0, len(images))
	for _, img := range images {
		if img.urlStart < 0 || img.urlEnd > len(body) || img.urlStart >= img.urlEnd {
			continue
		}
		if _, dup := seen[img.digest]; dup {
			continue
		}
		seen[img.digest] = struct{}{}
		approxCap := codexImageDataURLDecodedCap(img.urlLen())
		// Base64 decoding yields at most approxCap bytes and at least approxCap-2
		// bytes (ignoring padding edge cases), so skip clearly out-of-range images.
		if approxCap > p.maxSingleBytes+3 || approxCap < minBytes {
			continue
		}
		key := codexImageCacheKey{account: account, digest: img.digest}
		if elem := p.entries[key]; elem != nil {
			entry := elem.Value.(*codexImageCacheEntry)
			if entry.inflight || (entry.fileID != "" && now.Before(entry.expiresAt)) {
				continue
			}
		}
		candidates = append(candidates, img)
	}
	p.mu.Unlock()

	if len(candidates) == 0 || remainingSlots <= 0 || remainingBytes <= 0 {
		return 0
	}

	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].urlLen() > candidates[j].urlLen()
	})

	decodeFn := p.decodeImage
	if decodeFn == nil {
		decodeFn = decodeCodexImageDataURL
	}
	type decodedCandidate struct {
		digest [sha256.Size]byte
		data   []byte
		ext    string
	}
	decoded := make([]decodedCandidate, 0, min(len(candidates), remainingSlots))
	plannedBytes := 0
	for _, img := range candidates {
		if len(decoded) >= remainingSlots || plannedBytes >= remainingBytes {
			break
		}
		approxMin := max(codexImageDataURLDecodedCap(img.urlLen())-3, 0)
		if plannedBytes+approxMin > remainingBytes {
			continue
		}
		data, _, ext, err := decodeFn(body[img.urlStart:img.urlEnd])
		if err != nil {
			continue
		}
		if len(data) < minBytes || len(data) > p.maxSingleBytes {
			continue
		}
		if plannedBytes+len(data) > remainingBytes {
			continue
		}
		decoded = append(decoded, decodedCandidate{digest: img.digest, data: data, ext: ext})
		plannedBytes += len(data)
	}
	if len(decoded) == 0 {
		return 0
	}
	sort.Slice(decoded, func(i, j int) bool {
		return len(decoded[i].data) > len(decoded[j].data)
	})

	// detachedCodexImageContext is only used to build the HTTP client on the
	// request goroutine; the background task itself uses context.Background() so
	// queued uploads never pin the request context chain in memory.
	clientCtx := detachedCodexImageContext(ctx)
	client := newCodexImageUploadClient(clientCtx, cfg, auth)
	headers := codexImageUploadHeaders(reqHeaders)
	filesURLCopy := strings.Clone(filesURL)

	p.mu.Lock()
	defer p.mu.Unlock()
	now = p.now()
	if !p.accountCanQueueLocked(account, now, maxUploadsPerHour) {
		return 0
	}
	state = p.accountStateLocked(account)
	pruneTimestamps(&state.uploadTimes, now, codexImageUploadRateWindow)
	room := maxUploadsPerHour - len(state.uploadTimes) - len(state.queue)
	if room <= 0 {
		return 0
	}
	queued := 0
	for _, cand := range decoded {
		if room <= 0 {
			break
		}
		if p.queuedBytes+len(cand.data) > p.maxQueuedBytes {
			continue
		}
		key := codexImageCacheKey{account: account, digest: cand.digest}
		if elem := p.entries[key]; elem != nil {
			entry := elem.Value.(*codexImageCacheEntry)
			if entry.inflight || (entry.fileID != "" && now.Before(entry.expiresAt)) {
				continue
			}
			entry.fileID = ""
			entry.expiresAt = time.Time{}
			entry.inflight = true
			p.lru.MoveToFront(elem)
		} else {
			if !p.evictForInsertLocked() {
				break
			}
			entry := &codexImageCacheEntry{key: key, inflight: true}
			p.entries[key] = p.lru.PushFront(entry)
		}
		state.queue = append(state.queue, &codexImageUploadTask{
			account:           account,
			digest:            cand.digest,
			data:              cand.data,
			ext:               cand.ext,
			filesURL:          filesURLCopy,
			headers:           cloneHeader(headers),
			client:            client,
			maxUploadsPerHour: maxUploadsPerHour,
		})
		p.queuedBytes += len(cand.data)
		room--
		queued++
	}
	p.dispatchLocked(now)
	return queued
}

func (p *codexImageFilePool) accountCanQueueLocked(account codexImageAccountKey, now time.Time, maxUploadsPerHour int) bool {
	if maxUploadsPerHour <= 0 {
		return false
	}
	state := p.accounts[account]
	if state == nil {
		return true
	}
	if now.Before(state.disabledUntil) || now.Before(state.uploadPausedUntil) {
		return false
	}
	pruneTimestamps(&state.uploadTimes, now, codexImageUploadRateWindow)
	return len(state.uploadTimes)+len(state.queue) < maxUploadsPerHour
}

func (p *codexImageFilePool) evictForInsertLocked() bool {
	for len(p.entries) >= p.maxEntries {
		elem := p.lru.Back()
		var victim *list.Element
		for elem != nil {
			entry := elem.Value.(*codexImageCacheEntry)
			if !entry.inflight {
				victim = elem
				break
			}
			elem = elem.Prev()
		}
		if victim == nil {
			return false
		}
		entry := victim.Value.(*codexImageCacheEntry)
		p.lru.Remove(victim)
		delete(p.entries, entry.key)
	}
	return true
}

// recordRejection forgets the file IDs used by a rejected request and pauses
// both replacement and upload for the account: 30 minutes normally, or 24 hours
// on the third rejection within 24 hours.
func (p *codexImageFilePool) recordRejection(auth *cliproxyauth.Auth, used []codexImageFileRef) {
	if p == nil {
		return
	}
	account, ok := codexImageAccountKeyFromAuth(auth)
	if !ok {
		return
	}
	p.recordRejectionForAccount(account, used)
}

func (p *codexImageFilePool) recordRejectionForAccount(account codexImageAccountKey, used []codexImageFileRef) {
	if p == nil {
		return
	}
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()

	for _, ref := range used {
		key := codexImageCacheKey{account: account, digest: ref.digest}
		elem := p.entries[key]
		if elem == nil {
			continue
		}
		entry := elem.Value.(*codexImageCacheEntry)
		if entry.fileID != "" && (ref.fileID == "" || entry.fileID == ref.fileID) {
			if entry.inflight {
				entry.fileID = ""
				entry.expiresAt = time.Time{}
			} else {
				p.lru.Remove(elem)
				delete(p.entries, key)
			}
		}
	}

	state := p.accountStateLocked(account)
	p.clearAccountQueueLocked(state)
	pruneTimestamps(&state.rejectTimes, now, codexImageRejectWindow)
	state.rejectTimes = append(state.rejectTimes, now)

	pause := codexImageRejectPause
	longPause := len(state.rejectTimes) >= codexImageRejectThreshold
	if longPause {
		pause = codexImageRejectLongPause
	}
	until := now.Add(pause)
	if until.After(state.disabledUntil) {
		state.disabledUntil = until
	}
	if longPause {
		log.Warnf("codex image files: auth=%s disabled for 24h after %d rejected file references", account.authID, len(state.rejectTimes))
	}
}

func (p *codexImageFilePool) clearAccountQueueLocked(state *codexImageAccountState) {
	if state == nil || len(state.queue) == 0 {
		return
	}
	for _, task := range state.queue {
		p.queuedBytes -= len(task.data)
		p.clearInflightLocked(codexImageCacheKey{account: task.account, digest: task.digest})
	}
	state.queue = nil
	if p.queuedBytes < 0 {
		p.queuedBytes = 0
	}
}

func (p *codexImageFilePool) clearInflightLocked(key codexImageCacheKey) {
	elem := p.entries[key]
	if elem == nil {
		return
	}
	entry := elem.Value.(*codexImageCacheEntry)
	entry.inflight = false
	if entry.fileID == "" {
		p.lru.Remove(elem)
		delete(p.entries, key)
	}
}

func (p *codexImageFilePool) dispatchLocked(now time.Time) {
	for p.active < p.maxGlobalUploads {
		var chosen *codexImageAccountState
		var chosenIdx int
		for _, state := range p.accounts {
			if state.uploading || len(state.queue) == 0 {
				continue
			}
			if now.Before(state.disabledUntil) || now.Before(state.uploadPausedUntil) {
				p.clearAccountQueueLocked(state)
				continue
			}
			pruneTimestamps(&state.uploadTimes, now, codexImageUploadRateWindow)
			bestIdx := largestCodexImageTaskIndex(state.queue)
			task := state.queue[bestIdx]
			if len(state.uploadTimes) >= task.maxUploadsPerHour {
				p.clearAccountQueueLocked(state)
				continue
			}
			chosen = state
			chosenIdx = bestIdx
			break
		}
		if chosen == nil {
			break
		}
		task := chosen.queue[chosenIdx]
		chosen.queue = append(chosen.queue[:chosenIdx], chosen.queue[chosenIdx+1:]...)
		p.queuedBytes -= len(task.data)
		if p.queuedBytes < 0 {
			p.queuedBytes = 0
		}
		chosen.uploading = true
		chosen.uploadTimes = append(chosen.uploadTimes, now)
		p.active++
		go p.runUpload(task)
	}
	if p.active == 0 && p.idleCh != nil {
		close(p.idleCh)
		p.idleCh = nil
	}
}

func largestCodexImageTaskIndex(queue []*codexImageUploadTask) int {
	best := 0
	for i := 1; i < len(queue); i++ {
		if len(queue[i].data) > len(queue[best].data) {
			best = i
		}
	}
	return best
}

func (p *codexImageFilePool) finishUpload(task *codexImageUploadTask, outcome codexImageUploadOutcome, dur time.Duration) {
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()

	key := codexImageCacheKey{account: task.account, digest: task.digest}
	state := p.accountStateLocked(task.account)
	state.uploading = false
	if p.active > 0 {
		p.active--
	}

	if outcome.ok && outcome.fileID != "" {
		state.consecutiveFailures = 0
		if elem := p.entries[key]; elem != nil {
			entry := elem.Value.(*codexImageCacheEntry)
			entry.inflight = false
			entry.fileID = outcome.fileID
			entry.expiresAt = now.Add(p.ttl)
			p.lru.MoveToFront(elem)
		} else if p.evictForInsertLocked() {
			entry := &codexImageCacheEntry{
				key:       key,
				fileID:    outcome.fileID,
				expiresAt: now.Add(p.ttl),
			}
			p.entries[key] = p.lru.PushFront(entry)
		}
		log.Infof("codex image files: upload auth=%s bytes=%d dur=%s result=ok", task.account.authID, len(task.data), dur.Round(time.Millisecond))
	} else {
		p.clearInflightLocked(key)
		p.clearAccountQueueLocked(state)
		pause := p.uploadFailurePause(state, outcome, now)
		until := now.Add(pause)
		if until.After(state.uploadPausedUntil) {
			state.uploadPausedUntil = until
		}
		result := outcome.reason
		if outcome.statusCode > 0 {
			result = codexImageHTTPStatusResult(outcome.statusCode)
		} else if result == "" {
			result = "error"
		}
		log.Infof("codex image files: upload auth=%s bytes=%d dur=%s result=%s pause=%s", task.account.authID, len(task.data), dur.Round(time.Millisecond), result, pause)
	}
	p.dispatchLocked(now)
}

func (p *codexImageFilePool) uploadFailurePause(state *codexImageAccountState, outcome codexImageUploadOutcome, now time.Time) time.Duration {
	if outcome.rateLimit {
		pause := codexImagePauseRateLimitMin
		if retryAfter := parseHTTPRetryAfterHeader(outcome.retryAfter, now); retryAfter != nil && *retryAfter > pause {
			pause = *retryAfter
		}
		return pause
	}
	if outcome.authError {
		return codexImagePauseAuth
	}
	state.consecutiveFailures++
	shift := min(state.consecutiveFailures-1, 4)
	pause := codexImagePauseTransient << shift
	if pause > codexImagePauseTransientMax {
		return codexImagePauseTransientMax
	}
	return pause
}

func pruneTimestamps(ts *[]time.Time, now time.Time, window time.Duration) {
	kept := (*ts)[:0]
	for _, t := range *ts {
		if now.Sub(t) < window {
			kept = append(kept, t)
		}
	}
	*ts = kept
}
