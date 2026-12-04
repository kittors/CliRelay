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
