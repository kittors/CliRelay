package apitools

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

func TestDirectAPICallTransportBlocksLoopbackAtDialTime(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	svc := NewForTenant("tenant-a", nil, nil, Dependencies{})
	targetURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}
	tr := svc.guardedAPICallTransportForURL(nil, targetURL)
	if tr == nil {
		t.Fatal("expected guarded direct transport, got nil")
	}
	req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := tr.RoundTrip(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err == nil {
		t.Fatal("expected direct transport dial guard to block loopback target")
	}
	if hits.Load() != 0 {
		t.Fatalf("loopback server received %d request(s), want 0", hits.Load())
	}
}
