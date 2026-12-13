package tlsfingerprint

import (
	"compress/flate"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/andybalholm/brotli"
	fhttp "github.com/bogdanfinn/fhttp"
	fhttp2 "github.com/bogdanfinn/fhttp/http2"
	"github.com/klauspost/compress/zstd"
)

type headerOrderContextKey struct{}
type pseudoHeaderOrderContextKey struct{}

// WithHeaderOrder attaches a lowercase HTTP header order hint to ctx so the
// fingerprinting transport emits headers on the wire in that exact sequence
// instead of Go's alphabetical default.
func WithHeaderOrder(ctx context.Context, order []string) context.Context {
	if ctx == nil || len(order) == 0 {
		return ctx
	}
	cleaned := make([]string, 0, len(order))
	for _, key := range order {
		if k := strings.ToLower(strings.TrimSpace(key)); k != "" {
			cleaned = append(cleaned, k)
		}
	}
	if len(cleaned) == 0 {
		return ctx
	}
	return context.WithValue(ctx, headerOrderContextKey{}, cleaned)
}

// HeaderOrderFromContext returns the header order hint attached to ctx, if any.
func HeaderOrderFromContext(ctx context.Context) []string {
	if ctx == nil {
		return nil
	}
	order, _ := ctx.Value(headerOrderContextKey{}).([]string)
	return order
}

// WithPseudoHeaderOrder overrides the HTTP/2 pseudo-header emission order for
// a single request (e.g. ":method", ":authority", ":scheme", ":path").
func WithPseudoHeaderOrder(ctx context.Context, order []string) context.Context {
	if ctx == nil || len(order) == 0 {
		return ctx
	}
	cleaned := make([]string, 0, len(order))
	for _, key := range order {
		if k := strings.ToLower(strings.TrimSpace(key)); k != "" {
			cleaned = append(cleaned, k)
		}
	}
	if len(cleaned) == 0 {
		return ctx
	}
	return context.WithValue(ctx, pseudoHeaderOrderContextKey{}, cleaned)
}

// PseudoHeaderOrderFromContext returns the per-request pseudo-header order, if set.
func PseudoHeaderOrderFromContext(ctx context.Context) []string {
	if ctx == nil {
		return nil
	}
	order, _ := ctx.Value(pseudoHeaderOrderContextKey{}).([]string)
	return order
}

// http2ProfileSpec holds the wire-level HTTP/2 SETTINGS, connection-level
// WINDOW_UPDATE, HEADERS priority, pseudo-header order, keepalive cadence and
// automatic Accept-Encoding policy for one TLS fingerprint profile.
type http2ProfileSpec struct {
	Settings           map[fhttp2.SettingID]uint32
	SettingsOrder      []fhttp2.SettingID
	ConnectionFlow     uint32
	HeaderPriority     *fhttp2.PriorityParam
	Priorities         []fhttp2.Priority
	PseudoHeaderOrder  []string
	ReadIdleTimeout    time.Duration
	PingTimeout        time.Duration
	AutoAcceptEncoding string
}

// rustls/hyper/h2 defaults matching xai-org/grok-build (reqwest 0.12):
//   - Settings: ENABLE_PUSH=0, INITIAL_WINDOW_SIZE=2097152, MAX_FRAME_SIZE=16384
//   - ConnectionFlow: 5177345 (5 MiB target - 65535 RFC default)
//   - Pseudo-headers: :method, :scheme, :authority, :path (Rust h2 crate order)
//   - No RFC 7540 PRIORITY frame or HEADERS priority flag
//   - Keepalive: 15s PING interval, 5s PONG timeout (sampler_shared_http.rs)
//   - AutoAcceptEncoding: empty (reqwest built with default-features = false)
func http2ProfileFor(profile string) http2ProfileSpec {
	switch NormalizeProfileName(profile) {
	case ProfileRustls:
		return http2ProfileSpec{
			Settings: map[fhttp2.SettingID]uint32{
				fhttp2.SettingEnablePush:        0,
				fhttp2.SettingInitialWindowSize: 2097152,
				fhttp2.SettingMaxFrameSize:      16384,
			},
			SettingsOrder: []fhttp2.SettingID{
				fhttp2.SettingEnablePush,
				fhttp2.SettingInitialWindowSize,
				fhttp2.SettingMaxFrameSize,
			},
			ConnectionFlow: 5177345,
			// Explicit zero PriorityParam makes fhttp/http2 omit FlagHeadersPriority
			// (a nil pointer falls back to Chrome's exclusive weight 255).
			HeaderPriority:     &fhttp2.PriorityParam{},
			PseudoHeaderOrder:  []string{":method", ":scheme", ":authority", ":path"},
			ReadIdleTimeout:    15 * time.Second,
			PingTimeout:        5 * time.Second,
			AutoAcceptEncoding: "",
		}
	case ProfileFirefox:
		return http2ProfileSpec{
			Settings: map[fhttp2.SettingID]uint32{
				fhttp2.SettingHeaderTableSize:   65536,
				fhttp2.SettingInitialWindowSize: 131072,
				fhttp2.SettingMaxFrameSize:      16384,
			},
			SettingsOrder: []fhttp2.SettingID{
				fhttp2.SettingHeaderTableSize,
				fhttp2.SettingInitialWindowSize,
				fhttp2.SettingMaxFrameSize,
			},
			ConnectionFlow:     12517377,
			HeaderPriority:     &fhttp2.PriorityParam{},
			PseudoHeaderOrder:  []string{":method", ":path", ":authority", ":scheme"},
			AutoAcceptEncoding: "gzip, deflate, br",
		}
	case ProfileSafari, ProfileIOS:
		return http2ProfileSpec{
			Settings: map[fhttp2.SettingID]uint32{
				fhttp2.SettingEnablePush:           0,
				fhttp2.SettingMaxConcurrentStreams: 100,
				fhttp2.SettingInitialWindowSize:    2097152,
				fhttp2.SettingNoRFC7540Priorities:  1,
			},
			SettingsOrder: []fhttp2.SettingID{
				fhttp2.SettingEnablePush,
				fhttp2.SettingMaxConcurrentStreams,
				fhttp2.SettingInitialWindowSize,
				fhttp2.SettingNoRFC7540Priorities,
			},
			ConnectionFlow:     10485760,
			HeaderPriority:     &fhttp2.PriorityParam{},
			PseudoHeaderOrder:  []string{":method", ":scheme", ":path", ":authority"},
			AutoAcceptEncoding: "gzip, deflate, br",
		}
	default:
		// Chrome, Edge, Android, Randomized: modern Chromium Akamai HTTP/2 frame
		// signature (SETTINGS 1:65536, 2:0, 4:6291456, 6:262144; WINDOW_UPDATE
		// 15663105; m,a,s,p; exclusive weight 255).
		return http2ProfileSpec{
			Settings: map[fhttp2.SettingID]uint32{
				fhttp2.SettingHeaderTableSize:   65536,
				fhttp2.SettingEnablePush:        0,
				fhttp2.SettingInitialWindowSize: 6291456,
				fhttp2.SettingMaxHeaderListSize: 262144,
			},
			SettingsOrder: []fhttp2.SettingID{
				fhttp2.SettingHeaderTableSize,
				fhttp2.SettingEnablePush,
				fhttp2.SettingInitialWindowSize,
				fhttp2.SettingMaxHeaderListSize,
			},
			ConnectionFlow: 15663105,
			HeaderPriority: &fhttp2.PriorityParam{
				Weight:    255,
				StreamDep: 0,
				Exclusive: true,
			},
			PseudoHeaderOrder:  []string{":method", ":authority", ":scheme", ":path"},
			AutoAcceptEncoding: "gzip, deflate, br, zstd",
		}
	}
}

func (s http2ProfileSpec) newTransport() *fhttp2.Transport {
	readIdle := h2ReadIdleTimeout
	if s.ReadIdleTimeout > 0 && (readIdle <= 0 || s.ReadIdleTimeout < readIdle) {
		readIdle = s.ReadIdleTimeout
	}
	pingTimeout := h2PingTimeout
	if s.PingTimeout > 0 && (pingTimeout <= 0 || s.PingTimeout < pingTimeout) {
		pingTimeout = s.PingTimeout
	}
	settingsCopy := make(map[fhttp2.SettingID]uint32, len(s.Settings))
	for k, v := range s.Settings {
		settingsCopy[k] = v
	}
	var headerPriority *fhttp2.PriorityParam
	if s.HeaderPriority != nil {
		cp := *s.HeaderPriority
		headerPriority = &cp
	}
	return &fhttp2.Transport{
		DisableCompression: true,
		Settings:           settingsCopy,
		SettingsOrder:      append([]fhttp2.SettingID(nil), s.SettingsOrder...),
		ConnectionFlow:     s.ConnectionFlow,
		HeaderPriority:     headerPriority,
		Priorities:         append([]fhttp2.Priority(nil), s.Priorities...),
		PseudoHeaderOrder:  append([]string(nil), s.PseudoHeaderOrder...),
		ReadIdleTimeout:    readIdle,
		PingTimeout:        pingTimeout,
		IdleConnTimeout:    h2IdleConnTimeout,
	}
}

// toFHTTPRequest converts a standard net/http request into an fhttp request
// preserving body streaming, context cancellation, trailers, and lowercase
// HTTP/2 header names. It also applies any HeaderOrder / PseudoHeaderOrder
// hints from ctx and returns whether this layer injected Accept-Encoding so
// the response body can be transparently decompressed matching net/http.
func toFHTTPRequest(req *http.Request, spec http2ProfileSpec) (*fhttp.Request, bool) {
	hdr := make(fhttp.Header, len(req.Header)+3)
	hasAcceptEncoding := false
	hasRange := false
	for k, vals := range req.Header {
		lower := strings.ToLower(k)
		if lower == "accept-encoding" {
			hasAcceptEncoding = true
		}
		if lower == "range" {
			hasRange = true
		}
		copied := make([]string, len(vals))
		copy(copied, vals)
		hdr[lower] = copied
	}

	autoDecompress := false
	if !hasAcceptEncoding && !hasRange && req.Method != http.MethodHead && spec.AutoAcceptEncoding != "" {
		hdr["accept-encoding"] = []string{spec.AutoAcceptEncoding}
		autoDecompress = true
	}

	if order := HeaderOrderFromContext(req.Context()); len(order) > 0 {
		hdr[fhttp.HeaderOrderKey] = append([]string(nil), order...)
	}
	if pOrder := PseudoHeaderOrderFromContext(req.Context()); len(pOrder) > 0 {
		hdr[fhttp.PHeaderOrderKey] = append([]string(nil), pOrder...)
	}

	var trailer fhttp.Header
	if len(req.Trailer) > 0 {
		trailer = make(fhttp.Header, len(req.Trailer))
		for k, vals := range req.Trailer {
			copied := make([]string, len(vals))
			copy(copied, vals)
			trailer[k] = copied
		}
	}

	fReq := (&fhttp.Request{
		Method:           req.Method,
		URL:              req.URL,
		Proto:            req.Proto,
		ProtoMajor:       req.ProtoMajor,
		ProtoMinor:       req.ProtoMinor,
		Header:           hdr,
		Body:             req.Body,
		GetBody:          req.GetBody,
		ContentLength:    req.ContentLength,
		TransferEncoding: req.TransferEncoding,
		Close:            req.Close,
		Host:             req.Host,
		Trailer:          trailer,
	}).WithContext(req.Context())
	return fReq, autoDecompress
}

// fromFHTTPResponse converts an fhttp response back to a standard net/http
// response without buffering the body, keeping SSE streams zero-copy.
func fromFHTTPResponse(fResp *fhttp.Response, origReq *http.Request, autoDecompress bool) *http.Response {
	hdr := make(http.Header, len(fResp.Header))
	for k, vals := range fResp.Header {
		if k == fhttp.HeaderOrderKey || k == fhttp.PHeaderOrderKey {
			continue
		}
		copied := make([]string, len(vals))
		copy(copied, vals)
		hdr[http.CanonicalHeaderKey(k)] = copied
	}
	var trailer http.Header
	if len(fResp.Trailer) > 0 {
		trailer = make(http.Header, len(fResp.Trailer))
		for k, vals := range fResp.Trailer {
			copied := make([]string, len(vals))
			copy(copied, vals)
			trailer[http.CanonicalHeaderKey(k)] = copied
		}
	}
	resp := &http.Response{
		Status:           fResp.Status,
		StatusCode:       fResp.StatusCode,
		Proto:            fResp.Proto,
		ProtoMajor:       fResp.ProtoMajor,
		ProtoMinor:       fResp.ProtoMinor,
		Header:           hdr,
		Body:             fResp.Body,
		ContentLength:    fResp.ContentLength,
		TransferEncoding: fResp.TransferEncoding,
		Close:            fResp.Close,
		Uncompressed:     fResp.Uncompressed,
		Trailer:          trailer,
		Request:          origReq,
	}
	if autoDecompress && resp.Body != nil && resp.Body != http.NoBody {
		if decompressed, ok := wrapDecompressingBody(resp.Body, resp.Header.Get("Content-Encoding")); ok {
			resp.Body = decompressed
			resp.Header.Del("Content-Encoding")
			resp.Header.Del("Content-Length")
			resp.ContentLength = -1
			resp.Uncompressed = true
		}
	}
	return resp
}

func wrapDecompressingBody(body io.ReadCloser, contentEncoding string) (io.ReadCloser, bool) {
	enc := strings.ToLower(strings.TrimSpace(contentEncoding))
	switch enc {
	case "", "identity":
		return body, false
	case "gzip", "x-gzip":
		return &lazyDecompressReader{
			raw: body,
			init: func(r io.Reader) (io.Reader, io.Closer, error) {
				gr, err := gzip.NewReader(r)
				if err != nil {
					return nil, nil, err
				}
				return gr, gr, nil
			},
		}, true
	case "br":
		return &lazyDecompressReader{
			raw: body,
			init: func(r io.Reader) (io.Reader, io.Closer, error) {
				return brotli.NewReader(r), nil, nil
			},
		}, true
	case "deflate":
		return &lazyDecompressReader{
			raw: body,
			init: func(r io.Reader) (io.Reader, io.Closer, error) {
				fr := flate.NewReader(r)
				return fr, fr, nil
			},
		}, true
	case "zstd":
		return &lazyDecompressReader{
			raw: body,
			init: func(r io.Reader) (io.Reader, io.Closer, error) {
				zr, err := zstd.NewReader(r)
				if err != nil {
					return nil, nil, err
				}
				return zr, closerFunc(func() error { zr.Close(); return nil }), nil
			},
		}, true
	default:
		return body, false
	}
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

// lazyDecompressReader initializes the decoder on first Read so constructing
// the response never blocks waiting for header bytes on an empty or slow body.
type lazyDecompressReader struct {
	raw    io.ReadCloser
	init   func(io.Reader) (io.Reader, io.Closer, error)
	reader io.Reader
	closer io.Closer
	err    error
}

func (l *lazyDecompressReader) Read(p []byte) (int, error) {
	if l.err != nil {
		return 0, l.err
	}
	if l.reader == nil {
		r, c, err := l.init(l.raw)
		if err != nil {
			l.err = err
			return 0, err
		}
		l.reader = r
		l.closer = c
	}
	return l.reader.Read(p)
}

func (l *lazyDecompressReader) Close() error {
	var errDec error
	if l.closer != nil {
		errDec = l.closer.Close()
	}
	errRaw := l.raw.Close()
	if errRaw != nil {
		return errRaw
	}
	return errDec
}
