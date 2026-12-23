package executor

import (
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/tidwall/gjson"
)

func wsMidStreamResponder(t *testing.T, tailEvent string, sawFileID *atomic.Bool) func(http.ResponseWriter, *http.Request) bool {
	return func(w http.ResponseWriter, r *http.Request) bool {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade websocket: %v", err)
			return true
		}
		defer func() { _ = conn.Close() }()
		_, msg, err := conn.ReadMessage()
		if err != nil {
			t.Errorf("read websocket message: %v", err)
			return true
		}
		if gjson.GetBytes(msg, "input.0.content.0.file_id").String() != "" && !strings.Contains(string(msg), "data:image/") {
			sawFileID.Store(true)
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"resp_mid","object":"response","status":"in_progress","output":[]}}`))
		_ = conn.WriteMessage(websocket.TextMessage, []byte(tailEvent))
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
		return true
	}
}

func TestCodexImageFilesE2E_HTTPStreamFailureRejection(t *testing.T) {
	const (
		deadEvent       = `{"type":"response.failed","response":{"error":{"code":"invalid_value","message":"Failed to download file. File URL is invalid."}}}`
		overloadedEvent = `{"type":"response.failed","response":{"error":{"code":"server_is_overloaded","message":"Server is currently overloaded."}}}`
	)

	for _, tc := range []struct {
		name        string
		stream      bool
		event       string
		wantCleared bool
		wantErrPart string
	}{
		{"nonstream_dead_file", false, deadEvent, true, "Failed to download file"},
		{"stream_dead_file", true, deadEvent, true, "Failed to download file"},
		{"nonstream_other_error", false, overloadedEvent, false, "overloaded"},
		{"stream_other_error", true, overloadedEvent, false, "overloaded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up := newImageFilesE2EUpstream(t, []string{incReplyText1}, []string{incReplyText2})
			exec, _ := newImageFilesE2EExecutor(t,
				config.CodexUpstreamIncrementalConfig{Mode: config.CodexUpstreamIncrementalOff},
				config.CodexImageFilesConfig{Enabled: true, MinImageKB: 32},
			)
			auth := up.auth("auth-http-mid", "acct-http-mid")
			imgA := randomImageDataURL(91, 36<<10)
			u1 := fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_image","image_url":"%s"}]}`, imgA)
			digest := findCodexInlineImages([]byte(`{"input":[` + u1 + `]}`))[0].digest
			cacheKey := "conv-http-mid-" + tc.name

			// Turn 1 sends the inline image and completes background upload.
			if _, err := runResponsesTurnE2E(t, exec, incCtx(), auth, cacheKey, tc.stream, u1); err != nil {
				t.Fatalf("turn 1 error = %v", err)
			}
			waitImagePoolIdle(t, exec.imageFiles)
			if got := exec.imageFiles.lookup(auth, []codexInlineImage{{digest: digest}}); len(got) != 1 {
				t.Fatalf("expected cached file_id after turn 1, got %+v", got)
			}

			// Turn 2 gets HTTP 200 SSE followed by response.failed without type or status.
			var injected atomic.Bool
			up.mu.Lock()
			up.httpResponder = func(w http.ResponseWriter, r *http.Request, body string) bool {
				if !injected.CompareAndSwap(false, true) {
					return false
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprintf(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_http_mid\",\"object\":\"response\",\"status\":\"in_progress\",\"output\":[]}}\n\n")
				_, _ = fmt.Fprintf(w, "event: response.failed\ndata: %s\n\n", tc.event)
				return true
			}
			up.mu.Unlock()

			_, err := runResponsesTurnE2E(t, exec, incCtx(), auth, cacheKey, tc.stream, u1)
			if err == nil || !strings.Contains(err.Error(), tc.wantErrPart) {
				t.Fatalf("turn 2 error = %v, want substring %q", err, tc.wantErrPart)
			}

			cached := exec.imageFiles.lookup(auth, []codexInlineImage{{digest: digest}})
			if tc.wantCleared && len(cached) != 0 {
				t.Fatalf("dead-file response.failed must clear cache, got %+v", cached)
			}
			if !tc.wantCleared && len(cached) != 1 {
				t.Fatalf("non-dead-file response.failed must keep cached file_id, got %+v", cached)
			}

			// Turn 3 verifies what actually goes upstream after the turn 2 failure.
			if _, err := runResponsesTurnE2E(t, exec, incCtx(), auth, cacheKey, tc.stream, u1); err != nil {
				t.Fatalf("turn 3 error = %v", err)
			}
			bodies := up.httpBodies()
			if len(bodies) != 3 {
				t.Fatalf("http requests = %d, want 3", len(bodies))
			}
			if !strings.Contains(bodies[0], imgA) || strings.Contains(bodies[0], `"file_id"`) {
				t.Fatalf("turn 1 must send inline image without file_id")
			}
			if !strings.Contains(bodies[1], `"file_id"`) || strings.Contains(bodies[1], "data:image/") {
				t.Fatalf("turn 2 must send file_id without inline image")
			}
			if tc.wantCleared {
				if !strings.Contains(bodies[2], imgA) || strings.Contains(bodies[2], `"file_id"`) {
					t.Fatalf("turn 3 after dead-file failure must send inline image without file_id")
				}
			} else {
				if !strings.Contains(bodies[2], `"file_id"`) || strings.Contains(bodies[2], "data:image/") {
					t.Fatalf("turn 3 after non-dead-file failure must keep using file_id")
				}
			}
		})
	}
}

func TestCodexImageFilesE2E_ClearsRecordOnAuthSwitch(t *testing.T) {
	up := newImageFilesE2EUpstream(t, []string{incReplyText1}, []string{incReplyText2})
	execOn, _ := newImageFilesE2EExecutor(t,
		config.CodexUpstreamIncrementalConfig{Mode: config.CodexUpstreamIncrementalOff},
		config.CodexImageFilesConfig{Enabled: true, MinImageKB: 32},
	)
	execOff, _ := newImageFilesE2EExecutor(t,
		config.CodexUpstreamIncrementalConfig{Mode: config.CodexUpstreamIncrementalOff},
		config.CodexImageFilesConfig{Enabled: false},
	)
	imgA := randomImageDataURL(95, 36<<10)
	u1 := fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_image","image_url":"%s"}]}`, imgA)

	oauthAuth := up.auth("auth-oauth-switch", "acct-oauth-switch")
	apiAuth := up.auth("auth-api-switch", "acct-api-switch")
	apiAuth.Attributes["api_key"] = "upstream-api-key"

	ctx, ginCtx := e2eCtxWithGin("")
	if _, err := runResponsesTurnE2E(t, execOn, ctx, oauthAuth, "conv-switch-1", false, u1); err != nil {
		t.Fatalf("oauth turn error = %v", err)
	}
	waitImagePoolIdle(t, execOn.imageFiles)
	if got := codexImageFilesRecordFromContext(ginCtx); len(got) == 0 {
		t.Fatal("expected codex_image_files record after OAuth turn")
	}

	// Feature disabled must leave the context untouched.
	if _, err := runResponsesTurnE2E(t, execOff, ctx, apiAuth, "conv-switch-off", false, u1); err != nil {
		t.Fatalf("disabled turn error = %v", err)
	}
	if got := codexImageFilesRecordFromContext(ginCtx); len(got) == 0 {
		t.Fatal("disabled feature must not clear existing codex_image_files record")
	}

	// Feature enabled switching from OAuth to API key must clear the stale record.
	if _, err := runResponsesTurnE2E(t, execOn, ctx, apiAuth, "conv-switch-2", false, u1); err != nil {
		t.Fatalf("api key turn error = %v", err)
	}
	if got := codexImageFilesRecordFromContext(ginCtx); got != nil {
		t.Fatalf("expected cleared codex_image_files record after switching to API key, got %+v", got)
	}
}
