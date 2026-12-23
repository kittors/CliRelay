package executor

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
)

func TestCodexImageUploadTaskDropsRequestContext(t *testing.T) {
	type sentinelKey struct{}
	clock := newFakeImageClock()
	pool := newTestImageFilePool(clock)

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/backend-api/files":
			_, _ = fmt.Fprintf(w, `{"status":"ok","upload_url":"%s/blob","file_id":"file_ctx"}`, srvURL)
		case r.Method == http.MethodPut && r.URL.Path == "/blob":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/backend-api/files/file_ctx/uploaded":
			_, _ = w.Write([]byte(`{"status":"success"}`))
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	gin.SetMode(gin.TestMode)
	ginCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	var sawSentinel atomic.Bool
	var sawGin atomic.Bool
	var sawRequests atomic.Int64
	ctx := context.WithValue(context.Background(), sentinelKey{}, "request-payload")
	ctx = context.WithValue(ctx, util.ContextKeyGin, ginCtx)
	ctx = context.WithValue(ctx, util.ContextKeyRoundTripper, codexImageRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		sawRequests.Add(1)
		if r.Context().Value(sentinelKey{}) != nil {
			sawSentinel.Store(true)
		}
		if r.Context().Value(util.ContextKeyGin) != nil {
			sawGin.Store(true)
		}
		return http.DefaultTransport.RoundTrip(r)
	}))

	auth := makeTestCodexAuth("auth-ctx", "acct-ctx")
	body, images := makeImageRequestBody(t, bytes.Repeat([]byte("C"), 2048))
	headers := http.Header{"User-Agent": {"codex_cli_rs/0.99.0"}}
	pool.enqueue(ctx, makeTestCodexUploadConfig(1, 10), auth, srv.URL+"/backend-api/codex/responses", headers, body, images)
	waitImagePoolIdle(t, pool)

	if sawRequests.Load() != 3 {
		t.Fatalf("expected 3 upload requests through injected transport, got %d", sawRequests.Load())
	}
	if sawSentinel.Load() {
		t.Fatal("background upload task retained the request context chain")
	}
	if sawGin.Load() {
		t.Fatal("background upload task retained gin.Context")
	}
}

func TestCodexImageUploadDoesNotFollowRedirects(t *testing.T) {
	for _, step := range []int{1, 2, 3} {
		t.Run(fmt.Sprintf("step%d", step), func(t *testing.T) {
			clock := newFakeImageClock()
			pool := newTestImageFilePool(clock)
			var redirected atomic.Bool
			var srvURL string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/redirect-target":
					redirected.Store(true)
					w.WriteHeader(http.StatusOK)
				case r.Method == http.MethodPost && r.URL.Path == "/backend-api/files":
					if step == 1 {
						http.Redirect(w, r, srvURL+"/redirect-target", http.StatusFound)
						return
					}
					_, _ = fmt.Fprintf(w, `{"status":"ok","upload_url":"%s/blob","file_id":"file_redir"}`, srvURL)
				case r.Method == http.MethodPut && r.URL.Path == "/blob":
					if step == 2 {
						http.Redirect(w, r, srvURL+"/redirect-target", http.StatusFound)
						return
					}
					w.WriteHeader(http.StatusOK)
				case r.Method == http.MethodPost && r.URL.Path == "/backend-api/files/file_redir/uploaded":
					if step == 3 {
						http.Redirect(w, r, srvURL+"/redirect-target", http.StatusFound)
						return
					}
					_, _ = w.Write([]byte(`{"status":"success"}`))
				}
			}))
			defer srv.Close()
			srvURL = srv.URL

			auth := makeTestCodexAuth(fmt.Sprintf("auth-redir-%d", step), "acct-redir")
			body, images := makeImageRequestBody(t, bytes.Repeat([]byte("R"), 2048))
			headers := http.Header{"User-Agent": {"codex_cli_rs/0.99.0"}}
			pool.enqueue(context.Background(), makeTestCodexUploadConfig(1, 10), auth, srv.URL+"/backend-api/codex/responses", headers, body, images)
			waitImagePoolIdle(t, pool)

			if redirected.Load() {
				t.Fatalf("step %d followed a 3xx redirect", step)
			}
			if got := pool.lookup(auth, images); len(got) != 0 {
				t.Fatalf("step %d redirect must count as failure, got cached %+v", step, got)
			}
		})
	}
}

func TestCodexImageUploadRequiresUserAgent(t *testing.T) {
	clock := newFakeImageClock()
	pool := newTestImageFilePool(clock)
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	auth := makeTestCodexAuth("auth-noua", "acct-noua")
	body, images := makeImageRequestBody(t, bytes.Repeat([]byte("U"), 2048))
	for _, headers := range []http.Header{nil, {}, {"User-Agent": {"   "}}} {
		if queued := pool.enqueue(context.Background(), makeTestCodexUploadConfig(1, 10), auth, srv.URL+"/backend-api/codex/responses", headers, body, images); queued != 0 {
			t.Fatalf("headers %+v queued %d images, want 0", headers, queued)
		}
	}
	waitImagePoolIdle(t, pool)
	if hits.Load() != 0 {
		t.Fatalf("expected 0 upload requests without User-Agent, got %d", hits.Load())
	}
}

func TestCodexImageEnqueueStopsDecodingAtBudgets(t *testing.T) {
	clock := newFakeImageClock()
	pool := newTestImageFilePool(clock)
	pool.maxQueuedBytes = 5000
	var decodeCalls atomic.Int64
	pool.decodeImage = func(raw []byte) ([]byte, string, string, error) {
		decodeCalls.Add(1)
		return decodeCodexImageDataURL(raw)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	headers := http.Header{"User-Agent": {"codex_cli_rs/0.99.0"}}
	// Byte budget: 3000B fits, second 3000B exceeds 5000B and must not be decoded, 2000B fits.
	authBytes := makeTestCodexAuth("auth-budget-bytes", "acct-b1")
	bodyBytes, imgsBytes := makeImageRequestBody(t, bytes.Repeat([]byte("A"), 3000), bytes.Repeat([]byte("B"), 3000), bytes.Repeat([]byte("C"), 2000))
	if queued := pool.enqueue(context.Background(), makeTestCodexUploadConfig(1, 10), authBytes, srv.URL+"/backend-api/codex/responses", headers, bodyBytes, imgsBytes); queued != 2 {
		t.Fatalf("byte budget queued = %d, want 2", queued)
	}
	waitImagePoolIdle(t, pool)
	if got := decodeCalls.Load(); got != 2 {
		t.Fatalf("byte budget decode calls = %d, want 2 (skipped overflowing candidate)", got)
	}

	// Count budget: hourly limit 1 must stop decoding after the first eligible image.
	decodeCalls.Store(0)
	pool.maxQueuedBytes = 64 << 20
	authCount := makeTestCodexAuth("auth-budget-count", "acct-b2")
	bodyCount, imgsCount := makeImageRequestBody(t, bytes.Repeat([]byte("1"), 2000), bytes.Repeat([]byte("2"), 3000), bytes.Repeat([]byte("3"), 4000))
	if queued := pool.enqueue(context.Background(), makeTestCodexUploadConfig(1, 1), authCount, srv.URL+"/backend-api/codex/responses", headers, bodyCount, imgsCount); queued != 1 {
		t.Fatalf("count budget queued = %d, want 1", queued)
	}
	waitImagePoolIdle(t, pool)
	if got := decodeCalls.Load(); got != 1 {
		t.Fatalf("count budget decode calls = %d, want 1", got)
	}
}

type countingZeroReader struct {
	remaining int64
	readBytes int64
}

func (r *countingZeroReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	n := int64(len(p))
	if n > r.remaining {
		n = r.remaining
	}
	r.remaining -= n
	r.readBytes += n
	return int(n), nil
}

func TestCodexImageDiscardBodyIsBounded(t *testing.T) {
	const tenMB = 10 << 20
	r := &countingZeroReader{remaining: tenMB}
	discardLimitedBody(r)
	if r.readBytes != codexImageMaxDiscardBytes {
		t.Fatalf("discardLimitedBody read %d bytes, want %d", r.readBytes, codexImageMaxDiscardBytes)
	}

	r2 := &countingZeroReader{remaining: tenMB}
	data, err := readLimitedBody(r2, 128)
	if err != nil {
		t.Fatalf("readLimitedBody error = %v", err)
	}
	if len(data) != 128 || r2.readBytes != 128+codexImageMaxDiscardBytes {
		t.Fatalf("readLimitedBody got len=%d read=%d, want 128 and %d", len(data), r2.readBytes, 128+codexImageMaxDiscardBytes)
	}
}
