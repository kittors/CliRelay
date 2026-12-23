package executor

import (
	"bytes"
	"context"
	"net/http"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	"github.com/tidwall/gjson"
)

// codexImageFilesRequestLogKey carries a request's codex_image_files summary to
// the request log (usage_request_details.go). Counts only, never file IDs.
const codexImageFilesRequestLogKey = "cliproxy.request_log.codex_image_files"

type codexImageFilesRecord struct {
	mu         sync.Mutex
	Images     int  `json:"images,omitempty"`
	Replaced   int  `json:"replaced,omitempty"`
	SavedBytes int  `json:"saved_bytes,omitempty"`
	Queued     int  `json:"queued,omitempty"`
	Rejected   bool `json:"rejected,omitempty"`
}

func (r *codexImageFilesRecord) update(change func(*codexImageFilesRecord)) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	change(r)
}

func (r *codexImageFilesRecord) snapshot() map[string]any {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Images == 0 && r.Replaced == 0 && r.SavedBytes == 0 && r.Queued == 0 && !r.Rejected {
		return nil
	}
	out := make(map[string]any, 5)
	if r.Images != 0 {
		out["images"] = r.Images
	}
	if r.Replaced != 0 {
		out["replaced"] = r.Replaced
	}
	if r.SavedBytes != 0 {
		out["saved_bytes"] = r.SavedBytes
	}
	if r.Queued != 0 {
		out["queued"] = r.Queued
	}
	if r.Rejected {
		out["rejected"] = true
	}
	return out
}

func attachCodexImageFilesRecord(ctx context.Context, record *codexImageFilesRecord) {
	if ginCtx, ok := ctx.Value(util.ContextKeyGin).(*gin.Context); ok && ginCtx != nil {
		ginCtx.Set(codexImageFilesRequestLogKey, record)
	}
}

func codexImageFilesRecordFromContext(ginCtx *gin.Context) map[string]any {
	if ginCtx == nil {
		return nil
	}
	value, exists := ginCtx.Get(codexImageFilesRequestLogKey)
	if !exists {
		return nil
	}
	record, ok := value.(*codexImageFilesRecord)
	if !ok {
		return nil
	}
	return record.snapshot()
}

// codexImageFilesTurn tracks inline image scanning, file_id replacement,
// background upload queueing, and dead-file rejection handling for one Codex
// Responses request. A nil turn leaves the transport path byte-identical.
type codexImageFilesTurn struct {
	pool       *codexImageFilePool
	cfg        *config.Config
	auth       *cliproxyauth.Auth
	account    codexImageAccountKey
	ctx        context.Context
	requestURL string
	reqHeaders http.Header
	origBody   []byte
	record     *codexImageFilesRecord

	scannedAll    bool
	images        []codexInlineImage
	replacedBody  []byte
	replaced      map[int]string
	usedRefs      []codexImageFileRef
	savedBytes    int
	forceInline   bool
	wsRejected    bool
	wsUsedRefs    []codexImageFileRef
	rejected      bool
	queuedDone    bool
	streamCheckMu sync.Mutex
}

func (e *CodexExecutor) beginCodexImageFilesTurn(execCtx *ExecutionContext, httpReq *http.Request, sentBody []byte) *codexImageFilesTurn {
	if e == nil || execCtx == nil || httpReq == nil || httpReq.URL == nil {
		return nil
	}
	if !e.cfg.CodexImageFilesEnabledForKey(apiKeyFromContext(execCtx.Context)) {
		return nil
	}
	// Clear any prior attempt's record once the feature applies to this caller
	// so switching from an OAuth account to an ineligible account leaves no stale stats.
	attachCodexImageFilesRecord(execCtx.Context, nil)
	if !isCodexOAuthAdmissionAuth(execCtx.Auth) {
		return nil
	}
	account, ok := codexImageAccountKeyFromAuth(execCtx.Auth)
	if !ok {
		return nil
	}
	requestURL := httpReq.URL.String()
	if _, ok := codexImageFilesURL(requestURL); !ok {
		return nil
	}
	if !bytes.Contains(sentBody, codexImageDataURLMarker) {
		return nil
	}
	record := &codexImageFilesRecord{}
	attachCodexImageFilesRecord(execCtx.Context, record)
	return &codexImageFilesTurn{
		pool:       e.imageFilePool(),
		cfg:        e.cfg,
		auth:       execCtx.Auth,
		account:    account,
		ctx:        execCtx.Context,
		requestURL: requestURL,
		reqHeaders: httpReq.Header,
		origBody:   sentBody,
		record:     record,
	}
}

// prepareFull lazily scans the whole body once, looks up cached file IDs, and
// builds a replaced copy when at least one image has a live file ID.
func (t *codexImageFilesTurn) prepareFull() ([]byte, []codexImageFileRef) {
	if t == nil {
		return nil, nil
	}
	if t.forceInline {
		return t.origBody, nil
	}
	if !t.scannedAll {
		t.scannedAll = true
		t.images = findCodexInlineImages(t.origBody)
		t.record.update(func(r *codexImageFilesRecord) { r.Images = len(t.images) })
		t.replaced = t.pool.lookup(t.auth, t.images)
		if len(t.replaced) > 0 {
			t.replacedBody = replaceCodexInlineImages(t.origBody, t.images, t.replaced)
			t.savedBytes = len(t.origBody) - len(t.replacedBody)
			t.usedRefs = make([]codexImageFileRef, 0, len(t.replaced))
			for idx, fileID := range t.replaced {
				if idx >= 0 && idx < len(t.images) && fileID != "" {
					t.usedRefs = append(t.usedRefs, codexImageFileRef{digest: t.images[idx].digest, fileID: fileID})
				}
			}
			t.record.update(func(r *codexImageFilesRecord) {
				r.Replaced = len(t.usedRefs)
				r.SavedBytes = t.savedBytes
			})
		} else {
			t.replacedBody = t.origBody
		}
	}
	return t.replacedBody, t.usedRefs
}

// enqueueAfterAccept queues only the images that actually went out inline on
// an accepted turn. Incremental turns scan only newItems, never the full body.
func (t *codexImageFilesTurn) enqueueAfterAccept(full bool, newItems []codexIncrementalInputItem) {
	if t == nil || t.queuedDone {
		return
	}
	t.queuedDone = true
	var toQueue []codexInlineImage
	if full {
		if !t.scannedAll {
			t.scannedAll = true
			t.images = findCodexInlineImages(t.origBody)
			t.record.update(func(r *codexImageFilesRecord) { r.Images = len(t.images) })
		}
		if len(t.replaced) == 0 || t.forceInline {
			toQueue = t.images
		} else {
			toQueue = make([]codexInlineImage, 0, len(t.images)-len(t.replaced))
			for i, img := range t.images {
				if t.replaced[i] == "" {
					toQueue = append(toQueue, img)
				}
			}
		}
	} else {
		newImages := findCodexInlineImagesInItems(t.origBody, newItems)
		t.record.update(func(r *codexImageFilesRecord) { r.Images = len(newImages) })
		toQueue = newImages
	}
	queued := t.pool.enqueue(t.ctx, t.cfg, t.auth, t.requestURL, t.reqHeaders, t.origBody, toQueue)
	if queued > 0 {
		t.record.update(func(r *codexImageFilesRecord) { r.Queued = queued })
	}
	// Release request-scoped references so a streaming turn only retains the
	// compact account key, usedRefs, and record.
	t.origBody = nil
	t.reqHeaders = nil
	t.ctx = nil
	t.auth = nil
	t.images = nil
	t.replacedBody = nil
	t.replaced = nil
}

func (t *codexImageFilesTurn) markRejected(used []codexImageFileRef) {
	if t == nil || len(used) == 0 {
		return
	}
	t.streamCheckMu.Lock()
	if t.rejected {
		t.streamCheckMu.Unlock()
		return
	}
	t.rejected = true
	t.streamCheckMu.Unlock()
	t.pool.recordRejectionForAccount(t.account, used)
	t.record.update(func(r *codexImageFilesRecord) { r.Rejected = true })
}

func (t *codexImageFilesTurn) recordStreamRejection(payload []byte) {
	if t == nil || t.forceInline || len(t.usedRefs) == 0 {
		return
	}
	if !isCodexDeadFileEvent(payload) {
		return
	}
	t.markRejected(t.usedRefs)
}

func isCodexDeadFileEvent(payload []byte) bool {
	status := int(gjson.GetBytes(payload, "status").Int())
	if status == 0 {
		status = int(gjson.GetBytes(payload, "status_code").Int())
	}
	if status < http.StatusBadRequest {
		// Upstream response.failed and websocket error events often omit HTTP
		// status and error.type (carrying only code and message); fall back to
		// 400 so dead-file wording matches instead of defaulting to 502.
		status = http.StatusBadRequest
	}
	message := codexResponsesFailedField(payload, "response.error.message", "error.message", "message")
	return cliproxyauth.IsDeadFileReference(status, message)
}
