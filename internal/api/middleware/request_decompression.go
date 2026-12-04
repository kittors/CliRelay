package middleware

import (
	"bufio"
	"compress/gzip"
	"compress/zlib"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/api/bodyutil"
)

var (
	decompressBufioPool = sync.Pool{
		New: func() any { return bufio.NewReaderSize(nil, 4096) },
	}
	decompressGzipPool = sync.Pool{}
	decompressZstdPool = sync.Pool{}
)

func acquireBufioReader(r io.Reader) *bufio.Reader {
	br := decompressBufioPool.Get().(*bufio.Reader)
	br.Reset(r)
	return br
}

func releaseBufioReader(br *bufio.Reader) {
	if br == nil {
		return
	}
	br.Reset(nil)
	decompressBufioPool.Put(br)
}

func acquireGzipReader(r io.Reader) (*gzip.Reader, error) {
	if pooled := decompressGzipPool.Get(); pooled != nil {
		gr := pooled.(*gzip.Reader)
		if err := gr.Reset(r); err != nil {
			decompressGzipPool.Put(gr)
			return nil, err
		}
		return gr, nil
	}
	return gzip.NewReader(r)
}

func releaseGzipReader(gr *gzip.Reader) {
	if gr == nil {
		return
	}
	_ = gr.Close()
	decompressGzipPool.Put(gr)
}

func acquireZstdDecoder(r io.Reader) (*zstd.Decoder, error) {
	if pooled := decompressZstdPool.Get(); pooled != nil {
		dec := pooled.(*zstd.Decoder)
		if err := dec.Reset(r); err != nil {
			_ = dec.Reset(nil)
			decompressZstdPool.Put(dec)
			return nil, err
		}
		return dec, nil
	}
	// Cap decoder window, memory, and goroutine concurrency so tiny crafted
	// frames cannot allocate multi-hundred-MiB windows before outputting bytes.
	return zstd.NewReader(
		r,
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderMaxWindow(8<<20),
		zstd.WithDecoderMaxMemory(32<<20),
	)
}

func releaseZstdDecoder(dec *zstd.Decoder) {
	if dec == nil {
		return
	}
	_ = dec.Reset(nil)
	decompressZstdPool.Put(dec)
}

type decompressedReadCloser struct {
	io.Reader
	once    sync.Once
	closeFn func() error
}

func (r *decompressedReadCloser) Close() error {
	var err error
	r.once.Do(func() {
		if r.closeFn != nil {
			err = r.closeFn()
		}
	})
	return err
}

// DecompressRequestMiddleware normalizes compressed API request bodies before
// downstream middlewares inspect them. Limits are enforced on both the inbound
// compressed stream and the decoded stream to prevent oversized requests and
// decompression bombs.
func DecompressRequestMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c == nil || c.Request == nil || c.Request.Body == nil || c.Request.Method == http.MethodGet {
			c.Next()
			return
		}

		limit := bodyutil.ModelRequestBodyLimit()
		origBody := c.Request.Body
		rawBody := http.MaxBytesReader(c.Writer, origBody, limit)
		br := acquireBufioReader(rawBody)

		encoding := strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Encoding")))
		if encoding == "" || encoding == "identity" {
			if peek, _ := br.Peek(4); len(peek) >= 2 && peek[0] == 0x1f && peek[1] == 0x8b {
				encoding = "gzip"
			} else if len(peek) >= 4 && peek[0] == 0x28 && peek[1] == 0xb5 && peek[2] == 0x2f && peek[3] == 0xfd {
				encoding = "zstd"
			}
		}

		wrapDecoded := func(body io.ReadCloser) io.ReadCloser {
			return http.MaxBytesReader(c.Writer, body, limit)
		}
		clearDecodedHeaders := func() {
			c.Request.Header.Del("Content-Encoding")
			c.Request.Header.Del("Content-Length")
			c.Request.ContentLength = -1
		}
		abortInvalidEncoding := func(message string, status int) {
			releaseBufioReader(br)
			_ = rawBody.Close()
			c.AbortWithStatusJSON(status, gin.H{
				"error": gin.H{
					"message": message,
					"type":    "invalid_request_error",
				},
			})
		}

		switch encoding {
		case "", "identity":
			c.Request.Body = &decompressedReadCloser{
				Reader: br,
				closeFn: func() error {
					releaseBufioReader(br)
					return rawBody.Close()
				},
			}
		case "gzip", "x-gzip":
			reader, err := acquireGzipReader(br)
			if err != nil {
				abortInvalidEncoding("invalid gzip request body", http.StatusBadRequest)
				return
			}
			c.Request.Body = wrapDecoded(&decompressedReadCloser{
				Reader: reader,
				closeFn: func() error {
					releaseGzipReader(reader)
					releaseBufioReader(br)
					return rawBody.Close()
				},
			})
			clearDecodedHeaders()
		case "br":
			c.Request.Body = wrapDecoded(&decompressedReadCloser{
				Reader: brotli.NewReader(br),
				closeFn: func() error {
					releaseBufioReader(br)
					return rawBody.Close()
				},
			})
			clearDecodedHeaders()
		case "zstd":
			reader, err := acquireZstdDecoder(br)
			if err != nil {
				abortInvalidEncoding("invalid zstd request body", http.StatusBadRequest)
				return
			}
			c.Request.Body = wrapDecoded(&decompressedReadCloser{
				Reader: reader,
				closeFn: func() error {
					releaseZstdDecoder(reader)
					releaseBufioReader(br)
					return rawBody.Close()
				},
			})
			clearDecodedHeaders()
		case "deflate":
			reader, err := zlib.NewReader(br)
			if err != nil {
				abortInvalidEncoding("invalid deflate request body", http.StatusBadRequest)
				return
			}
			c.Request.Body = wrapDecoded(&decompressedReadCloser{
				Reader: reader,
				closeFn: func() error {
					_ = reader.Close()
					releaseBufioReader(br)
					return rawBody.Close()
				},
			})
			clearDecodedHeaders()
		default:
			abortInvalidEncoding("unsupported content encoding: "+encoding, http.StatusUnsupportedMediaType)
			return
		}

		c.Next()
	}
}
