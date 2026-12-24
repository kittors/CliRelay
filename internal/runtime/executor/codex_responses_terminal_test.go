package executor

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	coreusage "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/usage"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	"github.com/tidwall/gjson"
)

func TestValidCodexResponsesTerminal(t *testing.T) {
	for _, tc := range []struct {
		name, payload string
		want          bool
	}{
		{"completed", `{"type":"response.completed","response":{"status":"completed"}}`, true},
		{"incomplete", `{"type":"response.incomplete","response":{"status":"incomplete"}}`, true},
		{"compatible_missing_status", `{"type":"response.completed","response":{}}`, true},
		{"malformed_JSON", `{"type":"response.completed","response":{}`, false},
		{"bare_completed", `{"type":"response.completed"}`, false},
		{"bare_incomplete", `{"type":"response.incomplete"}`, false},
		{"null_response", `{"type":"response.completed","response":null}`, false},
		{"array_response", `{"type":"response.incomplete","response":[]}`, false},
		{"root_array", `[{"type":"response.completed","response":{}}]`, false},
		{"failed", `{"type":"response.failed","response":{}}`, false},
		{"nonstring_type", `{"type":true,"response":{}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := validCodexResponsesTerminal([]byte(tc.payload)); got != tc.want {
				t.Errorf("valid=%t want=%t", got, tc.want)
			}
		})
	}
}

func codexTerminalJSON(kind string, tokens bool) string {
	usage := `"input_tokens":0,"output_tokens":0,"total_tokens":0`
	if tokens {
		usage = `"input_tokens":3,"output_tokens":2,"total_tokens":5`
	}
	return fmt.Sprintf(`{"type":"response.%s","response":{"status":%q,"output":[],"usage":{%s}}}`, kind, kind, usage)
}

// #1185 supplied the terminal-close regression. Cover incomplete and actual
// accounting too: cancellation-aware sends cannot deliver a post-cancel error.
func TestCodexTerminalUsageAndLateErrors(t *testing.T) {
	for _, kind := range []string{"completed", "incomplete"} {
		for _, scenario := range []string{"EOF", "read_error", "duplicate", "duplicate_zero", "duplicate_changed", "late_error", "cancel_on_late_error", "cancel_before_late_error_data"} {
			t.Run(kind+"/"+scenario, func(t *testing.T) {
				terminal := codexTerminalJSON(kind, true)
				body := "data: " + terminal + "\n\n"
				if scenario == "duplicate" {
					body += body
				}
				if scenario == "duplicate_zero" {
					body += "data: " + codexTerminalJSON(kind, false) + "\n\n"
				}
				if scenario == "duplicate_changed" {
					body += "data: " + strings.ReplaceAll(terminal, "3", "9") + "\n\n"
				}
				if strings.Contains(scenario, "late_error") {
					body += "event: error\ndata: " + `{"type":"error","code":"internal_server_error","message":"late provider refusal"}` + "\n\n"
				}
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					if scenario == "read_error" {
						w.Header().Set("Content-Length", strconv.Itoa(len(body)+64))
					}
					_, _ = w.Write([]byte(body))
				}))
				defer server.Close()
				p := &usageCapturePlugin{records: make(chan coreusage.Record, 32)}
				coreusage.RegisterPlugin(p)
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				req, opts := codexTerminalRequest()
				stream, err := NewCodexExecutor(&config.Config{}).ExecuteStream(ctx, codexTerminalAuth(t.Name(), server.URL), req, opts)
				if err != nil {
					t.Fatal(err)
				}
				var chunkErr error
				for chunk := range stream.Chunks {
					if (scenario == "cancel_on_late_error" && strings.Contains(string(chunk.Payload), "late provider refusal")) ||
						(scenario == "cancel_before_late_error_data" && strings.Contains(string(chunk.Payload), "event: error")) {
						cancel()
					}
					if chunk.Err != nil {
						chunkErr = chunk.Err
					}
				}
				failed := strings.Contains(scenario, "late_error")
				if !strings.HasPrefix(scenario, "cancel_") && (chunkErr != nil) != failed {
					t.Errorf("chunk error=%v want failed=%v", chunkErr, failed)
				}
				records := codexTerminalRecords(t, p, t.Name())
				if len(records) != 1 {
					t.Fatalf("records=%d want 1", len(records))
				}
				record := records[0]
				if record.Failed != failed || record.Detail.InputTokens != 3 || record.Detail.OutputTokens != 2 || record.Detail.TotalTokens != 5 {
					t.Errorf("record failed=%t detail=%+v", record.Failed, record.Detail)
				}
			})
		}
	}
}

func TestCodexTerminalMultilineAndNonStreamError(t *testing.T) {
	for _, kind := range []string{"completed", "incomplete"} {
		for _, mode := range []string{"stream", "nonstream"} {
			for _, lateError := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/error=%t", kind, mode, lateError), func(t *testing.T) {
					body := fmt.Sprintf("event: response.%s\ndata: {\"type\":\"response.%s\",\ndata: \"response\":{\"status\":%q,\"output\":[],\"usage\":{\"input_tokens\":3,\"output_tokens\":2,\"total_tokens\":5}}}\n\n", kind, kind, kind)
					if lateError {
						body += "event: error\ndata: " + `{"type":"error","code":"internal_server_error","message":"late provider refusal"}` + "\n\n"
					}
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						w.Header().Set("Content-Type", "text/event-stream")
						_, _ = w.Write([]byte(body))
					}))
					defer server.Close()
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					defer cancel()
					req, opts := codexTerminalRequest()
					executor := NewCodexExecutor(&config.Config{})
					p := &usageCapturePlugin{records: make(chan coreusage.Record, 32)}
					coreusage.RegisterPlugin(p)
					auth := codexTerminalAuth(t.Name(), server.URL)
					var resultErr error
					if mode == "stream" {
						stream, err := executor.ExecuteStream(ctx, auth, req, opts)
						if err != nil {
							t.Fatal(err)
						}
						for chunk := range stream.Chunks {
							if chunk.Err != nil {
								resultErr = chunk.Err
							}
						}
					} else {
						result, err := executor.Execute(ctx, auth, req, opts)
						resultErr = err
						if err == nil && gjson.GetBytes(result.Payload, "status").String() != kind {
							t.Errorf("response=%s", result.Payload)
						}
					}
					if (resultErr != nil) != lateError {
						t.Errorf("error=%v want error=%t", resultErr, lateError)
					}
					records := codexTerminalRecords(t, p, t.Name())
					if len(records) != 1 || records[0].Failed != lateError || records[0].Detail.TotalTokens != 5 {
						t.Errorf("multiline %s records=%+v", mode, records)
					}
				})
			}
		}
	}
}

func TestCodexTerminalNonStreamIgnoresLaterOutputItems(t *testing.T) {
	body := "data: " + codexTerminalJSON("completed", true) + "\n\ndata: " + `{"type":"response.output_item.done","item":{"id":"late","type":"message","role":"assistant","content":[{"type":"output_text","text":"must not join finished response"}]}}` + "\n\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	req, opts := codexTerminalRequest()
	result, err := NewCodexExecutor(&config.Config{}).Execute(context.Background(), codexTerminalAuth(t.Name(), server.URL), req, opts)
	if err != nil {
		t.Fatal(err)
	}
	if gjson.GetBytes(result.Payload, "output.#").Int() != 0 {
		t.Errorf("late item joined terminal response: %s", result.Payload)
	}
}

func TestCodexTerminalEarlyCancellationAndDeadline(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		t.Run(fmt.Sprint(deadline), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n"))
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
			defer cancel()
			p := &usageCapturePlugin{records: make(chan coreusage.Record, 32)}
			coreusage.RegisterPlugin(p)
			req, opts := codexTerminalRequest()
			stream, err := NewCodexExecutor(&config.Config{}).ExecuteStream(ctx, codexTerminalAuth(t.Name(), server.URL), req, opts)
			if err != nil {
				t.Fatal(err)
			}
			for chunk := range stream.Chunks {
				if len(chunk.Payload) > 0 && !deadline {
					cancel()
				}
			}
			records := codexTerminalRecords(t, p, t.Name())
			if deadline {
				if len(records) != 1 || !records[0].Failed {
					t.Errorf("early deadline records=%+v", records)
				}
			} else if len(records) != 0 {
				t.Errorf("client cancellation recorded account failure: %+v", records)
			}
		})
	}
}

func TestCodexTerminalLoopGuardStillWins(t *testing.T) {
	p := &usageCapturePlugin{records: make(chan coreusage.Record, 32)}
	coreusage.RegisterPlugin(p)
	ctx := context.Background()
	reporter := newUsageReporter(ctx, "codex", "gpt-5.4", "", codexTerminalAuth(t.Name(), "http://unused"), true)
	reporter.guardKind = "reply_loop"
	terminal := codexResponsesTerminal{}
	terminal.observe([]byte(codexTerminalJSON("completed", true)))
	terminal.publishSuccess(ctx, reporter)
	terminal.publishSuccess(ctx, reporter)
	records := codexTerminalRecords(t, p, t.Name())
	if len(records) != 1 || !records[0].Failed || records[0].GuardKind != "reply_loop" || records[0].Detail.TotalTokens != 5 {
		t.Errorf("loop guard record=%+v", records)
	}
}

// Scanner limits are local protocol/resource failures, not transport cleanup.
// Unlike unexpected EOF or cancellation, a valid terminal cannot hide them.
func TestCodexTerminalScannerLimitRemainsFailure(t *testing.T) {
	oversized := strings.Repeat("x", maxCodexSSELineBytes+1)
	for _, kind := range []string{"completed", "incomplete", "missing"} {
		t.Run(kind, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				if kind != "missing" {
					_, _ = fmt.Fprint(w, "data: "+codexTerminalJSON(kind, true)+"\n\n")
				}
				_, _ = fmt.Fprint(w, oversized)
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			p := &usageCapturePlugin{records: make(chan coreusage.Record, 32)}
			coreusage.RegisterPlugin(p)
			req, opts := codexTerminalRequest()
			stream, err := NewCodexExecutor(&config.Config{}).ExecuteStream(ctx, codexTerminalAuth(t.Name(), server.URL), req, opts)
			if err != nil {
				t.Fatal(err)
			}
			var streamErr error
			for chunk := range stream.Chunks {
				if chunk.Err != nil {
					streamErr = chunk.Err
				}
			}
			if !errors.Is(streamErr, bufio.ErrTooLong) {
				t.Errorf("error=%v want scanner limit", streamErr)
			}
			records := codexTerminalRecords(t, p, t.Name())
			if len(records) != 1 || !records[0].Failed {
				t.Fatalf("records=%+v", records)
			}
			wantTokens := int64(5)
			if kind == "missing" {
				wantTokens = 0
			}
			if records[0].Detail.TotalTokens != wantTokens {
				t.Errorf("detail=%+v", records[0].Detail)
			}
		})
	}
}

// Codex upstream may close a turn with response.done. The relay must forward it
// as response.completed; otherwise the client reports
// "stream disconnected before completion: stream closed before response.completed".
func TestCodexResponseDoneIsForwardedAsCompleted(t *testing.T) {
	done := codexTerminalJSON("done", true)
	body := "data: " + `{"type":"response.output_text.delta","delta":"hi"}` + "\n\n" +
		"data: " + done + "\n\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()

	p := &usageCapturePlugin{records: make(chan coreusage.Record, 32)}
	coreusage.RegisterPlugin(p)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, opts := codexTerminalRequest()
	stream, err := NewCodexExecutor(&config.Config{}).ExecuteStream(ctx, codexTerminalAuth(t.Name(), server.URL), req, opts)
	if err != nil {
		t.Fatal(err)
	}
	var forwarded strings.Builder
	var chunkErr error
	for chunk := range stream.Chunks {
		forwarded.Write(chunk.Payload)
		if chunk.Err != nil {
			chunkErr = chunk.Err
		}
	}
	if chunkErr != nil {
		t.Fatalf("a response.done turn must end without an error, got %v", chunkErr)
	}
	if !strings.Contains(forwarded.String(), `"response.completed"`) || strings.Contains(forwarded.String(), `"response.done"`) {
		t.Fatalf("client stream must carry response.completed instead of response.done: %s", forwarded.String())
	}
	records := codexTerminalRecords(t, p, t.Name())
	if len(records) != 1 || records[0].Failed || records[0].Detail.TotalTokens != 5 {
		t.Fatalf("records=%+v, want one successful record with 5 tokens", records)
	}
}

func TestNormalizeCodexResponseDone(t *testing.T) {
	for _, tc := range []struct {
		name, payload string
		wantChanged   bool
		wantType      string
		wantStatus    string
	}{
		{"done", `{"type":"response.done","response":{"status":"done","output":[],"usage":{}}}`, true, "response.completed", "completed"},
		{"completed_status", `{"type":"response.done","response":{"status":"completed","output":[],"usage":{}}}`, true, "response.completed", "completed"},
		{"missing_status", `{"type":"response.done","response":{"output":[]}}`, true, "response.completed", ""},
		{"null_status", `{"type":"response.done","response":{"status":null,"output":[]}}`, true, "response.completed", ""},
		{"incomplete", `{"type":"response.done","response":{"status":"incomplete","output":[]}}`, true, "response.incomplete", "incomplete"},
		{"failed", `{"type":"response.done","response":{"status":"failed","error":{"message":"boom"}}}`, true, "response.failed", "failed"},
		{"cancelled", `{"type":"response.done","response":{"status":"cancelled"}}`, true, "response.failed", "cancelled"},
		{"canceled", `{"type":"response.done","response":{"status":"canceled"}}`, true, "response.failed", "canceled"},
		{"in_progress", `{"type":"response.done","response":{"status":"in_progress"}}`, false, "response.done", "in_progress"},
		{"nonstring_status", `{"type":"response.done","response":{"status":123}}`, false, "response.done", "123"},
		{"completed", `{"type":"response.completed","response":{"status":"completed"}}`, false, "response.completed", "completed"},
		{"bare_done", `{"type":"response.done"}`, false, "response.done", ""},
		{"malformed", `{"type":"response.done"`, false, "", ""},
		{"not_object", `[{"type":"response.done","response":{}}]`, false, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, changed := normalizeCodexResponseDone([]byte(tc.payload))
			if changed != tc.wantChanged {
				t.Fatalf("changed=%t want=%t", changed, tc.wantChanged)
			}
			if tc.wantType != "" {
				if typ := gjson.GetBytes(got, "type").String(); typ != tc.wantType {
					t.Fatalf("type=%q want %q", typ, tc.wantType)
				}
			}
			if !changed && string(got) != tc.payload {
				t.Fatalf("an untouched payload must be returned as is: %s", got)
			}
			if tc.wantStatus != "" {
				if status := gjson.GetBytes(got, "response.status").String(); status != tc.wantStatus {
					t.Fatalf("response.status=%q want %q; body=%s", status, tc.wantStatus, got)
				}
			}
		})
	}
}

func TestNormalizeCodexResponseDoneLinesAlignsExplicitEventLine(t *testing.T) {
	lines := [][]byte{
		[]byte("event: response.done\r"),
		[]byte("id: terminal\r"),
		[]byte("data: {\"type\":\"response.done\",\"response\":{\"status\":\"failed\",\"error\":{\"message\":\"boom\"}}}\r"),
	}
	normalizeCodexResponseDoneLines(lines)
	if string(lines[0]) != "event: response.failed\r" {
		t.Fatalf("event line = %q, want event: response.failed\\r", lines[0])
	}
	if string(lines[1]) != "id: terminal\r" {
		t.Fatalf("id line changed: %q", lines[1])
	}
	if typ := gjson.GetBytes(bytes.TrimSuffix(bytes.TrimPrefix(lines[2], []byte("data: ")), []byte{'\r'}), "type").String(); typ != "response.failed" {
		t.Fatalf("data line type=%q, want response.failed", typ)
	}
	if !bytes.HasSuffix(lines[2], []byte{'\r'}) {
		t.Fatalf("CRLF suffix lost: %q", lines[2])
	}

	custom := [][]byte{
		[]byte("event: late"),
		[]byte(`data: {"type":"response.done","response":{"status":"completed"}}`),
	}
	normalizeCodexResponseDoneLines(custom)
	if string(custom[0]) != "event: late" {
		t.Fatalf("non-response.done event line changed: %q", custom[0])
	}
	if typ := gjson.GetBytes(bytes.TrimPrefix(custom[1], []byte("data: ")), "type").String(); typ != "response.completed" {
		t.Fatalf("custom event data type=%q, want response.completed", typ)
	}

	bare := [][]byte{
		[]byte("event: response.done"),
		[]byte(`data: {"type":"response.done"}`),
	}
	normalizeCodexResponseDoneLines(bare)
	if string(bare[0]) != "event: response.done" || string(bare[1]) != `data: {"type":"response.done"}` {
		t.Fatalf("bare response.done lines changed: %q %q", bare[0], bare[1])
	}
}

func TestCodexResponseDoneStreamAndNonStreamOutcomes(t *testing.T) {
	for _, mode := range []string{"stream", "nonstream"} {
		for _, tc := range []struct {
			name          string
			payload       string
			wantEventType string
			wantStatus    string
			wantErr       bool
			wantTokens    int64
		}{
			{
				name:          "done_status",
				payload:       `{"type":"response.done","response":{"id":"r1","status":"done","output":[],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}`,
				wantEventType: "response.completed",
				wantStatus:    "completed",
				wantTokens:    5,
			},
			{
				name:          "incomplete_status",
				payload:       `{"type":"response.done","response":{"id":"r2","status":"incomplete","output":[],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}`,
				wantEventType: "response.incomplete",
				wantStatus:    "incomplete",
				wantTokens:    5,
			},
			{
				name:          "failed_status",
				payload:       `{"type":"response.done","response":{"id":"r3","status":"failed","error":{"code":"server_error","message":"upstream failed"},"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}`,
				wantEventType: "response.failed",
				wantErr:       true,
			},
			{
				name:          "cancelled_status",
				payload:       `{"type":"response.done","response":{"id":"r4","status":"cancelled","usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}`,
				wantEventType: "response.failed",
				wantErr:       true,
			},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				wire := "event: response.done\ndata: " + tc.payload + "\n\n"
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = w.Write([]byte(wire))
				}))
				defer server.Close()

				p := &usageCapturePlugin{records: make(chan coreusage.Record, 32)}
				coreusage.RegisterPlugin(p)
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				req, opts := codexTerminalRequest()
				exec := NewCodexExecutor(&config.Config{})
				auth := codexTerminalAuth(t.Name(), server.URL)

				if mode == "stream" {
					stream, err := exec.ExecuteStream(ctx, auth, req, opts)
					if err != nil {
						t.Fatal(err)
					}
					var forwarded strings.Builder
					var chunkErr error
					for chunk := range stream.Chunks {
						forwarded.Write(chunk.Payload)
						if chunk.Err != nil {
							chunkErr = chunk.Err
						}
					}
					if (chunkErr != nil) != tc.wantErr {
						t.Fatalf("chunkErr=%v wantErr=%t", chunkErr, tc.wantErr)
					}
					out := forwarded.String()
					if !strings.Contains(out, "event: "+tc.wantEventType) || !strings.Contains(out, `"type":"`+tc.wantEventType+`"`) {
						t.Fatalf("forwarded stream missing %s: %s", tc.wantEventType, out)
					}
					if strings.Contains(out, "response.done") {
						t.Fatalf("forwarded stream leaked response.done: %s", out)
					}
					if tc.wantStatus != "" && !strings.Contains(out, `"status":"`+tc.wantStatus+`"`) {
						t.Fatalf("forwarded stream missing status %q: %s", tc.wantStatus, out)
					}
				} else {
					res, err := exec.Execute(ctx, auth, req, opts)
					if (err != nil) != tc.wantErr {
						t.Fatalf("Execute err=%v wantErr=%t payload=%s", err, tc.wantErr, res.Payload)
					}
					if !tc.wantErr {
						if got := gjson.GetBytes(res.Payload, "status").String(); got != tc.wantStatus {
							t.Fatalf("response status=%q want %q; payload=%s", got, tc.wantStatus, res.Payload)
						}
					}
				}

				records := codexTerminalRecords(t, p, t.Name())
				if len(records) != 1 {
					t.Fatalf("records=%d want 1; records=%+v", len(records), records)
				}
				if records[0].Failed != tc.wantErr {
					t.Fatalf("record.Failed=%t want %t; record=%+v", records[0].Failed, tc.wantErr, records[0])
				}
				if tc.wantTokens > 0 && records[0].Detail.TotalTokens != tc.wantTokens {
					t.Fatalf("record.Detail.TotalTokens=%d want %d; record=%+v", records[0].Detail.TotalTokens, tc.wantTokens, records[0])
				}
			})
		}
	}
}

func TestNormalizeCodexResponseDoneLinesFragmentedData(t *testing.T) {
	lines := [][]byte{
		[]byte("event: response.done\r"),
		[]byte("id: frag\r"),
		[]byte("data: {\"type\":\"response.done\",\r"),
		[]byte("data: \"response\":{\"status\":\"done\",\"output\":[]}}\r"),
	}
	got := normalizeCodexResponseDoneLines(lines)
	if len(got) != 3 {
		t.Fatalf("len(got)=%d want 3; lines=%q", len(got), got)
	}
	if string(got[0]) != "event: response.completed\r" || string(got[1]) != "id: frag\r" {
		t.Fatalf("metadata lines=%q", got[:2])
	}
	if !bytes.HasSuffix(got[2], []byte{'\r'}) {
		t.Fatalf("CRLF suffix lost: %q", got[2])
	}
	body := bytes.TrimSuffix(bytes.TrimPrefix(got[2], []byte("data: ")), []byte{'\r'})
	if gjson.GetBytes(body, "type").String() != "response.completed" || gjson.GetBytes(body, "response.status").String() != "completed" {
		t.Fatalf("normalized data=%q", body)
	}

	malformed := [][]byte{
		[]byte("event: response.done"),
		[]byte("data: {}"),
		[]byte(`data: {"type":"response.done","response":{"status":"done"}}`),
	}
	gotMalformed := normalizeCodexResponseDoneLines(malformed)
	if len(gotMalformed) != 3 || string(gotMalformed[0]) != "event: response.done" || string(gotMalformed[1]) != "data: {}" {
		t.Fatalf("malformed multi-data must stay untouched: %q", gotMalformed)
	}
}

func TestCodexResponseDoneFragmentedDataOnNonResponsesClient(t *testing.T) {
	for _, tc := range []struct {
		name       string
		wire       string
		wantErr    bool
		wantTokens int64
	}{
		{
			name:       "done_status",
			wire:       "event: response.done\ndata: {\"type\":\"response.done\",\ndata: \"response\":{\"id\":\"r1\",\"status\":\"done\",\"output\":[],\"usage\":{\"input_tokens\":3,\"output_tokens\":2,\"total_tokens\":5}}}\n\n",
			wantErr:    false,
			wantTokens: 5,
		},
		{
			name:    "failed_status",
			wire:    "event: response.done\ndata: {\"type\":\"response.done\",\ndata: \"response\":{\"id\":\"r2\",\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"upstream boom\"}}}\n\n",
			wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(tc.wire))
			}))
			defer server.Close()

			p := &usageCapturePlugin{records: make(chan coreusage.Record, 32)}
			coreusage.RegisterPlugin(p)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()

			req := cliproxyexecutor.Request{
				Model:   "gpt-5.4",
				Payload: []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hi"}],"stream":true}`),
				Format:  sdktranslator.FormatOpenAI,
			}
			opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}
			stream, err := NewCodexExecutor(&config.Config{}).ExecuteStream(ctx, codexTerminalAuth(t.Name(), server.URL), req, opts)
			if err != nil {
				t.Fatal(err)
			}
			var chunkErr error
			var forwarded strings.Builder
			for chunk := range stream.Chunks {
				forwarded.Write(chunk.Payload)
				if chunk.Err != nil {
					chunkErr = chunk.Err
				}
			}
			if (chunkErr != nil) != tc.wantErr {
				t.Fatalf("chunkErr=%v wantErr=%t forwarded=%q", chunkErr, tc.wantErr, forwarded.String())
			}
			if tc.wantErr && strings.Contains(chunkErr.Error(), "response_stream_incomplete") {
				t.Fatalf("failed response.done misclassified as incomplete stream: %v", chunkErr)
			}
			if tc.wantErr && !strings.Contains(chunkErr.Error(), "upstream boom") {
				t.Fatalf("failed response.done lost upstream error message: %v", chunkErr)
			}
			records := codexTerminalRecords(t, p, t.Name())
			if len(records) != 1 || records[0].Failed != tc.wantErr {
				t.Fatalf("records=%+v want one record with Failed=%t", records, tc.wantErr)
			}
			if tc.wantTokens > 0 && records[0].Detail.TotalTokens != tc.wantTokens {
				t.Fatalf("record.Detail.TotalTokens=%d want %d", records[0].Detail.TotalTokens, tc.wantTokens)
			}
		})
	}
}
