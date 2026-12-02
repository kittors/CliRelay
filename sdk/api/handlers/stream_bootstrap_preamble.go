package handlers

import (
	"bytes"
	"context"

	coreexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	"github.com/tidwall/gjson"
)

// maxResponsesBootstrapPreambleChunks bounds how many zero-content leading
// Responses events (rate_limits, metadata, response.created,
// response.in_progress) can be buffered before flushing downstream.
const maxResponsesBootstrapPreambleChunks = 32

// responsesBootstrapBuffer holds zero-content Responses preamble events until
// substantive output arrives, so pre-output failures (such as
// server_is_overloaded or upstream websocket close 1006/1012/1000 right after
// response.created) still qualify for bootstrap failover and websocket pin
// release instead of marking the stream committed prematurely.
type responsesBootstrapBuffer struct {
	enabled         bool
	preambles       [][]byte
	pendingTerminal [][]byte
}

func newResponsesBootstrapBuffer(handlerType string) responsesBootstrapBuffer {
	return responsesBootstrapBuffer{enabled: handlerType == "openai-response"}
}

func (b *responsesBootstrapBuffer) reset() {
	b.preambles = nil
	b.pendingTerminal = nil
}

func (b *responsesBootstrapBuffer) flushAll(ctx context.Context, dataChan chan<- []byte) bool {
	if len(b.preambles) > 0 {
		items := b.preambles
		b.preambles = nil
		for _, item := range items {
			if !sendStreamData(ctx, dataChan, item) {
				return false
			}
		}
	}
	if len(b.pendingTerminal) > 0 {
		items := b.pendingTerminal
		b.pendingTerminal = nil
		for _, item := range items {
			if !sendStreamData(ctx, dataChan, item) {
				return false
			}
		}
	}
	return true
}

func (b *responsesBootstrapBuffer) flushPreambles(ctx context.Context, dataChan chan<- []byte) bool {
	if len(b.preambles) == 0 {
		return true
	}
	items := b.preambles
	b.preambles = nil
	for _, item := range items {
		if !sendStreamData(ctx, dataChan, item) {
			return false
		}
	}
	return true
}

type responsesChunkKind int

const (
	responsesChunkSubstantive responsesChunkKind = iota
	responsesChunkPreamble
	responsesChunkTerminalError
)

// classifyResponsesBootstrapChunk inspects the SSE JSON event types carried by
// one chunk from an openai-response stream.
func classifyResponsesBootstrapChunk(chunk []byte) responsesChunkKind {
	hasEvent := false
	allPreamble := true
	hasTerminalErr := false

	for _, rawLine := range bytes.Split(chunk, []byte("\n")) {
		line := bytes.TrimSpace(rawLine)
		if len(line) == 0 || bytes.HasPrefix(line, []byte(":")) || bytes.HasPrefix(line, []byte("event:")) {
			continue
		}
		if bytes.HasPrefix(line, []byte("data:")) {
			line = bytes.TrimSpace(line[len("data:"):])
		}
		if len(line) == 0 || bytes.Equal(line, []byte("[DONE]")) {
			continue
		}
		if !gjson.ValidBytes(line) {
			return responsesChunkSubstantive
		}
		eventType := gjson.GetBytes(line, "type").String()
		if eventType == "" {
			return responsesChunkSubstantive
		}
		hasEvent = true
		switch eventType {
		case "codex.rate_limits", "codex.response.metadata", "response.created", "response.in_progress":
			continue
		case "error", "response.failed":
			allPreamble = false
			hasTerminalErr = true
		default:
			return responsesChunkSubstantive
		}
	}
	if hasTerminalErr {
		return responsesChunkTerminalError
	}
	if hasEvent && allPreamble {
		return responsesChunkPreamble
	}
	return responsesChunkSubstantive
}

// shouldPreserveTerminalFramesOnFinalError reports whether buffered upstream
// error frames should be forwarded before the terminal StreamErrorMessage when
// retries are exhausted or ineligible.
//
// For non-retryable client errors (e.g. 400 safety refusals), preserving the
// upstream error frame keeps structured details intact. For retryable failures
// on a downstream WebSocket, omitting the buffered frame leaves wrote=false so
// the WebSocket handler's pin-release retry can still place the turn afresh.
func shouldPreserveTerminalFramesOnFinalError(ctx context.Context, streamErr error) bool {
	if coreexecutor.DownstreamWebsocket(ctx) && bootstrapEligibleStreamErr(streamErr) {
		return false
	}
	return true
}
