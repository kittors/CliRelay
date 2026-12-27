package executor_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	xaiauth "github.com/router-for-me/CLIProxyAPI/v6/internal/auth/xai"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/runtime/executor"
	_ "github.com/router-for-me/CLIProxyAPI/v6/internal/translator"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers/openai"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	"github.com/tidwall/gjson"
)

type rewriteToLocalUpstreamProvider struct {
	target    *url.URL
	transport http.RoundTripper
	onRequest func(req *http.Request)
}

func (p *rewriteToLocalUpstreamProvider) RoundTripperFor(*coreauth.Auth) http.RoundTripper {
	return roundTripperAdapter(func(req *http.Request) (*http.Response, error) {
		if p.onRequest != nil {
			p.onRequest(req)
		}
		cloned := req.Clone(req.Context())
		cloned.URL.Scheme = p.target.Scheme
		cloned.URL.Host = p.target.Host
		cloned.Host = p.target.Host
		return p.transport.RoundTrip(cloned)
	})
}

type roundTripperAdapter func(*http.Request) (*http.Response, error)

func (f roundTripperAdapter) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestXAILoopGuardRealHTTPEndToEndAcceptance(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const totalSegments = 40000
	expectedTools := []struct {
		callID string
		name   string
		arg1   string
		arg2   string
	}{
		{callID: "call_e2e_1", name: "read_file", arg1: `{"path":"internal/`, arg2: `xai.go"}`},
		{callID: "call_e2e_2", name: "grep_search", arg1: `{"query":"doom_loop"`, arg2: `,"limit":10}`},
		{callID: "call_e2e_3", name: "run_test", arg1: `{"pkg":"./internal/`, arg2: `runtime/executor"}`},
	}

	var mode atomic.Int32 // 1=40k stream, 2=abort error, 3=normal ok, 4=incomplete, 5=normal ok
	var mu sync.Mutex
	var lastUpstreamURL string
	var lastDoomHeader string
	var lastRepHeader string
	var lastUpstreamBody []byte

	mockGrok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		lastUpstreamBody = body
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		switch mode.Load() {
		case 1:
			bw := bufio.NewWriterSize(w, 64*1024)
			_, _ = bw.WriteString("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_40k\",\"model\":\"grok-4.7\",\"created_at\":1710000001}}\n\n")
			for i := 0; i < totalSegments; i++ {
				if i == 10000 {
					_, _ = bw.WriteString("event: response.reasoning_summary_text.delta\ndata: {\"type\":\"response.reasoning_summary_text.delta\",\"delta\":\"thinking step 1\"}\n\n")
					_, _ = bw.WriteString("event: response.doom_loop_check\ndata: {\"sequence_number\":10001,\"type\":\"response.doom_loop_check\",\"doom_loop_check\":{\"triggers\":[\"tail_repetition:4@response\"]}}\n\n")
				}
				if i == 20000 {
					_, _ = bw.WriteString("event: response.reasoning_summary_text.delta\ndata: {\"type\":\"response.reasoning_summary_text.delta\",\"delta\":\"thinking step 2\"}\n\n")
				}
				if i == 30000 {
					_, _ = bw.WriteString("event: response.doom_loop_check\ndata: {\"sequence_number\":30001,\"type\":\"response.doom_loop_check\",\"doom_loop_check\":{\"triggers\":[\"exact_repetition:64\"]}}\n\n")
				}
				_, _ = bw.WriteString("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"好。#")
				_, _ = bw.WriteString(strconv.Itoa(i))
				_, _ = bw.WriteString("\"}\n\n")
			}
			for idx, tc := range expectedTools {
				outIdx := idx + 1
				_, _ = fmt.Fprintf(bw, "event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":%d,\"item\":{\"type\":\"function_call\",\"id\":\"fc_%d\",\"call_id\":%q,\"name\":%q,\"status\":\"in_progress\"}}\n\n", outIdx, outIdx, tc.callID, tc.name)
				_, _ = fmt.Fprintf(bw, "event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"output_index\":%d,\"delta\":%s}\n\n", outIdx, strconv.Quote(tc.arg1))
				_, _ = fmt.Fprintf(bw, "event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"output_index\":%d,\"delta\":%s}\n\n", outIdx, strconv.Quote(tc.arg2))
				_, _ = fmt.Fprintf(bw, "event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":%d,\"item\":{\"type\":\"function_call\",\"id\":\"fc_%d\",\"call_id\":%q,\"name\":%q,\"arguments\":%s}}\n\n", outIdx, outIdx, tc.callID, tc.name, strconv.Quote(tc.arg1+tc.arg2))
			}
			_, _ = bw.WriteString("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_40k\",\"model\":\"grok-4.7\",\"status\":\"completed\",\"usage\":{\"input_tokens\":100,\"output_tokens\":40000,\"total_tokens\":40100}}}\n\n")
			_ = bw.Flush()
			if flusher != nil {
				flusher.Flush()
			}
		case 2:
			_, _ = io.WriteString(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_abort\",\"model\":\"grok-4.7\",\"created_at\":1710000002}}\n\n")
			_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"partial before abort\"}\n\n")
			_, _ = io.WriteString(w, "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_abort\",\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"Internal error during token generation\"}}}\n\n")
		case 4:
			_, _ = io.WriteString(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_inc\",\"model\":\"grok-4.7\",\"created_at\":1710000004}}\n\n")
			_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"truncated output\"}\n\n")
			_, _ = io.WriteString(w, "event: response.incomplete\ndata: {\"type\":\"response.incomplete\",\"response\":{\"id\":\"resp_inc\",\"model\":\"grok-4.7\",\"status\":\"incomplete\",\"incomplete_details\":{\"reason\":\"max_output_tokens\"},\"output\":[],\"usage\":{\"input_tokens\":100,\"output_tokens\":16384,\"total_tokens\":16484}}}\n\n")
		default:
			_, _ = io.WriteString(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_ok\",\"model\":\"grok-4.7\",\"created_at\":1710000005}}\n\n")
			_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"healthy-ok\"}\n\n")
			_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_ok\",\"model\":\"grok-4.7\",\"status\":\"completed\",\"usage\":{\"input_tokens\":10,\"output_tokens\":2,\"total_tokens\":12}}}\n\n")
		}
	}))
	t.Cleanup(mockGrok.Close)

	targetURL, err := url.Parse(mockGrok.URL)
	if err != nil {
		t.Fatal(err)
	}

	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(executor.NewXAIExecutor(&config.Config{}))
	manager.SetRoundTripperProvider(&rewriteToLocalUpstreamProvider{
		target:    targetURL,
		transport: mockGrok.Client().Transport,
		onRequest: func(req *http.Request) {
			mu.Lock()
			lastUpstreamURL = req.URL.String()
			lastDoomHeader = req.Header.Get("X-Grok-Doom-Loop-Check")
			lastRepHeader = req.Header.Get("X-Grok-Exact-Repetition-Check")
			mu.Unlock()
		},
	})

	auth := &coreauth.Auth{
		ID:       "xai-e2e-cli-proxy",
		Provider: "xai",
		Status:   coreauth.StatusActive,
		Attributes: map[string]string{
			"auth_kind": "oauth",
			"api_key":   "oauth-fixture-token",
			"base_url":  xaiauth.DefaultAPIBaseURL,
			"using_api": "false",
		},
		Metadata: map[string]any{
			"email": "e2e@example.com",
			"sub":   "e2e-subject",
		},
	}
	if _, err := manager.Register(context.Background(), auth); err != nil {
		t.Fatal(err)
	}
	registry.GetGlobalRegistry().RegisterClient(auth.ID, "xai", []*registry.ModelInfo{{ID: "grok-4.7", Object: "model", OwnedBy: "xai"}})
	t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(auth.ID) })

	handler := openai.NewOpenAIAPIHandler(handlers.NewBaseAPIHandlers(&config.SDKConfig{}, manager))
	router := gin.New()
	router.POST("/v1/chat/completions", handler.ChatCompletions)
	downstream := httptest.NewServer(router)
	t.Cleanup(downstream.Close)

	client := &http.Client{Timeout: 30 * time.Second}

	// Step 1: 40,000 segments + reasoning deltas + doom_loop_check + 3 tool calls via /v1/chat/completions.
	mode.Store(1)
	step1Req := `{
		"model":"grok-4.7",
		"stream":true,
		"max_tokens":500000,
		"stream_options":{"include_usage":true},
		"messages":[
			{"role":"user","content":"run"},
			{"role":"assistant","content":null,"tool_calls":[{"id":"hist_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.go\"}"}}]},
			{"role":"tool","tool_call_id":"hist_1","content":"ok"},
			{"role":"user","content":"continue"}
		]
	}`
	resp1, err := client.Post(downstream.URL+"/v1/chat/completions", "application/json", strings.NewReader(step1Req))
	if err != nil {
		t.Fatalf("step 1 post failed: %v", err)
	}
	if resp1.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp1.Body)
		_ = resp1.Body.Close()
		t.Fatalf("step 1 status = %d, want 200; body=%s", resp1.StatusCode, string(b))
	}

	var gotContent strings.Builder
	type accTool struct {
		id   string
		name string
		args strings.Builder
	}
	gotTools := map[int]*accTool{}
	var gotFinishReason string
	var gotUsageTotal int64
	scanner := bufio.NewScanner(resp1.Body)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data: "))
		if raw == "[DONE]" {
			continue
		}
		parsed := gjson.Parse(raw)
		if delta := parsed.Get("choices.0.delta.content"); delta.Exists() {
			gotContent.WriteString(delta.String())
		}
		if tcs := parsed.Get("choices.0.delta.tool_calls"); tcs.Exists() && tcs.IsArray() {
			for _, tc := range tcs.Array() {
				idx := int(tc.Get("index").Int())
				entry := gotTools[idx]
				if entry == nil {
					entry = &accTool{}
					gotTools[idx] = entry
				}
				if id := tc.Get("id").String(); id != "" {
					entry.id = id
				}
				if name := tc.Get("function.name").String(); name != "" {
					entry.name = name
				}
				if args := tc.Get("function.arguments").String(); args != "" {
					entry.args.WriteString(args)
				}
			}
		}
		if fr := parsed.Get("choices.0.finish_reason").String(); fr != "" {
			gotFinishReason = fr
		}
		if total := parsed.Get("usage.total_tokens").Int(); total > 0 {
			gotUsageTotal = total
		}
	}
	_ = resp1.Body.Close()
	if err := scanner.Err(); err != nil {
		t.Fatalf("step 1 scan failed: %v", err)
	}

	var wantContent strings.Builder
	for i := 0; i < totalSegments; i++ {
		wantContent.WriteString("好。#")
		wantContent.WriteString(strconv.Itoa(i))
	}
	if gotContent.String() != wantContent.String() {
		t.Fatalf("step 1 content mismatch: got len=%d, want len=%d", gotContent.Len(), wantContent.Len())
	}
	if len(gotTools) != len(expectedTools) {
		t.Fatalf("step 1 tool count = %d, want %d", len(gotTools), len(expectedTools))
	}
	for i, want := range expectedTools {
		got := gotTools[i]
		if got == nil || got.id != want.callID || got.name != want.name || got.args.String() != want.arg1+want.arg2 {
			t.Fatalf("step 1 tool[%d] mismatch: got=%+v want=%+v", i, got, want)
		}
	}

	mu.Lock()
	gotURL, gotDoom, gotRep, gotUpBody := lastUpstreamURL, lastDoomHeader, lastRepHeader, append([]byte(nil), lastUpstreamBody...)
	mu.Unlock()
	if gotURL != xaiauth.CLIChatProxyBaseURL+"/responses" {
		t.Fatalf("upstream URL = %q, want %q", gotURL, xaiauth.CLIChatProxyBaseURL+"/responses")
	}
	if gotDoom != "1024" || gotRep != "64" {
		t.Fatalf("guard headers = (%q, %q), want (1024, 64)", gotDoom, gotRep)
	}
	if got := gjson.GetBytes(gotUpBody, "max_output_tokens").Int(); got != 128000 {
		t.Fatalf("upstream max_output_tokens = %d, want 128000", got)
	}
	if strings.Contains(string(gotUpBody), `"role":"assistant","content":[]`) {
		t.Fatalf("upstream input still contained empty assistant message: %s", gotUpBody)
	}
	t.Logf("E2E_STEP1: url=%s doom_header=%s rep_header=%s max_output_tokens=%d segments=%d bytes=%d tools=%d finish_reason=%s usage_total=%d",
		gotURL, gotDoom, gotRep, gjson.GetBytes(gotUpBody, "max_output_tokens").Int(), totalSegments, gotContent.Len(), len(gotTools), gotFinishReason, gotUsageTotal)

	// Step 2: Partial text then "Internal error during token generation", followed immediately by normal request -> 200.
	mode.Store(2)
	simpleReq := `{"model":"grok-4.7","stream":true,"max_tokens":256,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"ping"}]}`
	resp2a, err := client.Post(downstream.URL+"/v1/chat/completions", "application/json", strings.NewReader(simpleReq))
	if err != nil {
		t.Fatal(err)
	}
	b2a, _ := io.ReadAll(resp2a.Body)
	_ = resp2a.Body.Close()
	if !strings.Contains(string(b2a), "partial before abort") || !strings.Contains(strings.ToLower(string(b2a)), "internal error during token generation") {
		t.Fatalf("step 2a unexpected body: %s", string(b2a))
	}

	mode.Store(3)
	resp2b, err := client.Post(downstream.URL+"/v1/chat/completions", "application/json", strings.NewReader(simpleReq))
	if err != nil {
		t.Fatal(err)
	}
	b2b, _ := io.ReadAll(resp2b.Body)
	_ = resp2b.Body.Close()
	if resp2b.StatusCode != http.StatusOK || !strings.Contains(string(b2b), "healthy-ok") {
		t.Fatalf("step 2b status=%d body=%s, want 200 with healthy-ok", resp2b.StatusCode, string(b2b))
	}
	t.Logf("E2E_STEP2: first_has_abort_error=true second_status=%d second_has_healthy_ok=%v", resp2b.StatusCode, strings.Contains(string(b2b), "healthy-ok"))

	// Step 3: response.incomplete (max_output_tokens), followed immediately by normal request -> 200.
	mode.Store(4)
	resp3a, err := client.Post(downstream.URL+"/v1/chat/completions", "application/json", strings.NewReader(simpleReq))
	if err != nil {
		t.Fatal(err)
	}
	b3a, _ := io.ReadAll(resp3a.Body)
	_ = resp3a.Body.Close()
	if resp3a.StatusCode != http.StatusOK || !strings.Contains(string(b3a), `"finish_reason":"length"`) || !strings.Contains(string(b3a), `"completion_tokens":16384`) {
		t.Fatalf("step 3a status=%d body=%s, want 200 with finish_reason=length and usage", resp3a.StatusCode, string(b3a))
	}

	mode.Store(5)
	resp3b, err := client.Post(downstream.URL+"/v1/chat/completions", "application/json", strings.NewReader(simpleReq))
	if err != nil {
		t.Fatal(err)
	}
	b3b, _ := io.ReadAll(resp3b.Body)
	_ = resp3b.Body.Close()
	if resp3b.StatusCode != http.StatusOK || !strings.Contains(string(b3b), "healthy-ok") {
		t.Fatalf("step 3b status=%d body=%s, want 200 with healthy-ok", resp3b.StatusCode, string(b3b))
	}
	t.Logf("E2E_STEP3: first_status=%d finish_reason_length=%v second_status=%d second_has_healthy_ok=%v",
		resp3a.StatusCode, strings.Contains(string(b3a), `"finish_reason":"length"`), resp3b.StatusCode, strings.Contains(string(b3b), "healthy-ok"))
}
