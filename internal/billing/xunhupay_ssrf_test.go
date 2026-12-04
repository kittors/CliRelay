package billing

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestDefaultXunhuClientBlocksLoopbackSSRF(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client := NewXunhuClient(nil)
	err := client.TestChannel(context.Background(), srv.URL+"/query", "appid", "secret")
	if err == nil {
		t.Fatal("expected default XunhuClient to reject loopback gateway URL")
	}
	if hits.Load() != 0 {
		t.Fatalf("loopback server received %d request(s), want 0", hits.Load())
	}
}

func TestDefaultXunhuClientReusesSingletonAndValidateHTTPURLRejectsPortOnly(t *testing.T) {
	c1 := NewXunhuClient(nil)
	c2 := NewXunhuClient(nil)
	if c1.HTTPClient == nil || c1.HTTPClient != c2.HTTPClient {
		t.Fatalf("NewXunhuClient(nil) did not reuse shared singleton HTTPClient")
	}
	if err := validateHTTPURL("xunhu_gateway_url", "http://:8080"); err == nil {
		t.Fatal("validateHTTPURL(\"http://:8080\") = nil, want error for missing hostname")
	}
	if err := validateHTTPURL("xunhu_gateway_url", "https://api.xunhupay.com/payment/do.html"); err != nil {
		t.Fatalf("validateHTTPURL(valid) = %v, want nil", err)
	}
}
