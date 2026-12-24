package executor

import (
	"bytes"
	"context"
	"net/http"
	"strings"

	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	coreusage "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/usage"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const maxCodexSSELineBytes = 50 << 20

// Both completed and incomplete are normal upstream replies. Keep status
// optional for existing compatible providers, but never accept a bare event
// name or malformed JSON as proof that an attempt finished.
// normalizeCodexResponseDone maps an upstream response.done event onto the
// terminal event Responses clients recognize: response.completed for completed,
// done, or omitted status; response.incomplete for incomplete; and
// response.failed for failed or cancelled statuses.
func normalizeCodexResponseDone(payload []byte) ([]byte, bool) {
	if !gjson.ValidBytes(payload) {
		return payload, false
	}
	root := gjson.ParseBytes(payload)
	if !root.IsObject() || root.Get("type").Type != gjson.String || root.Get("type").String() != "response.done" || !root.Get("response").IsObject() {
		return payload, false
	}
	statusRes := root.Get("response.status")
	if statusRes.Exists() && statusRes.Type != gjson.String && statusRes.Type != gjson.Null {
		return payload, false
	}
	status := ""
	if statusRes.Type == gjson.String {
		status = strings.TrimSpace(strings.ToLower(statusRes.String()))
	}
	var targetType string
	rewriteStatusCompleted := false
	switch status {
	case "", "completed":
		targetType = "response.completed"
	case "done":
		targetType = "response.completed"
		rewriteStatusCompleted = true
	case "incomplete":
		targetType = "response.incomplete"
	case "failed", "cancelled", "canceled":
		targetType = "response.failed"
	default:
		return payload, false
	}
	normalized, err := sjson.SetBytes(payload, "type", targetType)
	if err != nil {
		return payload, false
	}
	// The payload's own status follows the event name so a non-streaming
	// translation does not hand the client status "done".
	if rewriteStatusCompleted {
		if updated, errStatus := sjson.SetRawBytes(normalized, "response.status", []byte(`"completed"`)); errStatus == nil {
			normalized = updated
		}
	}
	return normalized, true
}

func newCodexResponsesIncompleteError() *cliproxyauth.Error {
	return &cliproxyauth.Error{
		Code:       "response_stream_incomplete",
		Message:    "upstream responses stream closed before response.completed",
		Retryable:  true,
		HTTPStatus: http.StatusBadGateway,
	}
}

func validCodexResponsesTerminal(payload []byte) bool {
	if !gjson.ValidBytes(payload) {
		return false
	}
	root := gjson.ParseBytes(payload)
	return root.IsObject() && root.Get("type").Type == gjson.String && codexResponseFinished(root.Get("type").String()) && root.Get("response").IsObject()
}

// Do not publish success while the stream can still report a provider error.
// A transport close after a valid terminal is cleanup, but an explicit error
// must win even if that terminal carried usage and the consumer then cancelled.
type codexResponsesTerminal struct {
	seen      bool
	usageSeen bool
	usage     coreusage.Detail
}

func (t *codexResponsesTerminal) observe(payload []byte) {
	if !validCodexResponsesTerminal(payload) {
		return
	}
	t.seen = true
	if detail, ok := parseCodexUsage(payload); ok && !t.usageSeen {
		t.usage = detail
		// Match usageReporter's first nonzero publication semantics: a duplicate
		// terminal must not erase (or replace) tokens already reported upstream.
		t.usageSeen = detail.InputTokens != 0 || detail.OutputTokens != 0 || detail.ReasoningTokens != 0 || detail.CachedTokens != 0 || detail.TotalTokens != 0
	}
}
func (t *codexResponsesTerminal) publishSuccess(ctx context.Context, reporter *usageReporter) {
	reporter.publish(ctx, t.usage)
	reporter.ensurePublished(ctx)
}
func (t *codexResponsesTerminal) publishFailure(ctx context.Context, reporter *usageReporter) {
	reporter.publishWithOutcome(ctx, t.usage, true)
}

func formatCodexSSEFieldLine(field string, value []byte, hasCR bool) []byte {
	out := make([]byte, 0, len(field)+2+len(value)+1)
	out = append(out, field...)
	out = append(out, ':', ' ')
	out = append(out, value...)
	if hasCR {
		out = append(out, '\r')
	}
	return out
}

// normalizeCodexResponseDoneLines rewrites the response.done data frames of one
// emitted SSE event in place and aligns an explicit "event: response.done" line
// with the rewritten type so clients dispatching on either field recognize it.
func normalizeCodexResponseDoneLines(eventLines [][]byte) [][]byte {
	singleIdx := -1
	singleHasCR := false
	nonEmptyCount := 0
	dataCount := 0
	for i, eventLine := range eventLines {
		hasCR := bytes.HasSuffix(eventLine, []byte{'\r'})
		line := bytes.TrimSuffix(eventLine, []byte{'\r'})
		field, value := codexSSEField(line)
		if !bytes.Equal(field, []byte("data")) {
			continue
		}
		dataCount++
		if len(bytes.TrimSpace(value)) > 0 {
			nonEmptyCount++
			singleIdx = i
			singleHasCR = hasCR
		}
	}
	if nonEmptyCount == 0 {
		return eventLines
	}
	rewrittenType := ""
	if nonEmptyCount == 1 {
		line := bytes.TrimSuffix(eventLines[singleIdx], []byte{'\r'})
		_, value := codexSSEField(line)
		if normalized, ok := normalizeCodexResponseDone(value); ok {
			rewrittenType = gjson.GetBytes(normalized, "type").String()
			eventLines[singleIdx] = formatCodexSSEFieldLine("data", normalized, singleHasCR)
		}
	} else {
		// Join all data lines when multiple non-empty data fields exist so fragmented
		// response.done JSON is rewritten while malformed multi-JSON stays untouched.
		dataParts := make([][]byte, 0, dataCount)
		dataHasCR := false
		for _, eventLine := range eventLines {
			hasCR := bytes.HasSuffix(eventLine, []byte{'\r'})
			line := bytes.TrimSuffix(eventLine, []byte{'\r'})
			field, value := codexSSEField(line)
			if !bytes.Equal(field, []byte("data")) {
				continue
			}
			dataParts = append(dataParts, value)
			dataHasCR = dataHasCR || hasCR
		}
		if normalized, ok := normalizeCodexResponseDone(bytes.Join(dataParts, []byte{'\n'})); ok {
			rewrittenType = gjson.GetBytes(normalized, "type").String()
			eventLines = replaceCodexSSEData(eventLines, formatCodexSSEFieldLine("data", normalized, dataHasCR))
		}
	}
	if rewrittenType == "" {
		return eventLines
	}
	for i, eventLine := range eventLines {
		hasCR := bytes.HasSuffix(eventLine, []byte{'\r'})
		line := bytes.TrimSuffix(eventLine, []byte{'\r'})
		field, value := codexSSEField(line)
		if !bytes.Equal(field, []byte("event")) || !bytes.Equal(bytes.TrimSpace(value), []byte("response.done")) {
			continue
		}
		eventLines[i] = formatCodexSSEFieldLine("event", []byte(rewrittenType), hasCR)
	}
	return eventLines
}

// codexResponsesSSEPayloads inspects complete JSON emitted by the stream framer
// without changing its wire lines. Ordinary single-line JSON remains immediate;
// fragmented data fields are joined at their blank delimiter or clean EOF.
func codexResponsesSSEPayloads(lines [][]byte) [][]byte {
	var payloads [][]byte
	var data [][]byte
	flush := func() {
		if len(data) > 0 {
			payloads = append(payloads, bytes.Join(data, []byte{'\n'}))
			data = nil
		}
	}
	for _, line := range lines {
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if len(line) == 0 {
			flush()
			continue
		}
		field, value := codexSSEField(line)
		if !bytes.Equal(field, []byte("data")) {
			continue
		}
		data = append(data, value)
		if len(data) == 1 && gjson.ValidBytes(value) {
			flush()
		}
	}
	flush()
	return payloads
}
