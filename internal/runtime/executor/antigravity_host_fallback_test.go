package executor

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
)

// The sandbox host rejects some callers with a location gate while the daily and
// production hosts serve the identical request. That response is about the exit
// host, not about the request, so the executor has to move on to the next host
// instead of failing the client.
func TestAntigravityShouldRetryHost(t *testing.T) {
	locationBody := []byte(`{"error":{"code":400,"message":"User location is not supported for the API use.","status":"FAILED_PRECONDITION"}}`)
	cases := []struct {
		name   string
		status int
		body   []byte
		want   bool
	}{
		{"location rejection", http.StatusBadRequest, locationBody, true},
		{"location rejection lowercased", http.StatusBadRequest, []byte("user location is not supported for the api use"), true},
		{"empty body", http.StatusBadRequest, nil, false},
		{"other 400", http.StatusBadRequest, []byte(`{"error":{"message":"Request contains an invalid argument."}}`), false},
		{"invalid api key", http.StatusUnauthorized, locationBody, false},
		{"server error", http.StatusInternalServerError, locationBody, false},
		{"rate limited", http.StatusTooManyRequests, locationBody, false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := antigravityShouldRetryHost(testCase.status, testCase.body); got != testCase.want {
				t.Fatalf("antigravityShouldRetryHost(%d, %q) = %v, want %v", testCase.status, testCase.body, got, testCase.want)
			}
		})
	}
}

// A host that only ever answers `429 quota` can never serve the caller that just
// got gated, and the 429 is read as an account-level signal that trips the
// credential cool-down for the requests that follow. Measured: production
// answered 6/6 requests with RESOURCE_EXHAUSTED for this free-tier account.
// A really blocked account answers the gate on every draw. The budget is what
// stops such a request from sitting through the whole request-retry ladder.
func TestAntigravityLocationGateBudgetStopsAfterMaxAttempts(t *testing.T) {
	var budget antigravityLocationGateBudget
	for i := 1; i < antigravityLocationGateMaxAttempts; i++ {
		if !budget.consume() {
			t.Fatalf("budget exhausted after %d gated attempt(s), want %d allowed", i, antigravityLocationGateMaxAttempts)
		}
	}
	if budget.consume() {
		t.Fatalf("budget still allows retries after %d gated attempts", antigravityLocationGateMaxAttempts)
	}
	if budget.consume() {
		t.Fatal("budget re-opened after being exhausted")
	}
}

// Both content executors have to consult the budget before taking the backoff
// path, and the budget must be scoped to the request (declared next to the
// attempt counter), not shared across requests.
func TestAntigravityContentPathsHonourLocationGateBudget(t *testing.T) {
	for _, path := range []string{"antigravity_executor.go", "antigravity_nonstream.go"} {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		body := string(source)
		decl := strings.Index(body, "var locationGate antigravityLocationGateBudget")
		attempts := strings.Index(body, "attempts := antigravityRetryAttempts(auth, e.cfg)")
		if decl < 0 || attempts < 0 || decl < attempts {
			t.Errorf("%s: the location-gate budget must be declared per request, right after the attempt count", path)
			continue
		}
		consume := strings.Index(body, "retryLocation && !locationGate.consume()")
		backoff := strings.Index(body, "delay := antigravityNoCapacityRetryDelay(attempt)")
		if consume < 0 || backoff < 0 || consume > backoff {
			t.Errorf("%s: the budget must be consumed before the backoff retry is taken", path)
		}
	}
}

func TestAntigravityBaseURLFallbackOrderExcludesProduction(t *testing.T) {
	baseURLs := antigravityBaseURLFallbackOrder(nil)
	if len(baseURLs) != 2 {
		t.Fatalf("fallback hosts = %#v, want the two daily hosts", baseURLs)
	}
	if baseURLs[0] != antigravityBaseURLDaily {
		t.Fatalf("first host = %q, want daily host %q", baseURLs[0], antigravityBaseURLDaily)
	}
	if baseURLs[1] != antigravitySandboxBaseURLDaily {
		t.Fatalf("second host = %q, want sandbox host %q last as fallback", baseURLs[1], antigravitySandboxBaseURLDaily)
	}
	for _, baseURL := range baseURLs {
		if baseURL == antigravityBaseURLProd {
			t.Fatalf("production host %q must stay out of the fallback order", antigravityBaseURLProd)
		}
	}
}

// The location gate has to share the retry branch with the capacity check: the
// gate is a per-attempt draw, so a second host *and* a second attempt are both
// worth taking before the rejection is handed to the client.
func TestAntigravityContentPathsRetryOnLocationGate(t *testing.T) {
	for _, path := range []string{"antigravity_executor.go", "antigravity_nonstream.go", "antigravity_count_tokens.go"} {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		body := string(source)
		hostCheck := strings.Index(body, "antigravityShouldRetryHost(httpResp.StatusCode, bodyBytes)")
		if hostCheck < 0 {
			t.Errorf("%s does not retry on the location gate", path)
			continue
		}
		statusErr := strings.Index(body[hostCheck:], "statusErr{code: httpResp.StatusCode")
		if statusErr < 0 {
			t.Errorf("%s: the gate check is not followed by the status error it must pre-empt", path)
			continue
		}
		between := body[hostCheck : hostCheck+statusErr]
		if !strings.Contains(between, "continue") {
			t.Errorf("%s checks the gate without continuing to the next base URL or attempt", path)
		}
		// Both predicates must be in the same condition, so the gate inherits the
		// existing next-host-then-next-attempt ladder.
		if path != "antigravity_count_tokens.go" {
			condition := body[strings.LastIndex(body[:hostCheck], "if "):hostCheck]
			if !strings.Contains(condition, "antigravityShouldRetryNoCapacity(httpResp.StatusCode, bodyBytes)") {
				t.Errorf("%s: the gate check does not share the retryable-status condition", path)
			}
		}
	}
}

type agRoundTripperFunc func(*http.Request) (*http.Response, error)

func (f agRoundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const agTestSandboxLockdownHTML = `<html><body><h1>ÜberProxy: Error 403</h1><p>Error Code 69:</p><p>Access to this sandbox service has been restricted to Google-internal users under Sandbox Service Lockdown.</p></body></html>`

func agTestAuth(customBaseURL string) *cliproxyauth.Auth {
	auth := &cliproxyauth.Auth{
		ID:       "ag-fallback-test",
		Provider: "antigravity",
		Status:   cliproxyauth.StatusActive,
		Metadata: map[string]any{
			"access_token": "test-access-token",
			"expired":      "2099-01-01T00:00:00Z",
			"project_id":   "proj-test",
		},
	}
	if customBaseURL != "" {
		auth.Attributes = map[string]string{"base_url": customBaseURL}
	}
	return auth
}

func agSSEResponse(req *http.Request) *http.Response {
	body := "data: {\"response\":{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"ok\"}]},\"finishReason\":\"STOP\"}]}}\n\n"
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func agForbiddenResponse(req *http.Request, body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusForbidden,
		Header:     http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func agStatusResponse(req *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func TestAntigravitySandboxLockdownFallbackAndErrors(t *testing.T) {
	req := cliproxyexecutor.Request{
		Model:   "gemini-4-neon-medium",
		Payload: []byte(`{"model":"gemini-4-neon-medium","messages":[{"role":"user","content":"hi"}]}`),
	}
	opts := cliproxyexecutor.Options{
		SourceFormat: sdktranslator.FromString("openai"),
		Stream:       true,
	}

	t.Run("default_order_hits_daily_first", func(t *testing.T) {
		var seen []string
		ctx := cliproxyexecutor.WithRoundTripper(context.Background(), agRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
			seen = append(seen, r.URL.Scheme+"://"+r.URL.Host)
			return agSSEResponse(r), nil
		}))
		cfg := &config.Config{}
		res, err := NewAntigravityExecutor(cfg).ExecuteStream(ctx, agTestAuth(""), req, opts)
		if err != nil {
			t.Fatalf("ExecuteStream error = %v", err)
		}
		for range res.Chunks {
		}
		if len(seen) != 1 || seen[0] != antigravityBaseURLDaily {
			t.Fatalf("hosts = %v, want [%s]", seen, antigravityBaseURLDaily)
		}
	})

	t.Run("custom_base_url_takes_precedence", func(t *testing.T) {
		var seen []string
		ctx := cliproxyexecutor.WithRoundTripper(context.Background(), agRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
			seen = append(seen, r.URL.Scheme+"://"+r.URL.Host)
			return agSSEResponse(r), nil
		}))
		cfg := &config.Config{}
		res, err := NewAntigravityExecutor(cfg).ExecuteStream(ctx, agTestAuth("https://custom-ag.example"), req, opts)
		if err != nil {
			t.Fatalf("ExecuteStream error = %v", err)
		}
		for range res.Chunks {
		}
		if len(seen) != 1 || seen[0] != "https://custom-ag.example" {
			t.Fatalf("hosts = %v, want [https://custom-ag.example]", seen)
		}
	})

	t.Run("lockdown_403_falls_back_to_next_host", func(t *testing.T) {
		var seen []string
		ctx := cliproxyexecutor.WithRoundTripper(context.Background(), agRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
			host := r.URL.Scheme + "://" + r.URL.Host
			seen = append(seen, host)
			if len(seen) == 1 {
				return agForbiddenResponse(r, agTestSandboxLockdownHTML), nil
			}
			return agSSEResponse(r), nil
		}))
		cfg := &config.Config{RequestRetry: 2}
		res, err := NewAntigravityExecutor(cfg).ExecuteStream(ctx, agTestAuth(""), req, opts)
		if err != nil {
			t.Fatalf("ExecuteStream error = %v, want fallback success", err)
		}
		for range res.Chunks {
		}
		if len(seen) != 2 || seen[0] != antigravityBaseURLDaily || seen[1] != antigravitySandboxBaseURLDaily {
			t.Fatalf("hosts = %v, want [%s %s]", seen, antigravityBaseURLDaily, antigravitySandboxBaseURLDaily)
		}
	})

	t.Run("all_lockdown_403_returns_403_without_backoff_retry", func(t *testing.T) {
		var seen []string
		ctx := cliproxyexecutor.WithRoundTripper(context.Background(), agRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
			seen = append(seen, r.URL.Scheme+"://"+r.URL.Host)
			return agForbiddenResponse(r, agTestSandboxLockdownHTML), nil
		}))
		cfg := &config.Config{RequestRetry: 3}
		_, err := NewAntigravityExecutor(cfg).ExecuteStream(ctx, agTestAuth(""), req, opts)
		if err == nil {
			t.Fatal("expected 403 error, got nil")
		}
		se, ok := err.(interface{ StatusCode() int })
		if !ok || se.StatusCode() != http.StatusForbidden {
			t.Fatalf("err = %v (%T), want StatusCode 403", err, err)
		}
		if !strings.Contains(err.Error(), "Sandbox Service Lockdown") {
			t.Fatalf("err = %q, lost upstream lockdown message", err.Error())
		}
		if len(seen) != 2 {
			t.Fatalf("calls = %d (%v), want 2 (one per host, no backoff retry)", len(seen), seen)
		}
	})

	t.Run("count_tokens_lockdown_403_falls_back_to_next_host", func(t *testing.T) {
		var seen []string
		ctx := cliproxyexecutor.WithRoundTripper(context.Background(), agRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
			seen = append(seen, r.URL.Scheme+"://"+r.URL.Host)
			if len(seen) == 1 {
				return agForbiddenResponse(r, agTestSandboxLockdownHTML), nil
			}
			return agStatusResponse(r, http.StatusOK, `{"totalTokens":42}`), nil
		}))
		_, err := NewAntigravityExecutor(&config.Config{}).CountTokens(ctx, agTestAuth(""), req, cliproxyexecutor.Options{
			SourceFormat: sdktranslator.FromString("openai"),
		})
		if err != nil {
			t.Fatalf("CountTokens error = %v, want fallback success", err)
		}
		if len(seen) != 2 {
			t.Fatalf("CountTokens hosts = %v, want 2 hosts tried", seen)
		}
	})

	t.Run("nonstream_all_lockdown_403_returns_403_without_backoff_retry", func(t *testing.T) {
		var seen []string
		ctx := cliproxyexecutor.WithRoundTripper(context.Background(), agRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
			seen = append(seen, r.URL.Scheme+"://"+r.URL.Host)
			return agForbiddenResponse(r, agTestSandboxLockdownHTML), nil
		}))
		_, err := NewAntigravityExecutor(&config.Config{RequestRetry: 3}).Execute(ctx, agTestAuth(""), req, cliproxyexecutor.Options{
			SourceFormat: sdktranslator.FromString("openai"),
		})
		if err == nil {
			t.Fatal("expected 403 error, got nil")
		}
		se, ok := err.(interface{ StatusCode() int })
		if !ok || se.StatusCode() != http.StatusForbidden {
			t.Fatalf("err = %v (%T), want StatusCode 403", err, err)
		}
		if len(seen) != 2 {
			t.Fatalf("calls = %d (%v), want 2", len(seen), seen)
		}
	})

	const noCapacityBody = `{"error":{"code":503,"message":"No capacity available for model","status":"UNAVAILABLE"}}`
	const locationGateBody = `{"error":{"code":400,"message":"User location is not supported for the API use.","status":"FAILED_PRECONDITION"}}`

	for _, mode := range []string{"stream", "nonstream"} {
		for _, tc := range []struct {
			name   string
			status int
			body   string
		}{
			{name: "no_capacity_503", status: http.StatusServiceUnavailable, body: noCapacityBody},
			{name: "location_gate_400", status: http.StatusBadRequest, body: locationGateBody},
		} {
			t.Run(mode+"_lockdown_does_not_mask_"+tc.name+"_retry_success", func(t *testing.T) {
				var seen []string
				ctx := cliproxyexecutor.WithRoundTripper(context.Background(), agRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
					host := r.URL.Scheme + "://" + r.URL.Host
					seen = append(seen, host)
					switch len(seen) {
					case 1:
						return agStatusResponse(r, tc.status, tc.body), nil
					case 2:
						return agForbiddenResponse(r, agTestSandboxLockdownHTML), nil
					default:
						return agSSEResponse(r), nil
					}
				}))
				exec := NewAntigravityExecutor(&config.Config{RequestRetry: 2})
				if mode == "stream" {
					res, err := exec.ExecuteStream(ctx, agTestAuth(""), req, opts)
					if err != nil {
						t.Fatalf("ExecuteStream error = %v, want retry success", err)
					}
					for range res.Chunks {
					}
				} else {
					if _, err := exec.Execute(ctx, agTestAuth(""), req, cliproxyexecutor.Options{
						SourceFormat: sdktranslator.FromString("openai"),
					}); err != nil {
						t.Fatalf("Execute error = %v, want retry success", err)
					}
				}
				want := []string{antigravityBaseURLDaily, antigravitySandboxBaseURLDaily, antigravityBaseURLDaily}
				if strings.Join(seen, ",") != strings.Join(want, ",") {
					t.Fatalf("hosts = %v, want %v", seen, want)
				}
			})
		}

		t.Run(mode+"_persistent_503_with_sandbox_lockdown_returns_503", func(t *testing.T) {
			var seen []string
			ctx := cliproxyexecutor.WithRoundTripper(context.Background(), agRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
				host := r.URL.Scheme + "://" + r.URL.Host
				seen = append(seen, host)
				if host == antigravitySandboxBaseURLDaily {
					return agForbiddenResponse(r, agTestSandboxLockdownHTML), nil
				}
				return agStatusResponse(r, http.StatusServiceUnavailable, noCapacityBody), nil
			}))
			exec := NewAntigravityExecutor(&config.Config{RequestRetry: 2})
			var err error
			if mode == "stream" {
				_, err = exec.ExecuteStream(ctx, agTestAuth(""), req, opts)
			} else {
				_, err = exec.Execute(ctx, agTestAuth(""), req, cliproxyexecutor.Options{
					SourceFormat: sdktranslator.FromString("openai"),
				})
			}
			if err == nil {
				t.Fatal("expected 503 error, got nil")
			}
			se, ok := err.(interface{ StatusCode() int })
			if !ok || se.StatusCode() != http.StatusServiceUnavailable {
				t.Fatalf("err = %v (%T), want StatusCode 503", err, err)
			}
			if len(seen) != 6 {
				t.Fatalf("calls = %d (%v), want 6 (3 attempts x 2 hosts)", len(seen), seen)
			}
		})
	}

	t.Run("count_tokens_location_gate_400_not_masked_by_sandbox_lockdown", func(t *testing.T) {
		var seen []string
		ctx := cliproxyexecutor.WithRoundTripper(context.Background(), agRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
			host := r.URL.Scheme + "://" + r.URL.Host
			seen = append(seen, host)
			if host == antigravitySandboxBaseURLDaily {
				return agForbiddenResponse(r, agTestSandboxLockdownHTML), nil
			}
			return agStatusResponse(r, http.StatusBadRequest, locationGateBody), nil
		}))
		_, err := NewAntigravityExecutor(&config.Config{}).CountTokens(ctx, agTestAuth(""), req, cliproxyexecutor.Options{
			SourceFormat: sdktranslator.FromString("openai"),
		})
		if err == nil {
			t.Fatal("expected 400 error, got nil")
		}
		se, ok := err.(interface{ StatusCode() int })
		if !ok || se.StatusCode() != http.StatusBadRequest {
			t.Fatalf("err = %v (%T), want StatusCode 400", err, err)
		}
		if len(seen) != 2 {
			t.Fatalf("calls = %d (%v), want 2", len(seen), seen)
		}
	})

	t.Run("discover_models_429_not_masked_by_sandbox_lockdown", func(t *testing.T) {
		ctx := cliproxyexecutor.WithRoundTripper(context.Background(), agRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Scheme+"://"+r.URL.Host == antigravitySandboxBaseURLDaily {
				return agForbiddenResponse(r, agTestSandboxLockdownHTML), nil
			}
			return agStatusResponse(r, http.StatusTooManyRequests, `{"error":{"code":429,"message":"quota_exhausted"}}`), nil
		}))
		_, err := DiscoverAntigravityModels(ctx, agTestAuth(""), &config.Config{})
		if err == nil || !strings.Contains(err.Error(), "429") {
			t.Fatalf("DiscoverAntigravityModels err = %v, want status 429 preserved", err)
		}
	})
}
