package common

import (
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
)

// InputAudio is the recording an input_audio content part carries. OpenAI
// clients write the part in two shapes:
//
//   - Chat Completions and the OpenAI SDKs:
//     {"type":"input_audio","input_audio":{"data":"<base64>","format":"wav"}}
//   - Codex, whose backend reads only this one (codex-rs protocol,
//     AudioReference): {"type":"input_audio","audio_url":"data:audio/wav;base64,…"},
//     or a "file_id" for a recording uploaded beforehand.
type InputAudio struct {
	Data     string // base64 payload, without the data: prefix
	Format   string // OpenAI format token of Data (wav, mp3, …) as declared, or read from its MIME type
	MimeType string // MIME type Data was declared with, if any
	URL      string // an audio_url that is not a base64 data: URL
	FileID   string
}

// ParseInputAudio reads an input_audio part in either shape.
func ParseInputAudio(part gjson.Result) InputAudio {
	if raw := strings.TrimSpace(part.Get("audio_url").String()); raw != "" {
		if mime, data, ok := ParseDataURL(raw); ok {
			return InlineAudio(mime, data)
		}
		return InputAudio{URL: raw}
	}
	audio := part.Get("input_audio")
	if data := strings.TrimSpace(audio.Get("data").String()); data != "" {
		format := strings.TrimSpace(audio.Get("format").String())
		// Some tools put a whole data: URL where the bare base64 goes.
		if mime, payload, ok := ParseDataURL(data); ok {
			if fromMime := audioFormatFromMime(mime); fromMime != "" {
				format = fromMime
			}
			return InputAudio{Data: payload, Format: format, MimeType: mime}
		}
		return InputAudio{Data: data, Format: format}
	}
	return InputAudio{FileID: strings.TrimSpace(part.Get("file_id").String())}
}

// InlineAudio is a recording given as a MIME type and its base64 payload, as
// Gemini's inlineData does.
func InlineAudio(mimeType, data string) InputAudio {
	return InputAudio{Data: data, Format: audioFormatFromMime(mimeType), MimeType: mimeType}
}

// GeminiInline returns the MIME type and payload of the inlineData part that
// carries the recording, or ok=false when it has no inline data of a known
// format.
func (a InputAudio) GeminiInline() (mimeType, data string, ok bool) {
	mimeType, ok = AudioMimeFromFormat(a.Format)
	if !ok || a.Data == "" {
		return "", "", false
	}
	return mimeType, a.Data, true
}

// CodexAudioURLPrefix returns what goes in front of Data to make Codex's
// audio_url, or ok=false when the recording has no inline data of a known
// format. The prefix is separate so that a caller can write a recording of tens
// of megabytes without joining the two first.
func (a InputAudio) CodexAudioURLPrefix() (string, bool) {
	mimeType, ok := AudioMimeFromFormat(a.Format)
	if !ok || a.Data == "" {
		return "", false
	}
	// Gemini's name for MP3 is not the registered one, which Codex sends.
	if mimeType == "audio/mp3" {
		mimeType = "audio/mpeg"
	}
	return "data:" + mimeType + ";base64,", true
}

// CodexInputAudioPart returns the recording as Codex's input_audio part, or
// ok=false when it has none Codex's backend could read.
func (a InputAudio) CodexInputAudioPart() (string, bool) {
	name, value := "audio_url", a.URL
	switch prefix, ok := a.CodexAudioURLPrefix(); {
	case ok:
		value = prefix + a.Data
	case a.Data != "":
		return "", false
	case a.URL == "":
		name, value = "file_id", a.FileID
	}
	if value == "" {
		return "", false
	}
	return `{"type":"input_audio","` + name + `":` + stringJSON(value) + `}`, true
}

// audioFormatFromMime is the reverse of AudioMimeFromFormat, for the names
// clients give the same types. It returns "" for a type that is not audio the
// gateway knows.
func audioFormatFromMime(mimeType string) string {
	base := strings.ToLower(strings.TrimSpace(strings.SplitN(mimeType, ";", 2)[0]))
	if format, ok := OpenAIAudioFormatFromMime(base); ok {
		return format
	}
	switch base {
	case "audio/vnd.wave":
		return "wav"
	case "audio/mp4", "audio/m4a", "audio/x-m4a":
		return "m4a"
	case "audio/webm":
		return "webm"
	case "audio/ogg", "audio/opus":
		return "ogg"
	case "audio/flac", "audio/x-flac":
		return "flac"
	case "audio/aac":
		return "aac"
	case "audio/aiff", "audio/x-aiff":
		return "aiff"
	case "audio/pcm", "audio/l16":
		return "pcm"
	}
	return ""
}

// inputAudioProblem names what keeps part, an input_audio part, from being sent
// to dst, or returns "" when it can be. target is the upstream's own name:
// Grok's API reads the Codex format but takes no audio.
func inputAudioProblem(part gjson.Result, dst, target string) string {
	audio := ParseInputAudio(part)
	switch {
	case dst == "claude" || !targetTakesAudio(target):
		return `"input_audio"`
	case audio.URL != "" && dst != "codex":
		return `"input_audio" (audio_url is not a base64 data URL)`
	case audio.FileID != "" && dst != "codex":
		return `"input_audio" (file_id)`
	case audio.URL != "" || audio.FileID != "":
		return ""
	case audio.Data == "":
		return `"input_audio" (empty data)`
	}
	if dst == "openai" && audio.Format != "" {
		// Chat Completions carries the format as the client named it; which ones
		// a compatible upstream reads is for it to say.
		return ""
	}
	if _, ok := AudioMimeFromFormat(audio.Format); !ok {
		declared := audio.Format
		if declared == "" {
			declared = audio.MimeType
		}
		return fmt.Sprintf(`"input_audio" (unsupported format %q)`, declared)
	}
	return ""
}

// AttachmentTargetXAI names Grok's API as the target of
// ValidateRequestAttachments. It is sent the Codex format, minus audio.
const AttachmentTargetXAI = "xai"

func targetTakesAudio(target string) bool {
	return !strings.EqualFold(strings.TrimSpace(target), AttachmentTargetXAI)
}
