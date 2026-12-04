package middleware

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
)

func BenchmarkDecompressRequestMiddleware(b *testing.B) {
	gin.SetMode(gin.ReleaseMode)
	payload := bytes.Repeat([]byte(`{"model":"gpt-5","messages":[{"role":"user","content":"hello world"}]}`), 16)

	var gzBuf bytes.Buffer
	gzw := gzip.NewWriter(&gzBuf)
	_, _ = gzw.Write(payload)
	_ = gzw.Close()
	gzBytes := gzBuf.Bytes()

	var zstdBuf bytes.Buffer
	zw, _ := zstd.NewWriter(&zstdBuf)
	_, _ = zw.Write(payload)
	_ = zw.Close()
	zstdBytes := zstdBuf.Bytes()

	engine := gin.New()
	engine.Use(DecompressRequestMiddleware())
	engine.POST("/v1/chat/completions", func(c *gin.Context) {
		n, err := io.Copy(io.Discard, c.Request.Body)
		if err != nil || int(n) != len(payload) {
			c.Status(http.StatusInternalServerError)
			return
		}
		_ = c.Request.Body.Close()
		c.Status(http.StatusOK)
	})

	cases := []struct {
		name     string
		encoding string
		body     []byte
	}{
		{name: "identity", encoding: "", body: payload},
		{name: "gzip", encoding: "gzip", body: gzBytes},
		{name: "zstd", encoding: "zstd", body: zstdBytes},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(tc.body))
				if tc.encoding != "" {
					req.Header.Set("Content-Encoding", tc.encoding)
				}
				rec := httptest.NewRecorder()
				engine.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					b.Fatalf("unexpected status %d", rec.Code)
				}
			}
		})
	}
}
