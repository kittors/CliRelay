package openai

import (
	"bytes"
	"io"
)

// writeResponsesSSEChunk frames translated event/data pairs and data-only chunks
// immediately, while leaving metadata-only chunks attached to the next data.
// Metadata-only chunks must not dispatch before their data arrives (see #1176).
// Codex Responses passthrough assembles full upstream frames in its executor;
// other built-in translators provide complete event/data or data-only chunks.
// Custom executors must likewise supply complete data-bearing frames; arbitrary
// metadata split across handler keepalives is not guaranteed to stay attached.
// Existing delimiters are preserved, including chunks containing several events.
func writeResponsesSSEChunk(w io.Writer, chunk []byte) {
	if len(chunk) == 0 {
		return
	}
	_, _ = w.Write(chunk)

	// Only an unfinished event containing a nonempty data payload needs a
	// blank-line terminator. Empty data lines can precede another data line,
	// including when Codex forwards those lines as separate chunks.
	// SSE accepts LF, CRLF and CR line endings. A blank line ends the current
	// event, so data in an earlier, already-framed event must not terminate a
	// trailing metadata-only event in the same chunk.
	hasPayload := false
	for start := 0; start < len(chunk); {
		end := start
		for end < len(chunk) && chunk[end] != '\n' && chunk[end] != '\r' {
			end++
		}
		line := chunk[start:end]
		if len(line) == 0 {
			hasPayload = false
		} else if field, value, _ := bytes.Cut(line, []byte(":")); bytes.Equal(field, []byte("data")) && len(bytes.TrimSpace(value)) > 0 {
			hasPayload = true
		}
		if end == len(chunk) {
			break
		}
		start = end + 1
		if chunk[end] == '\r' && start < len(chunk) && chunk[start] == '\n' {
			start++
		}
	}
	last := chunk[len(chunk)-1]
	if last != '\n' && last != '\r' {
		_, _ = w.Write([]byte("\n"))
	}
	if hasPayload {
		// An LF immediately after CR forms one CRLF line ending, not a blank
		// line. Supply another LF so a CR-terminated data line dispatches too.
		if last == '\r' {
			_, _ = w.Write([]byte("\n"))
		}
		_, _ = w.Write([]byte("\n"))
	}
}

type responsesSSEFrame struct {
	raw     []byte
	payload []byte
}

// splitResponsesSSEFrames partitions chunk along SSE blank-line delimiters
// while retaining each frame's original bytes (line endings and delimiters)
// alongside its joined data payload. Metadata-only chunks without a blank line
// stay as a single frame with an empty payload.
func splitResponsesSSEFrames(chunk []byte) []responsesSSEFrame {
	if len(chunk) == 0 {
		return nil
	}
	var frames []responsesSSEFrame
	var dataBuf bytes.Buffer
	frameStart := 0
	flush := func(end int) {
		var payload []byte
		if dataBuf.Len() > 0 {
			payload = bytes.TrimSpace(bytes.Clone(dataBuf.Bytes()))
			dataBuf.Reset()
		}
		frames = append(frames, responsesSSEFrame{
			raw:     chunk[frameStart:end],
			payload: payload,
		})
		frameStart = end
	}
	for start := 0; start < len(chunk); {
		end := start
		for end < len(chunk) && chunk[end] != '\n' && chunk[end] != '\r' {
			end++
		}
		line := chunk[start:end]
		next := end
		if next < len(chunk) {
			next++
			if chunk[end] == '\r' && next < len(chunk) && chunk[next] == '\n' {
				next++
			}
		}
		if len(line) == 0 {
			flush(next)
		} else if field, value, ok := bytes.Cut(line, []byte(":")); ok && bytes.Equal(field, []byte("data")) {
			if len(value) > 0 && value[0] == ' ' {
				value = value[1:]
			}
			if dataBuf.Len() > 0 {
				dataBuf.WriteByte('\n')
			}
			dataBuf.Write(value)
		}
		start = next
	}
	if frameStart < len(chunk) {
		flush(len(chunk))
	}
	return frames
}
