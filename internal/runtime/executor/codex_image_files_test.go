package executor

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

type fakeImageClock struct {
	mu  sync.Mutex
	now time.Time
}

type codexImageRoundTripFunc func(*http.Request) (*http.Response, error)

func (f codexImageRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newFakeImageClock() *fakeImageClock {
	return &fakeImageClock{now: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)}
}
func (c *fakeImageClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *fakeImageClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newTestImageFilePool(clock *fakeImageClock) *codexImageFilePool {
	p := newCodexImageFilePool()
	p.now = clock.Now
	p.retryInterval = 10 * time.Millisecond
	p.retryTimeout = 2 * time.Second
	p.allowInsecureUploadURL = true
	return p
}

func waitImagePoolIdle(t *testing.T, p *codexImageFilePool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		p.mu.Lock()
		if p.active == 0 {
			p.mu.Unlock()
			return
		}
		if p.idleCh == nil {
			p.idleCh = make(chan struct{})
		}
		ch := p.idleCh
		p.mu.Unlock()
		remaining := time.Until(deadline)
		if remaining <= 0 {
			t.Fatal("timed out waiting for image upload pool to become idle")
		}
		select {
		case <-ch:
		case <-time.After(remaining):
			t.Fatal("timed out waiting for image upload pool to become idle")
		}
	}
}

func makeImageRequestBody(t *testing.T, payloads ...[]byte) ([]byte, []codexInlineImage) {
	t.Helper()
	parts := make([]string, 0, len(payloads))
	for _, payload := range payloads {
		url := "data:image/png;base64," + base64.StdEncoding.EncodeToString(payload)
		parts = append(parts, fmt.Sprintf(`{"type":"input_image","image_url":"%s"}`, url))
	}
	body := []byte(fmt.Sprintf(`{"model":"gpt-5","input":[{"type":"message","content":[%s]}]}`, strings.Join(parts, ",")))
	images := findCodexInlineImages(body)
	if len(images) != len(payloads) {
		t.Fatalf("found %d images, want %d", len(images), len(payloads))
	}
	return body, images
}

func makeTestCodexAuth(id, accountID string) *cliproxyauth.Auth {
	meta := map[string]any{}
	if accountID != "" {
		meta["account_id"] = accountID
	}
	return &cliproxyauth.Auth{ID: id, Metadata: meta}
}

func makeTestCodexUploadConfig(minKB, maxPerHour int) *config.Config {
	return &config.Config{CodexImageFiles: config.CodexImageFilesConfig{Enabled: true, MinImageKB: minKB, MaxUploadsPerHour: maxPerHour}}
}

func captureLogrus(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	origOut, origLevel := log.StandardLogger().Out, log.StandardLogger().Level
	log.SetOutput(&buf)
	log.SetLevel(log.InfoLevel)
	t.Cleanup(func() { log.SetOutput(origOut); log.SetLevel(origLevel) })
	return &buf
}

func TestCodexImageFilesURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"https://chatgpt.com/backend-api/codex/responses", "https://chatgpt.com/backend-api/files", true},
		{"http://127.0.0.1:8080/backend-api/codex/responses", "http://127.0.0.1:8080/backend-api/files", true},
		{"https://chatgpt.com/backend-api/codex/responses/compact", "", false},
		{"https://api.openai.com/v1/responses", "", false},
		{"https://chatgpt.com/backend-api/codex/responses/", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := codexImageFilesURL(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("codexImageFilesURL(%q) = (%q, %t), want (%q, %t)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestCodexImageUploadThreeStepRetryAndRedaction(t *testing.T) {
	clock := newFakeImageClock()
	pool := newTestImageFilePool(clock)
	logs := captureLogrus(t)

	imageBytes := bytes.Repeat([]byte("P"), 4096)
	const secretToken = "sk-super-secret-token-xyz"
	const secretFileID = "file_secret_987654"
	const secretQuery = "sig=super-secret-signature"

	var (
		mu             sync.Mutex
		step1Body      codexImageCreateFileRequest
		step1Headers   http.Header
		step2Body      []byte
		step2Headers   http.Header
		step3Headers   http.Header
		step3Calls     int
		serverBaseURL  string
		secretUploadUL string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/backend-api/files":
			step1Headers = r.Header.Clone()
			if err := json.NewDecoder(r.Body).Decode(&step1Body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			secretUploadUL = serverBaseURL + "/blob/upload?" + secretQuery
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"status":"ok","upload_url":"%s","file_id":"%s","upload_headers":{"x-custom-blob":"yes","Authorization":"Bearer should-not-leak","Cookie":"oai-did=bad"}}`, secretUploadUL, secretFileID)
		case r.Method == http.MethodPut && r.URL.Path == "/blob/upload":
			step2Headers = r.Header.Clone()
			step2Body, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPost && r.URL.Path == "/backend-api/files/"+secretFileID+"/uploaded":
			step3Headers = r.Header.Clone()
			body, _ := io.ReadAll(r.Body)
			if string(body) != "{}" {
				t.Errorf("step3 body = %q, want {}", body)
			}
			step3Calls++
			w.Header().Set("Content-Type", "application/json")
			if step3Calls == 1 {
				_, _ = w.Write([]byte(`{"status":"retry"}`))
				return
			}
			_, _ = w.Write([]byte(`{"status":"success"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	serverBaseURL = srv.URL

	// Gin context on the request must be cleared before hitting background HTTP.
	gin.SetMode(gin.TestMode)
	ginCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	var rtSawGin atomic.Bool
	var rtSawProxy atomic.Bool
	ctx := context.WithValue(context.Background(), util.ContextKeyGin, ginCtx)
	ctx = context.WithValue(ctx, util.ContextKeyRoundTripper, codexImageRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		rtSawProxy.Store(true)
		if r.Context().Value(util.ContextKeyGin) != nil {
			rtSawGin.Store(true)
		}
		return http.DefaultTransport.RoundTrip(r)
	}))

	reqHeaders := http.Header{
		"Authorization":      {"Bearer " + secretToken},
		"Chatgpt-Account-Id": {"acct-1"},
		"Originator":         {"codex_cli_rs"},
		"User-Agent":         {"codex_cli_rs/0.99.0"},
		"Origin":             {"https://chatgpt.com"},
		"Referer":            {"https://chatgpt.com/"},
		"Cookie":             {"oai-did=web-cookie"},
		"Oai-Device-Id":      {"web-device"},
	}

	auth := makeTestCodexAuth("auth-1", "acct-1")
	cfg := makeTestCodexUploadConfig(1, 10)
	body, images := makeImageRequestBody(t, imageBytes)
	pool.enqueue(ctx, cfg, auth, srv.URL+"/backend-api/codex/responses", reqHeaders, body, images)
	waitImagePoolIdle(t, pool)

	if !rtSawProxy.Load() {
		t.Fatal("background upload dropped the context RoundTripper")
	}
	if rtSawGin.Load() {
		t.Fatal("background upload leaked gin.Context")
	}

	// Step 1 assertions.
	if step1Body.FileName != "image.png" || step1Body.FileSize != len(imageBytes) || step1Body.UseCase != "codex" {
		t.Fatalf("unexpected step1 body: %+v", step1Body)
	}
	for _, h := range []struct{ name, want string }{
		{"Authorization", "Bearer " + secretToken},
		{"Chatgpt-Account-Id", "acct-1"},
		{"Originator", "codex_cli_rs"},
		{"User-Agent", "codex_cli_rs/0.99.0"},
		{"Accept", "*/*"},
		{"Content-Type", "application/json"},
	} {
		if got := step1Headers.Get(h.name); got != h.want {
			t.Fatalf("step1 header %s = %q, want %q", h.name, got, h.want)
		}
		if got := step3Headers.Get(h.name); got != h.want {
			t.Fatalf("step3 header %s = %q, want %q", h.name, got, h.want)
		}
	}
	for _, forbidden := range []string{"Origin", "Referer", "Cookie", "Oai-Device-Id"} {
		if step1Headers.Get(forbidden) != "" || step3Headers.Get(forbidden) != "" {
			t.Fatalf("control request leaked forbidden header %s", forbidden)
		}
	}

	// Step 2 assertions.
	if !bytes.Equal(step2Body, imageBytes) {
		t.Fatalf("step2 body length = %d, want %d", len(step2Body), len(imageBytes))
	}
	if step2Headers.Get("X-Ms-Blob-Type") != "BlockBlob" || step2Headers.Get("X-Ms-Client-Request-Id") == "" {
		t.Fatalf("missing required blob headers: %+v", step2Headers)
	}
	if step2Headers.Get("X-Custom-Blob") != "yes" {
		t.Fatalf("step2 missing upload_headers entry: %+v", step2Headers)
	}
	for _, forbidden := range []string{"Authorization", "Chatgpt-Account-Id", "Originator", "Cookie", "User-Agent"} {
		if step2Headers.Get(forbidden) != "" {
			t.Fatalf("step2 leaked account header %s", forbidden)
		}
	}
	if step3Calls != 2 {
		t.Fatalf("step3 calls = %d, want 2 (retry then success)", step3Calls)
	}

	ids := pool.lookup(auth, images)
	if ids[0] != secretFileID {
		t.Fatalf("lookup = %+v, want %q", ids, secretFileID)
	}

	// Logs must never contain file ID, upload URL, query secrets, or token.
	logText := logs.String()
	if !strings.Contains(logText, "auth=auth-1") || !strings.Contains(logText, "result=ok") {
		t.Fatalf("expected upload info log, got:\n%s", logText)
	}
	for _, secret := range []string{secretFileID, secretQuery, secretUploadUL, secretToken, string(imageBytes)} {
		if strings.Contains(logText, secret) {
			t.Fatalf("log leaked sensitive value %q:\n%s", secret, logText)
		}
	}
}

func TestCodexImageUploadRejectsInsecureURL(t *testing.T) {
	clock := newFakeImageClock()
	pool := newTestImageFilePool(clock)
	pool.allowInsecureUploadURL = false
	logs := captureLogrus(t)

	var blobHit atomic.Bool
	const secretUploadURL = "http://blob.example.test/upload?sig=secret-insecure"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/backend-api/files" {
			_, _ = fmt.Fprintf(w, `{"status":"ok","upload_url":"%s","file_id":"file_insecure"}`, secretUploadURL)
			return
		}
		blobHit.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	auth := makeTestCodexAuth("auth-insecure", "acct-1")
	body, images := makeImageRequestBody(t, bytes.Repeat([]byte("I"), 2048))
	pool.enqueue(context.Background(), makeTestCodexUploadConfig(1, 10), auth, srv.URL+"/backend-api/codex/responses", http.Header{"User-Agent": {"codex_cli_rs/0.99.0"}}, body, images)
	waitImagePoolIdle(t, pool)

	if blobHit.Load() {
		t.Fatal("insecure http upload_url must not be called")
	}
	if ids := pool.lookup(auth, images); len(ids) != 0 {
		t.Fatalf("expected no cached file id, got %+v", ids)
	}
	if strings.Contains(logs.String(), "secret-insecure") || strings.Contains(logs.String(), "file_insecure") {
		t.Fatalf("log leaked insecure URL or file id:\n%s", logs.String())
	}
}

func TestCodexImageUploadDedupAndAccountIsolation(t *testing.T) {
	clock := newFakeImageClock()
	pool := newTestImageFilePool(clock)

	var (
		mu       sync.Mutex
		uploads  = map[string]int{}
		fileSeq  atomic.Int64
		startCh  = make(chan struct{})
		releaseC = make(chan struct{})
	)
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/backend-api/files":
			acct := r.Header.Get("Chatgpt-Account-Id")
			mu.Lock()
			uploads[acct]++
			if uploads["acct-a"] == 1 && len(uploads) == 1 {
				select {
				case <-startCh:
				default:
					close(startCh)
				}
			}
			mu.Unlock()
			if acct == "acct-a" {
				<-releaseC
			}
			id := fmt.Sprintf("file_%s_%d", acct, fileSeq.Add(1))
			_, _ = fmt.Fprintf(w, `{"status":"ok","upload_url":"%s/blob/%s","file_id":"%s"}`, srvURL, id, id)
		case r.Method == http.MethodPut:
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/uploaded"):
			_, _ = w.Write([]byte(`{"status":"success"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	cfg := makeTestCodexUploadConfig(1, 10)
	body, images := makeImageRequestBody(t, bytes.Repeat([]byte("D"), 2048))
	authA := makeTestCodexAuth("auth-a", "acct-a")
	authB := makeTestCodexAuth("auth-b", "acct-b")
	authASameIDOtherAcct := makeTestCodexAuth("auth-a", "acct-other")

	// Two concurrent sessions on authA enqueue the same image: upload once.
	pool.enqueue(context.Background(), cfg, authA, srv.URL+"/backend-api/codex/responses", http.Header{"Chatgpt-Account-Id": {"acct-a"}, "User-Agent": {"codex_cli_rs/0.99.0"}}, body, images)
	<-startCh
	pool.enqueue(context.Background(), cfg, authA, srv.URL+"/backend-api/codex/responses", http.Header{"Chatgpt-Account-Id": {"acct-a"}, "User-Agent": {"codex_cli_rs/0.99.0"}}, body, images)
	// Different accounts upload independently and never share IDs.
	pool.enqueue(context.Background(), cfg, authB, srv.URL+"/backend-api/codex/responses", http.Header{"Chatgpt-Account-Id": {"acct-b"}, "User-Agent": {"codex_cli_rs/0.99.0"}}, body, images)
	pool.enqueue(context.Background(), cfg, authASameIDOtherAcct, srv.URL+"/backend-api/codex/responses", http.Header{"Chatgpt-Account-Id": {"acct-other"}, "User-Agent": {"codex_cli_rs/0.99.0"}}, body, images)
	close(releaseC)
	waitImagePoolIdle(t, pool)

	mu.Lock()
	defer mu.Unlock()
	if uploads["acct-a"] != 1 || uploads["acct-b"] != 1 || uploads["acct-other"] != 1 {
		t.Fatalf("unexpected upload counts: %+v", uploads)
	}
	idA := pool.lookup(authA, images)[0]
	idB := pool.lookup(authB, images)[0]
	idOther := pool.lookup(authASameIDOtherAcct, images)[0]
	if idA == "" || idB == "" || idOther == "" || idA == idB || idA == idOther || idB == idOther {
		t.Fatalf("accounts must hold distinct file IDs: A=%q B=%q Other=%q", idA, idB, idOther)
	}
}

func TestCodexImageUploadLargestFirstRateAndQueueLimits(t *testing.T) {
	clock := newFakeImageClock()
	pool := newTestImageFilePool(clock)

	var (
		mu    sync.Mutex
		sizes []int
	)
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/backend-api/files":
			var req codexImageCreateFileRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			sizes = append(sizes, req.FileSize)
			idx := len(sizes)
			mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"status":"ok","upload_url":"%s/blob/%d","file_id":"file_%d"}`, srvURL, idx, idx)
		case r.Method == http.MethodPut:
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/uploaded"):
			_, _ = w.Write([]byte(`{"status":"success"}`))
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	auth := makeTestCodexAuth("auth-limit", "acct-limit")
	cfg := makeTestCodexUploadConfig(1, 2)
	small := bytes.Repeat([]byte("S"), 2000)
	large := bytes.Repeat([]byte("L"), 6000)
	medium := bytes.Repeat([]byte("M"), 4000)
	body, images := makeImageRequestBody(t, small, large, medium)

	// Hourly cap 2 means only the two largest images upload in this hour.
	pool.enqueue(context.Background(), cfg, auth, srv.URL+"/backend-api/codex/responses", http.Header{"User-Agent": {"codex_cli_rs/0.99.0"}}, body, images)
	waitImagePoolIdle(t, pool)

	mu.Lock()
	gotSizes := append([]int(nil), sizes...)
	mu.Unlock()
	if len(gotSizes) != 2 || gotSizes[0] != 6000 || gotSizes[1] != 4000 {
		t.Fatalf("upload sizes = %v, want [6000 4000]", gotSizes)
	}

	// Within the hour, the third image is still blocked.
	pool.enqueue(context.Background(), cfg, auth, srv.URL+"/backend-api/codex/responses", http.Header{"User-Agent": {"codex_cli_rs/0.99.0"}}, body, images)
	waitImagePoolIdle(t, pool)
	mu.Lock()
	if len(sizes) != 2 {
		t.Fatalf("hourly limit breached: sizes = %v", sizes)
	}
	mu.Unlock()

	// After 1 hour, the remaining small image may upload.
	clock.Advance(time.Hour)
	pool.enqueue(context.Background(), cfg, auth, srv.URL+"/backend-api/codex/responses", http.Header{"User-Agent": {"codex_cli_rs/0.99.0"}}, body, images)
	waitImagePoolIdle(t, pool)
	mu.Lock()
	if len(sizes) != 3 || sizes[2] != 2000 {
		t.Fatalf("expected small image after 1h window reset, got %v", sizes)
	}
	mu.Unlock()

	// Queue byte cap: enqueue checks maxQueuedBytes before dispatching, so the
	// first 3000B fits (3000 <= 5000), the second 3000B exceeds 5000 and is
	// skipped, and the 2000B image fits (5000 <= 5000). Once the first 3000B
	// starts uploading, only the 2000B image remains queued.
	pool.maxQueuedBytes = 5000
	started2 := make(chan struct{})
	blockCh := make(chan struct{})
	var (
		mu2            sync.Mutex
		queuedReqSizes []int
	)
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/backend-api/files" {
			var req codexImageCreateFileRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu2.Lock()
			queuedReqSizes = append(queuedReqSizes, req.FileSize)
			first := len(queuedReqSizes) == 1
			mu2.Unlock()
			if first {
				close(started2)
			}
			<-blockCh
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv2.Close()
	authCap := makeTestCodexAuth("auth-cap", "acct-cap")
	bodyCap, imagesCap := makeImageRequestBody(t, bytes.Repeat([]byte("A"), 3000), bytes.Repeat([]byte("B"), 3000), bytes.Repeat([]byte("C"), 2000))
	pool.enqueue(context.Background(), makeTestCodexUploadConfig(1, 10), authCap, srv2.URL+"/backend-api/codex/responses", http.Header{"User-Agent": {"codex_cli_rs/0.99.0"}}, bodyCap, imagesCap)
	<-started2
	pool.mu.Lock()
	queued := len(pool.accounts[codexImageAccountKey{authID: "auth-cap", accountID: "acct-cap"}].queue)
	qb := pool.queuedBytes
	pool.mu.Unlock()
	close(blockCh)
	waitImagePoolIdle(t, pool)
	if qb != 2000 || queued != 1 {
		t.Fatalf("expected queued=1 bytes=2000, got queued=%d bytes=%d", queued, qb)
	}
	pool.mu.Lock()
	qbAfter := pool.queuedBytes
	pool.mu.Unlock()
	if qbAfter != 0 {
		t.Fatalf("expected queuedBytes=0 after failure clears queue, got %d", qbAfter)
	}
	// Failure on the first image must have cleared the remaining queued image.
	mu2.Lock()
	gotCapSizes := append([]int(nil), queuedReqSizes...)
	mu2.Unlock()
	if len(gotCapSizes) != 1 || gotCapSizes[0] != 3000 {
		t.Fatalf("expected queued sibling to be cleared on failure, got uploads %v", gotCapSizes)
	}
}

func TestCodexImageUploadFailurePausesAndReset(t *testing.T) {
	clock := newFakeImageClock()
	pool := newTestImageFilePool(clock)

	var (
		mu          sync.Mutex
		nextStatus  = http.StatusOK
		retryAfter  string
		step1Calls  int
		srvURL      string
		existingIDs = 0
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		status := nextStatus
		ra := retryAfter
		mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/backend-api/files":
			mu.Lock()
			step1Calls++
			mu.Unlock()
			if status != http.StatusOK {
				if ra != "" {
					w.Header().Set("Retry-After", ra)
				}
				w.WriteHeader(status)
				return
			}
			mu.Lock()
			existingIDs++
			id := existingIDs
			mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"status":"ok","upload_url":"%s/blob/%d","file_id":"file_ok_%d"}`, srvURL, id, id)
		case r.Method == http.MethodPut:
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/uploaded"):
			_, _ = w.Write([]byte(`{"status":"success"}`))
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	auth := makeTestCodexAuth("auth-backoff", "acct-backoff")
	cfg := makeTestCodexUploadConfig(1, 50)
	url := srv.URL + "/backend-api/codex/responses"

	// Upload one image first so we can verify paused uploads still reuse it.
	seedBody, seedImgs := makeImageRequestBody(t, bytes.Repeat([]byte("Z"), 2048))
	pool.enqueue(context.Background(), cfg, auth, url, http.Header{"User-Agent": {"codex_cli_rs/0.99.0"}}, seedBody, seedImgs)
	waitImagePoolIdle(t, pool)
	if pool.lookup(auth, seedImgs)[0] == "" {
		t.Fatal("seed image should be cached")
	}

	trigger := func(tag byte, status int, ra string, wantPause time.Duration, cachedImgs []codexInlineImage) {
		t.Helper()
		mu.Lock()
		nextStatus = status
		retryAfter = ra
		before := step1Calls
		mu.Unlock()
		b, imgs := makeImageRequestBody(t, bytes.Repeat([]byte{tag}, 2048))
		pool.enqueue(context.Background(), cfg, auth, url, http.Header{"User-Agent": {"codex_cli_rs/0.99.0"}}, b, imgs)
		waitImagePoolIdle(t, pool)
		mu.Lock()
		after := step1Calls
		mu.Unlock()
		if after != before+1 {
			t.Fatalf("status %d: expected 1 upload attempt, got %d", status, after-before)
		}
		// Existing unexpired file_id remains usable during upload failure pauses.
		if len(cachedImgs) > 0 && pool.lookup(auth, cachedImgs)[0] == "" {
			t.Fatalf("status %d: upload pause must not hide existing cached file_id", status)
		}
		// Just before pause expires: blocked.
		clock.Advance(wantPause - time.Second)
		pool.enqueue(context.Background(), cfg, auth, url, http.Header{"User-Agent": {"codex_cli_rs/0.99.0"}}, b, imgs)
		waitImagePoolIdle(t, pool)
		mu.Lock()
		still := step1Calls
		mu.Unlock()
		if still != after {
			t.Fatalf("status %d: upload ran before pause %s elapsed", status, wantPause)
		}
		clock.Advance(time.Second)
	}

	// 429 without Retry-After (or shorter than 1h) pauses 1h.
	trigger('1', http.StatusTooManyRequests, "120", time.Hour, seedImgs)
	// 429 with Retry-After longer than 1h uses Retry-After.
	trigger('2', http.StatusTooManyRequests, "7200", 2*time.Hour, seedImgs)
	// 403 pauses 6h.
	trigger('3', http.StatusForbidden, "", 6*time.Hour, seedImgs)
	// 500 doubles: 5m -> 10m -> 20m -> 40m -> 60m -> 60m (seedImgs expires past 12h).
	trigger('4', http.StatusInternalServerError, "", 5*time.Minute, seedImgs)
	trigger('5', http.StatusInternalServerError, "", 10*time.Minute, seedImgs)
	trigger('6', http.StatusInternalServerError, "", 20*time.Minute, seedImgs)
	trigger('7', http.StatusInternalServerError, "", 40*time.Minute, seedImgs)
	trigger('8', http.StatusInternalServerError, "", time.Hour, seedImgs)
	trigger('9', http.StatusInternalServerError, "", time.Hour, nil)

	// One success resets consecutive failure count back to 5m.
	mu.Lock()
	nextStatus = http.StatusOK
	retryAfter = ""
	mu.Unlock()
	okBody, okImgs := makeImageRequestBody(t, bytes.Repeat([]byte("K"), 2048))
	pool.enqueue(context.Background(), cfg, auth, url, http.Header{"User-Agent": {"codex_cli_rs/0.99.0"}}, okBody, okImgs)
	waitImagePoolIdle(t, pool)
	trigger('R', http.StatusInternalServerError, "", 5*time.Minute, okImgs)
}

func TestCodexImageRejectionAndExpiration(t *testing.T) {
	clock := newFakeImageClock()
	pool := newTestImageFilePool(clock)
	logs := captureLogrus(t)

	var (
		mu     sync.Mutex
		calls  int
		srvURL string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/backend-api/files":
			mu.Lock()
			calls++
			id := fmt.Sprintf("file_v%d", calls)
			mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"status":"ok","upload_url":"%s/blob/%s","file_id":"%s"}`, srvURL, id, id)
		case r.Method == http.MethodPut:
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/uploaded"):
			_, _ = w.Write([]byte(`{"status":"success"}`))
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	auth := makeTestCodexAuth("auth-reject", "acct-reject")
	cfg := makeTestCodexUploadConfig(1, 50)
	url := srv.URL + "/backend-api/codex/responses"
	body, images := makeImageRequestBody(t, bytes.Repeat([]byte("X"), 2048), bytes.Repeat([]byte("Y"), 2048))

	// Upload two images and verify 12h TTL expiration triggers re-upload.
	pool.enqueue(context.Background(), cfg, auth, url, http.Header{"User-Agent": {"codex_cli_rs/0.99.0"}}, body, images)
	waitImagePoolIdle(t, pool)
	firstID := pool.lookup(auth, images)[0]
	siblingID := pool.lookup(auth, images)[1]
	if firstID == "" || siblingID == "" {
		t.Fatalf("expected both images cached, got first=%q sibling=%q", firstID, siblingID)
	}
	clock.Advance(12*time.Hour - time.Second)
	if got := pool.lookup(auth, images)[0]; got != firstID {
		t.Fatalf("expected %q just before 12h expiry, got %q", firstID, got)
	}
	clock.Advance(time.Second)
	if got := pool.lookup(auth, images); len(got) != 0 {
		t.Fatalf("expected expired file_ids to be dropped, got %+v", got)
	}
	pool.enqueue(context.Background(), cfg, auth, url, http.Header{"User-Agent": {"codex_cli_rs/0.99.0"}}, body, images[:1])
	waitImagePoolIdle(t, pool)
	pool.enqueue(context.Background(), cfg, auth, url, http.Header{"User-Agent": {"codex_cli_rs/0.99.0"}}, body, images[1:])
	waitImagePoolIdle(t, pool)
	activeID := pool.lookup(auth, images)[0]
	activeSiblingID := pool.lookup(auth, images)[1]
	if activeID == firstID || activeID == "" || activeSiblingID == "" {
		t.Fatalf("expected re-uploaded IDs after expiry, got active=%q sibling=%q", activeID, activeSiblingID)
	}

	// First two rejections forget the used id and pause both lookup (even for
	// unrelated cached images) and upload for 30m.
	for i := 1; i <= 2; i++ {
		used := []codexImageFileRef{{digest: images[0].digest, fileID: activeID}}
		pool.recordRejection(auth, used)
		if got := pool.lookup(auth, images); len(got) != 0 {
			t.Fatalf("rejection %d: expected lookup disabled during 30m pause, got %+v", i, got)
		}
		mu.Lock()
		before := calls
		mu.Unlock()
		pool.enqueue(context.Background(), cfg, auth, url, http.Header{"User-Agent": {"codex_cli_rs/0.99.0"}}, body, images[:1])
		waitImagePoolIdle(t, pool)
		mu.Lock()
		after := calls
		mu.Unlock()
		if after != before {
			t.Fatalf("rejection %d: upload ran during 30m pause", i)
		}
		clock.Advance(30 * time.Minute)
		if i == 1 {
			// Unrejected sibling returns after the 30m pause; rejected image stays gone.
			got := pool.lookup(auth, images)
			if got[0] != "" || got[1] != activeSiblingID {
				t.Fatalf("after 30m pause: got %+v, want sibling=%q and rejected cleared", got, activeSiblingID)
			}
		}
	}

	// Third rejection within 24h disables for 24h and logs a warning without the file id.
	pool.recordRejection(auth, []codexImageFileRef{{digest: images[0].digest, fileID: activeID}})
	if !strings.Contains(logs.String(), "disabled for 24h") {
		t.Fatalf("expected 24h warn log, got:\n%s", logs.String())
	}
	if strings.Contains(logs.String(), activeID) {
		t.Fatalf("warn log leaked file_id:\n%s", logs.String())
	}
	clock.Advance(24*time.Hour - time.Second)
	mu.Lock()
	before := calls
	mu.Unlock()
	pool.enqueue(context.Background(), cfg, auth, url, http.Header{"User-Agent": {"codex_cli_rs/0.99.0"}}, body, images[:1])
	waitImagePoolIdle(t, pool)
	mu.Lock()
	if calls != before {
		mu.Unlock()
		t.Fatal("upload ran before 24h rejection pause expired")
	}
	mu.Unlock()
	clock.Advance(time.Second)
	pool.enqueue(context.Background(), cfg, auth, url, http.Header{"User-Agent": {"codex_cli_rs/0.99.0"}}, body, images[:1])
	waitImagePoolIdle(t, pool)
	if got := pool.lookup(auth, images)[0]; got == "" || got == activeID {
		t.Fatalf("expected upload to resume after 24h pause, got %q", got)
	}
}

func TestCodexImageUploadTransportErrorRedaction(t *testing.T) {
	clock := newFakeImageClock()
	pool := newTestImageFilePool(clock)
	logs := captureLogrus(t)

	const secretFileID = "file_neterr_secret"
	const secretQuery = "sig=neterr-signature"
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/backend-api/files" {
			_, _ = fmt.Fprintf(w, `{"status":"ok","upload_url":"%s/blob?%s","file_id":"%s"}`, srvURL, secretQuery, secretFileID)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	ctx := context.WithValue(context.Background(), util.ContextKeyRoundTripper, codexImageRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPut {
			return nil, fmt.Errorf("dial failed for %s", r.URL.String())
		}
		return http.DefaultTransport.RoundTrip(r)
	}))

	auth := makeTestCodexAuth("auth-neterr", "acct-neterr")
	body, images := makeImageRequestBody(t, bytes.Repeat([]byte("N"), 2048))
	pool.enqueue(ctx, makeTestCodexUploadConfig(1, 10), auth, srv.URL+"/backend-api/codex/responses", http.Header{"User-Agent": {"codex_cli_rs/0.99.0"}}, body, images)
	waitImagePoolIdle(t, pool)

	logText := logs.String()
	if !strings.Contains(logText, "step2_network_error") {
		t.Fatalf("expected safe transport failure tag, got:\n%s", logText)
	}
	for _, secret := range []string{secretFileID, secretQuery, "/blob?"} {
		if strings.Contains(logText, secret) {
			t.Fatalf("transport error log leaked %q:\n%s", secret, logText)
		}
	}
}
