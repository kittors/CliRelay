package handlers

import (
	"bytes"
	"context"

	coreexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	"github.com/tidwall/gjson"
)

// maxResponsesBootstrapPreambleChunks bounds how many zero-content leading
// stream events (Responses rate_limits/metadata/created/in_progress/queued or
// OpenAI Chat role-only chunks) can be buffered before flushing downstream.
const maxResponsesBootstrapPreambleChunks = 32

// responsesBootstrapBuffer holds zero-content preamble events until substantive
// output arrives, so pre-output failures (such as server_is_overloaded or
// upstream websocket close 1001/1006/1012/1000 right after response.created /
// response.metadata) still qualify for bootstrap failover and websocket pin
// release instead of marking the stream committed prematurely.
type responsesBootstrapBuffer struct {
	enabled         bool
	handlerType     string
	preambles       [][]byte
	pendingTerminal [][]byte
}

func newResponsesBootstrapBuffer(handlerType string) responsesBootstrapBuffer {
	enabled := handlerType == "openai-response" || handlerType == "openai"
	return responsesBootstrapBuffer{enabled: enabled, handlerType: handlerType}
}

func (b *responsesBootstrapBuffer) classify(chunk []byte) responsesChunkKind {
	switch b.handlerType {
	case "openai-response":
		return classifyResponsesBootstrapChunk(chunk)
	case "openai":
		return classifyOpenAIChatBootstrapChunk(chunk)
	default:
		return responsesChunkSubstantive
	}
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
		case "codex.rate_limits", "codex.response.metadata",
			"response.created", "response.in_progress", "response.queued", "response.metadata":
			// ChatGPT Codex emits codex.rate_limits -> codex.response.metadata ->
			// response.created -> response.in_progress -> response.metadata before
			// either real generation or a pre-output server_is_overloaded / WS close.
			continue
		case "response.output_item.added", "response.content_part.added", "response.reasoning_summary_part.added":
			// Reasoning models also emit zero-content structural placeholders
			// (e.g. an empty reasoning item or empty text part) before producing
			// any visible delta; buffering them preserves bootstrap failover on
			// pre-output upstream websocket closes without delaying real tokens.
			if isResponsesEmptyPlaceholderEvent(eventType, line) {
				continue
			}
			return responsesChunkSubstantive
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

func isResponsesEmptyPlaceholderEvent(eventType string, line []byte) bool {
	switch eventType {
	case "response.output_item.added":
		item := gjson.GetBytes(line, "item")
		if !item.IsObject() {
			return false
		}
		switch item.Get("type").String() {
		case "reasoning":
			return isEmptyJSONField(item.Get("summary")) &&
				isEmptyJSONField(item.Get("content")) &&
				isEmptyJSONString(item.Get("encrypted_content")) &&
				isEmptyJSONString(item.Get("text"))
		case "message":
			return isEmptyJSONField(item.Get("content")) &&
				isEmptyJSONString(item.Get("text"))
		default:
			return false
		}
	case "response.content_part.added":
		part := gjson.GetBytes(line, "part")
		if !part.IsObject() {
			return false
		}
		switch part.Get("type").String() {
		case "", "output_text", "refusal":
		default:
			return false
		}
		return isEmptyJSONString(part.Get("text")) &&
			isEmptyJSONString(part.Get("refusal")) &&
			isEmptyJSONField(part.Get("audio")) &&
			isEmptyJSONField(part.Get("image_url"))
	case "response.reasoning_summary_part.added":
		part := gjson.GetBytes(line, "part")
		if !part.IsObject() {
			return false
		}
		return isEmptyJSONString(part.Get("text"))
	default:
		return false
	}
}

func isEmptyJSONField(v gjson.Result) bool {
	if !v.Exists() || v.Type == gjson.Null {
		return true
	}
	if v.IsArray() {
		return len(v.Array()) == 0
	}
	if v.Type == gjson.String {
		return v.String() == ""
	}
	return false
}

func isEmptyJSONString(v gjson.Result) bool {
	return !v.Exists() || v.Type == gjson.Null || (v.Type == gjson.String && v.String() == "")
}

// classifyOpenAIChatBootstrapChunk inspects an OpenAI Chat Completions stream
// chunk (bare JSON or SSE data line). Translators such as Codex->OpenAI emit a
// zero-content role announcement (delta: {"role":"assistant"}) on
// response.created before any text, reasoning, or tool call arrives; buffering
// that empty role frame keeps bootstrap failover intact on pre-output errors.
func classifyOpenAIChatBootstrapChunk(chunk []byte) responsesChunkKind {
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
		root := gjson.ParseBytes(line)
		if !root.IsObject() {
			return responsesChunkSubstantive
		}
		if errField := root.Get("error"); errField.Exists() && errField.Type != gjson.Null {
			hasEvent = true
			allPreamble = false
			hasTerminalErr = true
			continue
		}
		if usage := root.Get("usage"); usage.Exists() && usage.Type != gjson.Null {
			return responsesChunkSubstantive
		}
		choices := root.Get("choices")
		if !choices.IsArray() {
			return responsesChunkSubstantive
		}
		choiceItems := choices.Array()
		if len(choiceItems) == 0 {
			return responsesChunkSubstantive
		}
		hasEvent = true
		for _, choice := range choiceItems {
			if !isOpenAIChatPreambleChoice(choice) {
				return responsesChunkSubstantive
			}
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

func isOpenAIChatPreambleChoice(choice gjson.Result) bool {
	if !choice.IsObject() {
		return false
	}
	if finish := choice.Get("finish_reason"); finish.Exists() && finish.Type != gjson.Null && finish.String() != "" {
		return false
	}
	delta := choice.Get("delta")
	if !delta.Exists() || !delta.IsObject() {
		return false
	}
	preamble := true
	delta.ForEach(func(k, v gjson.Result) bool {
		switch k.String() {
		case "role":
			return true
		case "content", "reasoning_content", "reasoning", "refusal":
			if v.Type == gjson.Null || (v.Type == gjson.String && v.String() == "") {
				return true
			}
			preamble = false
			return false
		case "tool_calls", "images":
			if v.Type == gjson.Null || (v.IsArray() && len(v.Array()) == 0) {
				return true
			}
			preamble = false
			return false
		case "function_call", "audio":
			if v.Type == gjson.Null {
				return true
			}
			preamble = false
			return false
		default:
			if v.Type != gjson.Null {
				preamble = false
				return false
			}
			return true
		}
	})
	return preamble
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
