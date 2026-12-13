package middleware

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/andybalholm/brotli"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/api/bodyutil"
)

func zstdRequestBody(t *testing.T, raw []byte) []byte {
	t.Helper()
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatalf("zstd.NewWriter: %v", err)
	}
	defer encoder.Close()
	return encoder.EncodeAll(raw, nil)
}

func gzipRequestBody(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := gzip.NewWriter(&buf)
	if _, err := writer.Write(raw); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func brotliRequestBody(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := brotli.NewWriter(&buf)
	if _, err := writer.Write(raw); err != nil {
		t.Fatalf("brotli write: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("brotli close: %v", err)
	}
	return buf.Bytes()
}

func deflateRequestBody(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := zlib.NewWriter(&buf)
	if _, err := writer.Write(raw); err != nil {
		t.Fatalf("deflate write: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("deflate close: %v", err)
	}
	return buf.Bytes()
}

func TestDecompressRequestMiddlewareDecodesSupportedContentEncodings(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousLimit := bodyutil.ModelRequestBodyLimit()
	t.Cleanup(func() { bodyutil.SetModelRequestBodyLimit(previousLimit) })
	bodyutil.SetModelRequestBodyLimit(1 << 20)

	raw := []byte(`{"model":"gpt-5.5","input":"hello","stream":true}`)
	tests := []struct {
		name     string
		encoding string
		body     []byte
	}{
		{name: "gzip", encoding: "gzip", body: gzipRequestBody(t, raw)},
		{name: "x-gzip", encoding: "x-gzip", body: gzipRequestBody(t, raw)},
		{name: "br", encoding: "br", body: brotliRequestBody(t, raw)},
		{name: "zstd", encoding: "zstd", body: zstdRequestBody(t, raw)},
		{name: "deflate", encoding: "deflate", body: deflateRequestBody(t, raw)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := gin.New()
			r.Use(DecompressRequestMiddleware())
			r.POST("/v1/responses", func(c *gin.Context) {
				body, err := bodyutil.ReadRequestBody(c, bodyutil.ModelRequestBodyLimit())
				if err != nil {
					t.Fatalf("ReadRequestBody: %v", err)
				}
				if got := c.GetHeader("Content-Encoding"); got != "" {
					t.Fatalf("Content-Encoding = %q, want empty", got)
				}
				if string(body) != string(raw) {
					t.Fatalf("decoded body = %q, want %q", body, raw)
				}
				c.Status(http.StatusNoContent)
			})

			req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Content-Encoding", tt.encoding)
			w := httptest.NewRecorder()

			r.ServeHTTP(w, req)

			if w.Code != http.StatusNoContent {
				t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
			}
		})
	}
}

func TestDecompressRequestMiddlewareDetectsZstdWithoutHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousLimit := bodyutil.ModelRequestBodyLimit()
	t.Cleanup(func() { bodyutil.SetModelRequestBodyLimit(previousLimit) })
	bodyutil.SetModelRequestBodyLimit(1 << 20)

	raw := []byte(`{"model":"gpt-5.5","input":"hello","stream":true}`)
	r := gin.New()
	r.Use(DecompressRequestMiddleware())
	r.POST("/v1/responses", func(c *gin.Context) {
		body, err := bodyutil.ReadRequestBody(c, bodyutil.ModelRequestBodyLimit())
		if err != nil {
			t.Fatalf("ReadRequestBody: %v", err)
		}
		if c.GetHeader("Content-Encoding") != "" {
			t.Fatalf("Content-Encoding was not cleared")
		}
		if string(body) != string(raw) {
			t.Fatalf("decoded body = %q, want %q", body, raw)
		}
		c.Status(http.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(zstdRequestBody(t, raw)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	r.ServeHTTP(w, req)

	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}
}

func TestDecompressRequestMiddlewareRejectsUnsupportedEncoding(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(DecompressRequestMiddleware())
	r.POST("/v1/responses", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader([]byte("{}")))
	req.Header.Set("Content-Encoding", "snappy")
	w := httptest.NewRecorder()

	r.ServeHTTP(w, req)

	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("status = %d, want %d; body=%s", w.Code, http.StatusUnsupportedMediaType, w.Body.String())
	}
}

type trackingReadCloser struct {
	io.Reader
	closes atomic.Int32
}

func (t *trackingReadCloser) Close() error {
	t.closes.Add(1)
	return nil
}

func TestDecompressRequestMiddlewareReleasesBodyAndPoolsOnEarly401Abort(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousLimit := bodyutil.ModelRequestBodyLimit()
	t.Cleanup(func() { bodyutil.SetModelRequestBodyLimit(previousLimit) })
	bodyutil.SetModelRequestBodyLimit(1 << 20)

	// Disable GC briefly so sync.Pool items returned on middleware exit are not
	// swept before the assertion checks that each pool received its reader back.
	prevGC := debug.SetGCPercent(-1)
	t.Cleanup(func() { debug.SetGCPercent(prevGC) })

	raw := []byte(`{"model":"gpt-5.5","input":"unauthorized"}`)
	cases := []struct {
		name     string
		encoding string
		body     []byte
		pool     *sync.Pool
	}{
		{name: "identity", encoding: "", body: raw, pool: &decompressBufioPool},
		{name: "gzip", encoding: "gzip", body: gzipRequestBody(t, raw), pool: &decompressGzipPool},
		{name: "zstd", encoding: "zstd", body: zstdRequestBody(t, raw), pool: &decompressZstdPool},
		{name: "br", encoding: "br", body: brotliRequestBody(t, raw), pool: &decompressBufioPool},
		{name: "deflate", encoding: "deflate", body: deflateRequestBody(t, raw), pool: &decompressBufioPool},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Count bufio allocations from decompressBufioPool; after the first
			// early-401 request releases its reader, a second request must reuse it.
			var bufioCreated atomic.Int32
			origBufioNew := decompressBufioPool.New
			decompressBufioPool.New = func() any {
				bufioCreated.Add(1)
				return origBufioNew()
			}
			t.Cleanup(func() { decompressBufioPool.New = origBufioNew })

			// Drain pools without a New func so we can assert deterministic return.
			if tc.pool != &decompressBufioPool {
				for tc.pool.Get() != nil {
				}
			}

			r := gin.New()
			r.Use(DecompressRequestMiddleware())
			// Downstream auth middleware aborts 401 without reading or closing c.Request.Body.
			r.POST("/v1/responses", func(c *gin.Context) {
				c.AbortWithStatus(http.StatusUnauthorized)
			})

			runAbortReq := func() {
				body := &trackingReadCloser{Reader: bytes.NewReader(tc.body)}
				req := httptest.NewRequest(http.MethodPost, "/v1/responses", body)
				req.Header.Set("Content-Type", "application/json")
				if tc.encoding != "" {
					req.Header.Set("Content-Encoding", tc.encoding)
				}
				w := httptest.NewRecorder()
				r.ServeHTTP(w, req)

				if w.Code != http.StatusUnauthorized {
					t.Fatalf("status = %d, want 401", w.Code)
				}
				if got := body.closes.Load(); got != 1 {
					t.Fatalf("underlying rawBody.Close() called %d times, want 1", got)
				}
				// Calling Close() again on c.Request.Body must remain idempotent.
				_ = req.Body.Close()
				if got := body.closes.Load(); got != 1 {
					t.Fatalf("underlying rawBody.Close() called %d times after second Close, want 1", got)
				}
			}

			// Go's -race detector intentionally drops ~25% of sync.Pool.Put calls,
			// so run a small batch and assert both deterministic rawBody.Close() on
			// every abort and actual pool reuse across the batch.
			const attempts = 16
			poolReturnedHits := 0
			beforeBatch := bufioCreated.Load()
			for i := 0; i < attempts; i++ {
				runAbortReq()
				if tc.pool != &decompressBufioPool {
					if returned := tc.pool.Get(); returned != nil {
						poolReturnedHits++
						tc.pool.Put(returned)
					}
				}
			}
			if tc.pool != &decompressBufioPool && poolReturnedHits == 0 {
				t.Fatalf("expected pooled %s reader to be returned on early 401 abort across %d requests", tc.name, attempts)
			}
			if allocated := bufioCreated.Load() - beforeBatch; allocated >= attempts {
				t.Fatalf("all %d early-401 requests allocated fresh bufio.Readers (%d); pool reader was not returned", attempts, allocated)
			}
		})
	}
}
