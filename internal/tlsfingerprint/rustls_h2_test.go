package tlsfingerprint

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

func selfSignedTLSConfig(t *testing.T, nextProtos []string) *tls.Config {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	return &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		NextProtos:   nextProtos,
	}
}

func TestRustlsClientHelloMatchesAwsLcRsWireShape(t *testing.T) {
	var captured *tls.ClientHelloInfo
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	server.TLS = &tls.Config{
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			copied := *hello
			captured = &copied
			return nil, nil
		},
	}
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()

	rt, err := New(Options{Profile: ProfileRustls, InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("New(rustls): %v", err)
	}
	defer rt.CloseIdleConnections()

	req, err := http.NewRequest(http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	if captured == nil {
		t.Fatal("ClientHello was not captured")
	}

	wantCiphers := []uint16{
		tls.TLS_AES_256_GCM_SHA384,
		tls.TLS_AES_128_GCM_SHA256,
		tls.TLS_CHACHA20_POLY1305_SHA256,
		tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256,
		tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
	}
	if !reflect.DeepEqual(captured.CipherSuites, wantCiphers) {
		t.Fatalf("CipherSuites = %x, want %x", captured.CipherSuites, wantCiphers)
	}
	for _, cs := range captured.CipherSuites {
		if (cs&0x0f0f) == 0x0a0a && (cs>>8) == (cs&0xff) {
			t.Fatalf("rustls ClientHello must not contain GREASE cipher %#x", cs)
		}
	}
	wantALPN := []string{"h2", "http/1.1"}
	if !reflect.DeepEqual(captured.SupportedProtos, wantALPN) {
		t.Fatalf("ALPN = %v, want %v", captured.SupportedProtos, wantALPN)
	}
	wantCurves := []tls.CurveID{tls.X25519MLKEM768, tls.X25519, tls.CurveP256, tls.CurveP384}
	if !reflect.DeepEqual(captured.SupportedCurves, wantCurves) {
		t.Fatalf("SupportedCurves = %v, want %v", captured.SupportedCurves, wantCurves)
	}
	for _, sig := range captured.SignatureSchemes {
		if sig == tls.PKCS1WithSHA1 || sig == tls.ECDSAWithSHA1 {
			t.Fatalf("rustls ClientHello must not advertise legacy SHA1 signature scheme %v", sig)
		}
	}
}

func TestRustlsSessionResumptionWorksAcrossReconnect(t *testing.T) {
	var resumedCount atomic.Int32
	var handshakeCount atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handshakeCount.Add(1)
		if r.TLS != nil && r.TLS.DidResume {
			resumedCount.Add(1)
		}
		_, _ = io.WriteString(w, "ok")
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()

	rt, err := New(Options{Profile: ProfileRustls, InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("New(rustls): %v", err)
	}
	defer rt.CloseIdleConnections()

	// First request establishes a TLS 1.3 session and caches the ticket.
	_ = getBody(t, rt, server.URL)
	// Give the TLS 1.3 post-handshake NewSessionTicket message a brief moment to arrive.
	time.Sleep(30 * time.Millisecond)
	// Tear down the pooled HTTP/2 connection so the next call forces a new TLS handshake.
	rt.CloseIdleConnections()

	// Second request on the same RoundTripper should resume via the cached PSK.
	_ = getBody(t, rt, server.URL)
	if handshakeCount.Load() != 2 {
		t.Fatalf("requests = %d, want 2", handshakeCount.Load())
	}
	if resumedCount.Load() < 1 {
		t.Fatalf("resumed handshakes = %d, want >= 1 via per-transport ClientSessionCache", resumedCount.Load())
	}
}

type capturedH2Exchange struct {
	settings      []http2.Setting
	connWindowInc uint32
	hasPriority   bool
	priority      http2.PriorityParam
	headerNames   []string
	headers       map[string]string
}

func captureRawH2(t *testing.T, rt *RoundTripper, makeReq func(url string) *http.Request) capturedH2Exchange {
	t.Helper()
	tlsCfg := selfSignedTLSConfig(t, []string{http2.NextProtoTLS})
	ln, err := tls.Listen("tcp", "127.0.0.1:0", tlsCfg)
	if err != nil {
		t.Fatalf("tls.Listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	resultCh := make(chan capturedH2Exchange, 1)
	errCh := make(chan error, 1)
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			errCh <- acceptErr
			return
		}
		defer func() { _ = conn.Close() }()
		preface := make([]byte, len(http2.ClientPreface))
		if _, rErr := io.ReadFull(conn, preface); rErr != nil {
			errCh <- rErr
			return
		}
		fr := http2.NewFramer(conn, conn)
		fr.ReadMetaHeaders = hpack.NewDecoder(4096, nil)
		if wErr := fr.WriteSettings(); wErr != nil {
			errCh <- wErr
			return
		}

		var got capturedH2Exchange
		got.headers = make(map[string]string)
		for {
			f, fErr := fr.ReadFrame()
			if fErr != nil {
				errCh <- fErr
				return
			}
			switch frame := f.(type) {
			case *http2.SettingsFrame:
				if !frame.IsAck() {
					_ = frame.ForeachSetting(func(s http2.Setting) error {
						got.settings = append(got.settings, s)
						return nil
					})
					_ = fr.WriteSettingsAck()
				}
			case *http2.WindowUpdateFrame:
				if frame.StreamID == 0 {
					got.connWindowInc = frame.Increment
				}
			case *http2.MetaHeadersFrame:
				got.hasPriority = frame.HasPriority()
				got.priority = frame.Priority
				for _, hf := range frame.Fields {
					got.headerNames = append(got.headerNames, hf.Name)
					got.headers[hf.Name] = hf.Value
				}
				var hbuf bytes.Buffer
				henc := hpack.NewEncoder(&hbuf)
				_ = henc.WriteField(hpack.HeaderField{Name: ":status", Value: "200"})
				_ = fr.WriteHeaders(http2.HeadersFrameParam{
					StreamID:      frame.StreamID,
					BlockFragment: hbuf.Bytes(),
					EndHeaders:    true,
					EndStream:     true,
				})
				resultCh <- got
				return
			}
		}
	}()

	req := makeReq("https://" + ln.Addr().String() + "/v1/responses")
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	select {
	case got := <-resultCh:
		return got
	case srvErr := <-errCh:
		t.Fatalf("server error: %v", srvErr)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for HTTP/2 capture")
	}
	return capturedH2Exchange{}
}

func TestHTTP2WireFingerprintRustlsAndChromeAndHeaderOrder(t *testing.T) {
	t.Run("rustls emits hyper/h2 settings, 5MiB window, m/s/a/p pseudo-order, and custom header order", func(t *testing.T) {
		rt, err := New(Options{Profile: ProfileRustls, InsecureSkipVerify: true})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer rt.CloseIdleConnections()

		got := captureRawH2(t, rt, func(target string) *http.Request {
			ctx := WithHeaderOrder(context.Background(), []string{
				"authorization",
				"x-xai-token-auth",
				"user-agent",
				"accept",
			})
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
			req.Header.Set("Accept", "text/event-stream")
			req.Header.Set("User-Agent", "grok-shell/1.0.77 (macos; aarch64)")
			req.Header.Set("X-XAI-Token-Auth", "xai-grok-cli")
			req.Header.Set("Authorization", "Bearer test")
			return req
		})

		wantSettings := []http2.Setting{
			{ID: http2.SettingEnablePush, Val: 0},
			{ID: http2.SettingInitialWindowSize, Val: 2097152},
			{ID: http2.SettingMaxFrameSize, Val: 16384},
		}
		if !reflect.DeepEqual(got.settings, wantSettings) {
			t.Fatalf("rustls SETTINGS = %+v, want %+v", got.settings, wantSettings)
		}
		if got.connWindowInc != 5177345 {
			t.Fatalf("rustls WINDOW_UPDATE = %d, want 5177345", got.connWindowInc)
		}
		if got.hasPriority {
			t.Fatal("rustls HEADERS must not set RFC 7540 priority flag")
		}
		wantOrder := []string{
			":method", ":scheme", ":authority", ":path",
			"authorization", "x-xai-token-auth", "user-agent", "accept",
		}
		if !reflect.DeepEqual(got.headerNames, wantOrder) {
			t.Fatalf("rustls header wire order = %v, want %v", got.headerNames, wantOrder)
		}
		if _, hasAE := got.headers["accept-encoding"]; hasAE {
			t.Fatalf("rustls should not inject accept-encoding by default, got %q", got.headers["accept-encoding"])
		}
	})

	t.Run("chrome emits Akamai Chrome settings, 15.6MB window, m/a/s/p pseudo-order, priority, and accept-encoding", func(t *testing.T) {
		rt, err := New(Options{Profile: ProfileChrome, InsecureSkipVerify: true})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer rt.CloseIdleConnections()

		got := captureRawH2(t, rt, func(target string) *http.Request {
			req, _ := http.NewRequest(http.MethodGet, target, nil)
			req.Header.Set("User-Agent", "Mozilla/5.0 Chrome/136.0.0.0")
			return req
		})

		wantSettings := []http2.Setting{
			{ID: http2.SettingHeaderTableSize, Val: 65536},
			{ID: http2.SettingEnablePush, Val: 0},
			{ID: http2.SettingInitialWindowSize, Val: 6291456},
			{ID: http2.SettingMaxHeaderListSize, Val: 262144},
		}
		if !reflect.DeepEqual(got.settings, wantSettings) {
			t.Fatalf("chrome SETTINGS = %+v, want %+v", got.settings, wantSettings)
		}
		if got.connWindowInc != 15663105 {
			t.Fatalf("chrome WINDOW_UPDATE = %d, want 15663105", got.connWindowInc)
		}
		if !got.hasPriority || !got.priority.Exclusive || got.priority.Weight != 255 {
			t.Fatalf("chrome HEADERS priority = (has=%v %+v), want exclusive weight 255", got.hasPriority, got.priority)
		}
		if len(got.headerNames) < 4 || !reflect.DeepEqual(got.headerNames[:4], []string{":method", ":authority", ":scheme", ":path"}) {
			t.Fatalf("chrome pseudo-headers = %v, want m,a,s,p", got.headerNames)
		}
		if got.headers["accept-encoding"] != "gzip, deflate, br, zstd" {
			t.Fatalf("chrome accept-encoding = %q, want gzip, deflate, br, zstd", got.headers["accept-encoding"])
		}
	})
}

func TestAutoDecompressSupportsGzipBrotliZstd(t *testing.T) {
	payload := "hello compressed xai response"
	for _, enc := range []string{"gzip", "br", "zstd"} {
		t.Run(enc, func(t *testing.T) {
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Encoding", enc)
				switch enc {
				case "gzip":
					gw := gzip.NewWriter(w)
					_, _ = io.WriteString(gw, payload)
					_ = gw.Close()
				case "br":
					bw := brotli.NewWriter(w)
					_, _ = io.WriteString(bw, payload)
					_ = bw.Close()
				case "zstd":
					zw, _ := zstd.NewWriter(w)
					_, _ = io.WriteString(zw, payload)
					_ = zw.Close()
				}
			}))
			server.EnableHTTP2 = true
			server.StartTLS()
			defer server.Close()

			rt, err := New(Options{Profile: ProfileChrome, InsecureSkipVerify: true})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			defer rt.CloseIdleConnections()

			req, _ := http.NewRequest(http.MethodGet, server.URL, nil)
			resp, err := rt.RoundTrip(req)
			if err != nil {
				t.Fatalf("RoundTrip: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()
			got, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("ReadAll: %v", err)
			}
			if string(got) != payload {
				t.Fatalf("decoded = %q, want %q", string(got), payload)
			}
			if !resp.Uncompressed || resp.Header.Get("Content-Encoding") != "" {
				t.Fatalf("expected Uncompressed=true and cleared Content-Encoding, got Uncompressed=%v CE=%q", resp.Uncompressed, resp.Header.Get("Content-Encoding"))
			}
		})
	}
}

func TestPoolIsolatesAccountsAndEvictsGracefullyWithoutBreakingInFlightStream(t *testing.T) {
	var openConns atomic.Int64
	streamRelease := make(chan struct{})
	streamStarted := make(chan struct{}, 1)

	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/stream" {
			flusher, _ := w.(http.Flusher)
			_, _ = io.WriteString(w, "chunk-1\n")
			if flusher != nil {
				flusher.Flush()
			}
			select {
			case streamStarted <- struct{}{}:
			default:
			}
			<-streamRelease
			_, _ = io.WriteString(w, "chunk-2\n")
			return
		}
		_, _ = io.WriteString(w, "ok")
	}))
	server.EnableHTTP2 = true
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			openConns.Add(1)
		case http.StateClosed, http.StateHijacked:
			openConns.Add(-1)
		}
	}
	server.StartTLS()
	defer server.Close()

	pool := NewPool(2)
	defer pool.Clear()

	rtA1, err := pool.Get(PoolKey{Profile: ProfileRustls, AccountKey: "acct-a", InsecureSkipVerify: true}, 0)
	if err != nil {
		t.Fatalf("pool.Get(acct-a): %v", err)
	}
	rtA2, err := pool.Get(PoolKey{Profile: ProfileRustls, AccountKey: "acct-a", InsecureSkipVerify: true}, 0)
	if err != nil {
		t.Fatalf("pool.Get(acct-a second): %v", err)
	}
	if rtA1 != rtA2 {
		t.Fatal("same account must reuse the same RoundTripper")
	}

	rtB, err := pool.Get(PoolKey{Profile: ProfileRustls, AccountKey: "acct-b", InsecureSkipVerify: true}, 0)
	if err != nil {
		t.Fatalf("pool.Get(acct-b): %v", err)
	}
	if rtA1 == rtB {
		t.Fatal("distinct accounts must not share a RoundTripper")
	}

	// Start an in-flight stream on acct-a.
	var wg sync.WaitGroup
	streamErrCh := make(chan error, 1)
	streamBodyCh := make(chan string, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		req, _ := http.NewRequest(http.MethodGet, server.URL+"/stream", nil)
		resp, rtErr := rtA1.RoundTrip(req)
		if rtErr != nil {
			streamErrCh <- rtErr
			return
		}
		defer func() { _ = resp.Body.Close() }()
		body, rErr := io.ReadAll(resp.Body)
		if rErr != nil {
			streamErrCh <- rErr
			return
		}
		streamBodyCh <- string(body)
	}()

	<-streamStarted

	// Use acct-b on a separate underlying connection so we observe 2 isolated sockets.
	_ = getBody(t, rtB, server.URL+"/ping")
	if got := openConns.Load(); got != 2 {
		t.Fatalf("open connections for 2 accounts = %d, want 2 isolated connections", got)
	}

	// Inserting acct-c into capacity-2 pool evicts acct-a while its stream is still open.
	if _, err = pool.Get(PoolKey{Profile: ProfileRustls, AccountKey: "acct-c", InsecureSkipVerify: true}, 0); err != nil {
		t.Fatalf("pool.Get(acct-c): %v", err)
	}
	if pool.Len() != 2 {
		t.Fatalf("pool.Len() = %d, want 2", pool.Len())
	}

	// Release the stream on the evicted transport; it must finish cleanly without error.
	close(streamRelease)
	wg.Wait()

	select {
	case sErr := <-streamErrCh:
		t.Fatalf("evicting an active transport severed in-flight stream: %v", sErr)
	case body := <-streamBodyCh:
		if body != "chunk-1\nchunk-2\n" {
			t.Fatalf("stream body = %q, want both chunks", body)
		}
	}
}
