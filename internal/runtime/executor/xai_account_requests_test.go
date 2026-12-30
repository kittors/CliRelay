package executor_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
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

type grokCall struct {
	path   string
	header http.Header
	raw    []byte
	body   []byte
}

// grokRig runs the relay's handlers, scheduler and executor against a stand-in
// for cli-chat-proxy.grok.com, with one Grok account.
type grokRig struct {
	t       *testing.T
	url     string
	manager *coreauth.Manager
	auth    *coreauth.Auth
	answer  atomic.Pointer[func(http.ResponseWriter, grokCall)]

	mu    sync.Mutex
	calls []grokCall
}

func grokCompleted(w http.ResponseWriter, _ grokCall) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\n"+
		"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r\",\"model\":\"grok-4.7\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":1,\"total_tokens\":2}}}\n\n")
}

func newGrokRig(t *testing.T, accountID string) *grokRig {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rig := &grokRig{t: t}
	rig.answerWith(grokCompleted)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		call := grokCall{path: r.URL.Path, header: r.Header.Clone(), raw: raw, body: raw}
		if r.Header.Get("Content-Encoding") == "zstd" {
			decoder, err := zstd.NewReader(bytes.NewReader(raw))
			if err == nil {
				call.body, _ = io.ReadAll(decoder)
				decoder.Close()
			}
		}
		rig.mu.Lock()
		rig.calls = append(rig.calls, call)
		rig.mu.Unlock()
		(*rig.answer.Load())(w, call)
	}))
	t.Cleanup(upstream.Close)
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}

	rig.manager = coreauth.NewManager(nil, nil, nil)
	rig.manager.RegisterExecutor(executor.NewXAIExecutor(&config.Config{}))
	rig.manager.SetRoundTripperProvider(&rewriteToLocalUpstreamProvider{target: target, transport: upstream.Client().Transport})
	rig.auth = &coreauth.Auth{
		ID: accountID, Provider: "xai", Status: coreauth.StatusActive,
		Attributes: map[string]string{"auth_kind": "oauth", "base_url": xaiauth.DefaultAPIBaseURL, "using_api": "false"},
		Metadata: map[string]any{
			"email": accountID + "@example.com", "sub": accountID + "-subject",
			"access_token": "fixture-access", "refresh_token": "fixture-refresh",
			"expired": time.Now().Add(5 * time.Hour).UTC().Format(time.RFC3339),
		},
	}
	if _, err = rig.manager.Register(context.Background(), rig.auth); err != nil {
		t.Fatal(err)
	}
	registry.GetGlobalRegistry().RegisterClient(accountID, "xai", []*registry.ModelInfo{{ID: "grok-4.7", Object: "model", OwnedBy: "xai"}})
	t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(accountID) })

	base := handlers.NewBaseAPIHandlers(&config.SDKConfig{}, rig.manager)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("apiKey", c.GetHeader("X-Test-Key")) })
	router.POST("/v1/chat/completions", openai.NewOpenAIAPIHandler(base).ChatCompletions)
	router.POST("/v1/responses", openai.NewOpenAIResponsesAPIHandler(base).Responses)
	downstream := httptest.NewServer(router)
	t.Cleanup(downstream.Close)
	rig.url = downstream.URL
	return rig
}

func (r *grokRig) answerWith(answer func(http.ResponseWriter, grokCall)) { r.answer.Store(&answer) }

// send posts body and returns the client's answer and what reached the upstream.
func (r *grokRig) send(path, body string, header map[string]string) (int, string, []grokCall) {
	r.t.Helper()
	r.mu.Lock()
	r.calls = nil
	r.mu.Unlock()
	req, err := http.NewRequest(http.MethodPost, r.url+path, strings.NewReader(body))
	if err != nil {
		r.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for key, value := range header {
		req.Header.Set(key, value)
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	answer, _ := io.ReadAll(resp.Body)
	r.mu.Lock()
	defer r.mu.Unlock()
	return resp.StatusCode, string(answer), append([]grokCall(nil), r.calls...)
}

func (r *grokRig) one(path, body string, header map[string]string) grokCall {
	r.t.Helper()
	status, answer, calls := r.send(path, body, header)
	if status != http.StatusOK || len(calls) != 1 {
		r.t.Fatalf("status %d, %d upstream requests, want 200 and one; answer: %.300s", status, len(calls), answer)
	}
	return calls[0]
}

func grokConversation(t *testing.T, call grokCall) string {
	t.Helper()
	id := gjson.GetBytes(call.body, "prompt_cache_key").String()
	if id == "" || call.header.Get("X-Grok-Conv-Id") != id || call.header.Get("X-Grok-Session-Id") != id {
		t.Fatalf("prompt_cache_key %q, conversation %q, session %q: want one id", id, call.header.Get("X-Grok-Conv-Id"), call.header.Get("X-Grok-Session-Id"))
	}
	return id
}

const (
	grokTurn1 = `{"model":"grok-4.7","stream":true,"messages":[{"role":"system","content":"s"},{"role":"user","content":"fix the build"}]}`
	grokTurn2 = `{"model":"grok-4.7","stream":true,"messages":[{"role":"system","content":"s"},{"role":"user","content":"fix the build"},{"role":"assistant","content":"done"},{"role":"user","content":"thanks"}]}`
	grokOther = `{"model":"grok-4.7","stream":true,"messages":[{"role":"system","content":"s"},{"role":"user","content":"write a poem"}]}`
)

// A conversation keeps one id for all of its turns, as the Grok CLI does, and
// shares it with no other conversation, caller or account.
func TestGrokConversationKeepsOneID(t *testing.T) {
	rig := newGrokRig(t, "xai-conversation")
	keyA, keyB := map[string]string{"X-Test-Key": "key-a"}, map[string]string{"X-Test-Key": "key-b"}

	first := rig.one("/v1/chat/completions", grokTurn1, keyA)
	id := grokConversation(t, first)
	second := rig.one("/v1/chat/completions", grokTurn2, keyA)
	if got := grokConversation(t, second); got != id {
		t.Fatalf("the second turn left as conversation %q, the first as %q", got, id)
	}
	if a, b := first.header.Get("X-Grok-Conv-Group-Id"), second.header.Get("X-Grok-Conv-Group-Id"); a == "" || a != b {
		t.Fatalf("conversation group changed between turns: %q, %q", a, b)
	}
	if a, b := first.header.Get("X-Grok-Req-Id"), second.header.Get("X-Grok-Req-Id"); a == b {
		t.Fatalf("two requests share the request id %q", a)
	}

	seen := map[string]string{id: "the first conversation"}
	for name, call := range map[string]grokCall{
		"another conversation": rig.one("/v1/chat/completions", grokOther, keyA),
		"another caller":       rig.one("/v1/chat/completions", grokTurn1, keyB),
		"another account":      newGrokRig(t, "xai-conversation-2").one("/v1/chat/completions", grokTurn1, keyA),
	} {
		got := grokConversation(t, call)
		if other, taken := seen[got]; taken {
			t.Fatalf("%s shares the id of %s", name, other)
		}
		seen[got] = name
	}
}

// A cache key the client chose keeps its conversations apart, but does not leave
// as it is: two callers may choose the same one.
func TestGrokConversationFollowsTheClientsCacheKey(t *testing.T) {
	rig := newGrokRig(t, "xai-client-key")
	request := func(key string) string {
		return `{"model":"grok-4.7","stream":true,"prompt_cache_key":"` + key + `","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`
	}
	one := grokConversation(t, rig.one("/v1/responses", request("thread-1"), nil))
	if again := grokConversation(t, rig.one("/v1/responses", request("thread-1"), nil)); again != one || one == "thread-1" {
		t.Fatalf("ids %q and %q, want one derived id", one, again)
	}
	if two := grokConversation(t, rig.one("/v1/responses", request("thread-2"), nil)); two == one {
		t.Fatal("two client cache keys became one conversation")
	}
}

// A Grok CLI caller says which conversation it is in. Which user and computer
// the account is stays the account's: the caller's own are somebody else's.
func TestGrokAccountKeepsItsUserAndComputer(t *testing.T) {
	rig := newGrokRig(t, "xai-own-identity")
	own := rig.one("/v1/chat/completions", grokTurn1, nil)
	caller := rig.one("/v1/chat/completions", grokTurn1, map[string]string{
		"X-Grok-Conv-Id":       "caller-conversation",
		"X-Grok-Session-Id":    "caller-session",
		"X-Grok-Agent-Id":      "caller-computer",
		"X-Grok-User-Id":       "caller-user",
		"X-Grok-Deployment-Id": "caller-deployment",
	})
	for _, name := range []string{"X-Grok-Agent-Id", "X-Grok-User-Id", "X-Grok-Deployment-Id", "User-Agent", "X-Grok-Client-Version", "X-Grok-Client-Identifier"} {
		if a, b := own.header.Get(name), caller.header.Get(name); a != b {
			t.Errorf("%s = %q for one caller and %q for another", name, a, b)
		}
	}
	if got := own.header.Get("X-Grok-User-Id"); got != "xai-own-identity-subject" {
		t.Errorf("X-Grok-User-Id = %q, want the account's", got)
	}
	if caller.header.Get("X-Grok-Conv-Id") != "caller-conversation" || caller.header.Get("X-Grok-Session-Id") != "caller-session" ||
		gjson.GetBytes(caller.body, "prompt_cache_key").String() != "caller-conversation" {
		t.Errorf("the caller's conversation did not go through: %v", caller.header)
	}
}

func bigGrokTurn(size int) string {
	return `{"model":"grok-4.7","stream":true,"messages":[{"role":"user","content":"` + strings.Repeat("a line of the transcript. ", size/26) + `"}]}`
}

// Bodies are compressed exactly when the Grok CLI compresses: from 64 KiB, and
// only after the proxy said it takes zstd.
func TestGrokRequestsAreCompressedLikeTheCLIs(t *testing.T) {
	rig := newGrokRig(t, "xai-zstd")
	big, small := bigGrokTurn(300<<10), bigGrokTurn(20<<10)

	t.Cleanup(executor.SetXAIProxyZstdForTest(false))
	plain := rig.one("/v1/chat/completions", big, nil)
	if got := plain.header.Get("Content-Encoding"); got != "" {
		t.Fatalf("Content-Encoding = %q before the proxy offered it", got)
	}

	executor.SetXAIProxyZstdForTest(true)
	packed := rig.one("/v1/chat/completions", big, nil)
	if got := packed.header.Get("Content-Encoding"); got != "zstd" || len(packed.raw)*4 > len(plain.raw) {
		t.Fatalf("Content-Encoding = %q, %d bytes for %d", got, len(packed.raw), len(plain.raw))
	}
	if !bytes.Equal(packed.body, plain.body) {
		t.Fatal("the compressed request does not decode to the plain one")
	}
	if got := rig.one("/v1/chat/completions", small, nil).header.Get("Content-Encoding"); got != "" {
		t.Fatalf("a small body left with Content-Encoding %q", got)
	}
}

// An advertisement that turns out wrong costs the caller nothing, and is not
// tried again on every request.
func TestGrokCompressionStepsAsideWhenRefused(t *testing.T) {
	t.Cleanup(executor.SetXAIProxyZstdForTest(true))
	rig := newGrokRig(t, "xai-zstd-refused")
	rig.answerWith(func(w http.ResponseWriter, call grokCall) {
		if call.header.Get("Content-Encoding") != "" {
			http.Error(w, `{"error":"bad body"}`, http.StatusBadRequest)
			return
		}
		grokCompleted(w, call)
	})
	status, answer, calls := rig.send("/v1/chat/completions", bigGrokTurn(300<<10), nil)
	if status != http.StatusOK || len(calls) != 2 || !strings.Contains(answer, "ok") {
		t.Fatalf("status %d after %d upstream requests: %.200s", status, len(calls), answer)
	}
	if !bytes.Equal(calls[0].body, calls[1].body) {
		t.Fatal("the plain request differs from the compressed one")
	}
	if got := rig.one("/v1/chat/completions", bigGrokTurn(300<<10), nil).header.Get("Content-Encoding"); got != "" {
		t.Fatalf("the next request left with Content-Encoding %q", got)
	}
}

// cli-chat-proxy answers an upload that took too long with a 401. The token is
// fine: it must not be refreshed, nobody else on the account may have to wait,
// and the same body must not be uploaded again.
func TestGrokSlowUploadIsNotADeadToken(t *testing.T) {
	refusal := func(delay time.Duration) func(http.ResponseWriter, grokCall) {
		return func(w http.ResponseWriter, _ grokCall) {
			time.Sleep(delay)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"Authentication required"}`)
		}
	}
	state := func(rig *grokRig) *coreauth.Auth {
		auth, ok := rig.manager.GetByID(rig.auth.ID)
		if !ok {
			t.Fatal("the account is gone")
		}
		return auth
	}

	t.Run("slow", func(t *testing.T) {
		t.Cleanup(executor.SetXAISlowUploadAfterForTest(50 * time.Millisecond))
		rig := newGrokRig(t, "xai-slow-upload")
		rig.answerWith(refusal(120 * time.Millisecond))
		status, answer, calls := rig.send("/v1/chat/completions", grokTurn1, nil)
		if len(calls) != 1 || status != http.StatusGatewayTimeout || !strings.Contains(answer, "upload_too_slow") {
			t.Fatalf("status %d after %d uploads: %.300s", status, len(calls), answer)
		}
		if auth := state(rig); auth.Unavailable || auth.LastError != nil || auth.Metadata[coreauth.XAIOAuthHealthMetadataKey] != nil {
			t.Fatalf("the account was marked: unavailable=%t error=%v health=%v", auth.Unavailable, auth.LastError, auth.Metadata[coreauth.XAIOAuthHealthMetadataKey])
		}
		rig.answerWith(grokCompleted)
		rig.one("/v1/chat/completions", grokOther, nil)
	})

	t.Run("quick", func(t *testing.T) {
		rig := newGrokRig(t, "xai-dead-token")
		rig.answerWith(refusal(0))
		if status, answer, _ := rig.send("/v1/chat/completions", grokTurn1, nil); status != http.StatusUnauthorized {
			t.Fatalf("status = %d, want the 401: %.300s", status, answer)
		}
		if health, _ := state(rig).Metadata[coreauth.XAIOAuthHealthMetadataKey].(map[string]any); health["status"] != "refresh_pending" {
			t.Fatalf("a refused token must be refreshed, health = %v", health)
		}
	})
}
