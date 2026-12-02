package xai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

func TestRefreshLeadCoversRetryHeadroom(t *testing.T) {
	if got := RefreshLead(); got != 15*time.Minute {
		t.Fatalf("RefreshLead() = %v, want 15m", got)
	}
}

func TestRefreshTokensClassifiesPermanentAndTransientErrors(t *testing.T) {
	cases := []struct {
		name          string
		status        int
		body          string
		wantPermanent bool
	}{
		{
			name:          "400 invalid_grant is permanent",
			status:        http.StatusBadRequest,
			body:          `{"error":"invalid_grant","error_description":"refresh token revoked"}`,
			wantPermanent: true,
		},
		{
			name:          "401 unauthorized is permanent",
			status:        http.StatusUnauthorized,
			body:          `{"error":"unauthorized"}`,
			wantPermanent: true,
		},
		{
			name:          "429 rate limit is transient",
			status:        http.StatusTooManyRequests,
			body:          `{"error":"rate_limit_exceeded"}`,
			wantPermanent: false,
		},
		{
			name:          "502 bad gateway is transient",
			status:        http.StatusBadGateway,
			body:          `upstream unavailable`,
			wantPermanent: false,
		},
		{
			name:          "403 proxy or waf block is transient",
			status:        http.StatusForbidden,
			body:          `<html>cloudflare block</html>`,
			wantPermanent: false,
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			authSvc := &XAIAuth{httpClient: srv.Client()}
			_, err := authSvc.RefreshTokens(context.Background(), "rt-test-"+string(rune('a'+i)), srv.URL)
			if err == nil {
				t.Fatalf("expected error for status %d", tc.status)
			}
			if got := cliproxyauth.IsPermanentAuthError(err); got != tc.wantPermanent {
				t.Fatalf("IsPermanentAuthError(%v) = %v, want %v", err, got, tc.wantPermanent)
			}
		})
	}
}
