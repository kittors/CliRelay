package common

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/misc"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/jsonview"
	"github.com/tidwall/gjson"
)

// ParseDataURL parses a base64 data URL ("data:<mime>[;params];base64,<data>").
// It returns ok=true only when the URL uses base64 encoding and carries non-empty data.
func ParseDataURL(raw string) (mimeType, data string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if !hasURLScheme(trimmed, "data:") {
		return "", "", false
	}
	header, payload, found := strings.Cut(trimmed[5:], ",")
	if !found {
		return "", "", false
	}
	payload = strings.TrimSpace(payload)
	if payload == "" {
		return "", "", false
	}
	segments := strings.Split(header, ";")
	hasBase64 := false
	for _, seg := range segments[1:] {
		if strings.EqualFold(strings.TrimSpace(seg), "base64") {
			hasBase64 = true
			break
		}
	}
	if !hasBase64 {
		return "", "", false
	}
	mime := strings.ToLower(strings.TrimSpace(segments[0]))
	return mime, payload, true
}

// ResolveFileData extracts a MIME type and raw base64 payload from an OpenAI
// file/input_file part. A data: URL prefix takes precedence over filename
// extension lookup; the returned base64Data never keeps the data: prefix.
func ResolveFileData(fileData, filename string) (mimeType, base64Data string, ok bool) {
	trimmed := strings.TrimSpace(fileData)
	if trimmed == "" {
		return "", "", false
	}
	if hasURLScheme(trimmed, "data:") {
		mime, data, parsed := ParseDataURL(trimmed)
		if !parsed {
			return "", "", false
		}
		if mime == "" {
			mime = mimeFromFilename(filename)
		}
		if mime == "" {
			return "", "", false
		}
		return mime, data, true
	}
	mime := mimeFromFilename(filename)
	if mime == "" {
		return "", "", false
	}
	return mime, trimmed, true
}

func mimeFromFilename(filename string) string {
	base := filename
	if idx := strings.LastIndexAny(base, `/\`); idx >= 0 {
		base = base[idx+1:]
	}
	dot := strings.LastIndex(base, ".")
	if dot < 0 || dot == len(base)-1 {
		return ""
	}
	ext := strings.ToLower(strings.TrimSpace(base[dot+1:]))
	if ext == "" {
		return ""
	}
	return misc.MimeTypes[ext]
}

// AudioMimeFromFormat maps an OpenAI input_audio format token to a MIME type.
func AudioMimeFromFormat(format string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "wav":
		return "audio/wav", true
	case "mp3", "mpeg":
		return "audio/mp3", true
	case "flac":
		return "audio/flac", true
	case "ogg", "opus":
		return "audio/ogg", true
	case "aac":
		return "audio/aac", true
	case "m4a", "mp4":
		return "audio/mp4", true
	case "webm":
		return "audio/webm", true
	case "aiff", "aif":
		return "audio/aiff", true
	case "pcm", "l16":
		return "audio/pcm", true
	default:
		return "", false
	}
}

// OpenAIAudioFormatFromMime maps an audio MIME type to the format names OpenAI
// Chat Completions accepts on input_audio parts.
func OpenAIAudioFormatFromMime(mimeType string) (string, bool) {
	base := strings.ToLower(strings.TrimSpace(strings.SplitN(mimeType, ";", 2)[0]))
	switch base {
	case "audio/wav", "audio/x-wav", "audio/wave":
		return "wav", true
	case "audio/mp3", "audio/mpeg":
		return "mp3", true
	default:
		return "", false
	}
}

// ImageMimeFromURL guesses an image MIME type from a URL's extension; Gemini
// requires one on fileData.
func ImageMimeFromURL(rawURL string) string {
	path := strings.ToLower(rawURL)
	if before, _, found := strings.Cut(path, "?"); found {
		path = before
	}
	if before, _, found := strings.Cut(path, "#"); found {
		path = before
	}
	switch {
	case strings.HasSuffix(path, ".jpg"), strings.HasSuffix(path, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(path, ".gif"):
		return "image/gif"
	case strings.HasSuffix(path, ".webp"):
		return "image/webp"
	case strings.HasSuffix(path, ".svg"):
		return "image/svg+xml"
	default:
		return "image/png"
	}
}

// ExtractImageURL reads an image URL string from either a plain JSON string
// ("image_url": "https://...") or an object ("image_url": {"url": "..."}).
func ExtractImageURL(raw gjson.Result) string {
	if raw.IsObject() {
		return raw.Get("url").String()
	}
	return raw.String()
}

// IsRemoteImageURL reports whether raw uses an http or https scheme.
func IsRemoteImageURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return hasURLScheme(trimmed, "http://") || hasURLScheme(trimmed, "https://")
}

// hasURLScheme reports whether url starts with scheme, which is lowercase
// ASCII, in any case. Only the start is folded: url may be a data URL holding a
// screenshot, and folding all of it for the sake of five bytes took a fifth of
// the time a long conversation spent in the relay.
func hasURLScheme(url, scheme string) bool {
	return len(url) >= len(scheme) && strings.ToLower(url[:len(scheme)]) == scheme
}

// FormatDataURL formats a MIME type and raw base64 payload as a data URL.
func FormatDataURL(mimeType, data string) string {
	return "data:" + mimeType + ";base64," + data
}

var attachmentMarkers = [][]byte{
	[]byte("image_url"),
	[]byte("input_image"),
	[]byte("input_audio"),
	[]byte("input_file"),
	[]byte(`"file"`),
	[]byte(`"document"`),
	[]byte(`"image"`),
	[]byte(`"audio"`),
	[]byte("container_upload"),
	[]byte("inlineData"),
	[]byte("inline_data"),
	[]byte("fileData"),
	[]byte("file_data"),
	[]byte("file_id"),
	[]byte("file_url"),
}

func hasAttachmentMarker(rawJSON []byte) bool {
	for _, marker := range attachmentMarkers {
		if bytes.Contains(rawJSON, marker) {
			return true
		}
	}
	return false
}

func normalizeAttachmentFamily(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "openai":
		return "openai"
	case "openai-response", "openai-responses":
		return "openai-response"
	case "codex":
		return "codex"
	case "claude":
		return "claude"
	case "gemini", "gemini-cli", "antigravity":
		return "gemini"
	default:
		return ""
	}
}

// ValidateRequestAttachments rejects cross-format attachment parts that cannot
// be represented faithfully in the target protocol. Same-format passthroughs
// and plain-text requests return nil without parsing the payload.
func ValidateRequestAttachments(from, to string, rawJSON []byte) error {
	if len(rawJSON) == 0 || from == to {
		return nil
	}
	src := normalizeAttachmentFamily(from)
	dst := normalizeAttachmentFamily(to)
	if src == "" || dst == "" || src == dst {
		return nil
	}
	if !hasAttachmentMarker(rawJSON) {
		return nil
	}

	root := jsonview.Parse(rawJSON)
	switch src {
	case "openai":
		return validateOpenAIChatAttachments(root, dst, to)
	case "openai-response", "codex":
		return validateOpenAIResponsesAttachments(root, dst, to)
	case "claude":
		return validateClaudeAttachments(root, dst, to)
	case "gemini":
		lowerFrom := strings.ToLower(strings.TrimSpace(from))
		if (lowerFrom == "gemini-cli" || lowerFrom == "antigravity") && root.Get("request").IsObject() {
			root = root.Get("request")
		}
		return validateGeminiAttachments(root, dst, to)
	default:
		return nil
	}
}

func unsupportedPartErr(partDesc string, msgNum int, target string) error {
	return fmt.Errorf("unsupported content part %s in message %d for target format %q", partDesc, msgNum, target)
}

func unsupportedRolePartErr(partDesc, role string, msgNum int, target string) error {
	return fmt.Errorf("unsupported content part %s in %s message %d for target format %q", partDesc, role, msgNum, target)
}

func unsupportedSystemPartErr(partDesc, target string) error {
	return fmt.Errorf("unsupported content part %s in system prompt for target format %q", partDesc, target)
}

func isValidImageSourceURL(raw string) bool {
	if IsRemoteImageURL(raw) {
		return true
	}
	mime, data, ok := ParseDataURL(raw)
	return ok && mime != "" && data != ""
}

func validateOpenAIChatAttachments(root gjson.Result, dst, target string) error {
	msgs := root.Get("messages")
	if !msgs.IsArray() {
		return nil
	}
	var retErr error
	msgNum := 0
	msgs.ForEach(func(_, msg gjson.Result) bool {
		msgNum++
		role := msg.Get("role").String()
		if role == "tool" {
			return true
		}
		content := msg.Get("content")
		if !content.IsArray() {
			return true
		}
		content.ForEach(func(_, part gjson.Result) bool {
			partType := part.Get("type").String()
			switch partType {
			case "", "text":
				return true
			case "image_url":
				if role == "system" || role == "developer" {
					retErr = unsupportedRolePartErr(`"image_url"`, role, msgNum, target)
					return false
				}
				if role == "assistant" && dst == "codex" {
					retErr = unsupportedRolePartErr(`"image_url"`, role, msgNum, target)
					return false
				}
				rawImageURL := part.Get("image_url")
				if dst == "codex" && !rawImageURL.IsObject() {
					retErr = unsupportedPartErr(`"image_url" (expected object with url)`, msgNum, target)
					return false
				}
				urlStr := ExtractImageURL(rawImageURL)
				if !isValidImageSourceURL(urlStr) {
					retErr = unsupportedPartErr(`"image_url" (empty or unsupported URL)`, msgNum, target)
					return false
				}
			case "file":
				if role == "system" || role == "developer" {
					retErr = unsupportedRolePartErr(`"file"`, role, msgNum, target)
					return false
				}
				if role == "assistant" && (dst == "gemini" || dst == "codex") {
					retErr = unsupportedRolePartErr(`"file"`, role, msgNum, target)
					return false
				}
				fileObj := part.Get("file")
				fileData := fileObj.Get("file_data").String()
				filename := fileObj.Get("filename").String()
				fileID := fileObj.Get("file_id").String()
				if strings.TrimSpace(fileData) != "" {
					if dst == "codex" {
						return true
					}
					if _, _, ok := ResolveFileData(fileData, filename); !ok {
						retErr = unsupportedPartErr(`"file" (missing valid MIME type or base64 data)`, msgNum, target)
						return false
					}
					return true
				}
				if strings.TrimSpace(fileID) != "" {
					if dst == "codex" {
						return true
					}
					retErr = unsupportedPartErr(`"file" (file_id)`, msgNum, target)
					return false
				}
				retErr = unsupportedPartErr(`"file" (missing file_data)`, msgNum, target)
				return false
			case "input_audio":
				if role == "system" || role == "developer" {
					retErr = unsupportedRolePartErr(`"input_audio"`, role, msgNum, target)
					return false
				}
				if role == "assistant" && dst == "gemini" {
					retErr = unsupportedRolePartErr(`"input_audio"`, role, msgNum, target)
					return false
				}
				if dst != "gemini" {
					retErr = unsupportedPartErr(`"input_audio"`, msgNum, target)
					return false
				}
				audio := part.Get("input_audio")
				data := strings.TrimSpace(audio.Get("data").String())
				format := strings.TrimSpace(audio.Get("format").String())
				if data == "" {
					retErr = unsupportedPartErr(`"input_audio" (empty data)`, msgNum, target)
					return false
				}
				if _, ok := AudioMimeFromFormat(format); !ok {
					retErr = unsupportedPartErr(fmt.Sprintf(`"input_audio" (unsupported format %q)`, format), msgNum, target)
					return false
				}
			case "document", "container_upload", "input_file", "audio":
				retErr = unsupportedPartErr(fmt.Sprintf(`%q`, partType), msgNum, target)
				return false
			}
			return true
		})
		return retErr == nil
	})
	return retErr
}

func validateOpenAIResponsesAttachments(root gjson.Result, dst, target string) error {
	items := root.Get("input")
	if !items.IsArray() {
		return nil
	}
	var retErr error
	msgNum := 0
	items.ForEach(func(_, item gjson.Result) bool {
		itemType := item.Get("type").String()
		if itemType != "" && itemType != "message" {
			return true
		}
		msgNum++
		role := strings.ToLower(strings.TrimSpace(item.Get("role").String()))
		content := item.Get("content")
		if !content.IsArray() {
			return true
		}
		content.ForEach(func(_, part gjson.Result) bool {
			partType := part.Get("type").String()
			if role == "system" && (dst == "claude" || dst == "gemini") {
				switch partType {
				case "input_image", "input_file", "input_audio":
					retErr = unsupportedRolePartErr(fmt.Sprintf(`%q`, partType), role, msgNum, target)
					return false
				}
			}
			switch partType {
			case "", "input_text", "output_text", "text":
				return true
			case "input_image":
				urlStr := ExtractImageURL(part.Get("image_url"))
				if urlStr == "" {
					urlStr = part.Get("url").String()
				}
				if strings.TrimSpace(urlStr) == "" && strings.TrimSpace(part.Get("file_id").String()) != "" {
					if dst == "codex" {
						return true
					}
					retErr = unsupportedPartErr(`"input_image" (file_id)`, msgNum, target)
					return false
				}
				if !isValidImageSourceURL(urlStr) {
					retErr = unsupportedPartErr(`"input_image" (empty or unsupported URL)`, msgNum, target)
					return false
				}
			case "input_file":
				fileData := strings.TrimSpace(part.Get("file_data").String())
				filename := part.Get("filename").String()
				fileID := strings.TrimSpace(part.Get("file_id").String())
				fileURL := strings.TrimSpace(part.Get("file_url").String())
				if fileData != "" {
					if dst == "openai" || dst == "codex" {
						return true
					}
					if _, _, ok := ResolveFileData(fileData, filename); !ok {
						retErr = unsupportedPartErr(`"input_file" (missing valid MIME type or base64 data)`, msgNum, target)
						return false
					}
					return true
				}
				if fileID != "" {
					if dst == "openai" || dst == "codex" {
						return true
					}
					retErr = unsupportedPartErr(`"input_file" (file_id)`, msgNum, target)
					return false
				}
				if fileURL != "" {
					if dst == "codex" {
						return true
					}
					retErr = unsupportedPartErr(`"input_file" (file_url)`, msgNum, target)
					return false
				}
				retErr = unsupportedPartErr(`"input_file" (missing file_data)`, msgNum, target)
				return false
			case "input_audio":
				audio := part.Get("input_audio")
				data := strings.TrimSpace(audio.Get("data").String())
				format := strings.TrimSpace(audio.Get("format").String())
				switch dst {
				case "openai":
					if data == "" || format == "" {
						retErr = unsupportedPartErr(`"input_audio" (missing data or format)`, msgNum, target)
						return false
					}
				case "gemini":
					if data == "" {
						retErr = unsupportedPartErr(`"input_audio" (empty data)`, msgNum, target)
						return false
					}
					if _, ok := AudioMimeFromFormat(format); !ok {
						retErr = unsupportedPartErr(fmt.Sprintf(`"input_audio" (unsupported format %q)`, format), msgNum, target)
						return false
					}
				default:
					retErr = unsupportedPartErr(`"input_audio"`, msgNum, target)
					return false
				}
			case "container_upload", "document", "audio":
				retErr = unsupportedPartErr(fmt.Sprintf(`%q`, partType), msgNum, target)
				return false
			}
			return true
		})
		return retErr == nil
	})
	return retErr
}

func validateClaudeAttachments(root gjson.Result, _, target string) error {
	if sys := root.Get("system"); sys.IsArray() {
		var sysErr error
		sys.ForEach(func(_, part gjson.Result) bool {
			partType := part.Get("type").String()
			if partType == "" || partType == "text" {
				return true
			}
			sysErr = unsupportedSystemPartErr(fmt.Sprintf(`%q`, partType), target)
			return false
		})
		if sysErr != nil {
			return sysErr
		}
	}

	msgs := root.Get("messages")
	if !msgs.IsArray() {
		return nil
	}
	var retErr error
	msgNum := 0
	msgs.ForEach(func(_, msg gjson.Result) bool {
		msgNum++
		content := msg.Get("content")
		if !content.IsArray() {
			return true
		}
		content.ForEach(func(_, part gjson.Result) bool {
			partType := part.Get("type").String()
			switch partType {
			case "", "text", "thinking", "redacted_thinking", "tool_use", "tool_result":
				return true
			case "image":
				src := part.Get("source")
				srcType := src.Get("type").String()
				switch srcType {
				case "base64":
					data := strings.TrimSpace(src.Get("data").String())
					if data == "" {
						data = strings.TrimSpace(src.Get("base64").String())
					}
					if data == "" {
						retErr = unsupportedPartErr(`"image" (empty base64 data)`, msgNum, target)
						return false
					}
				case "url":
					if !IsRemoteImageURL(src.Get("url").String()) {
						retErr = unsupportedPartErr(`"image" (empty or unsupported URL)`, msgNum, target)
						return false
					}
				default:
					if srcType == "" && IsRemoteImageURL(part.Get("url").String()) {
						return true
					}
					retErr = unsupportedPartErr(fmt.Sprintf(`"image" (source.type=%q)`, srcType), msgNum, target)
					return false
				}
			case "document":
				src := part.Get("source")
				srcType := src.Get("type").String()
				switch srcType {
				case "base64":
					data := strings.TrimSpace(src.Get("data").String())
					mime := strings.TrimSpace(src.Get("media_type").String())
					if data == "" || mime == "" {
						retErr = unsupportedPartErr(`"document" (missing media_type or base64 data)`, msgNum, target)
						return false
					}
				case "text":
					if strings.TrimSpace(src.Get("data").String()) == "" {
						retErr = unsupportedPartErr(`"document" (empty text data)`, msgNum, target)
						return false
					}
					return true
				default:
					retErr = unsupportedPartErr(fmt.Sprintf(`"document" (source.type=%q)`, srcType), msgNum, target)
					return false
				}
			case "container_upload", "input_audio", "audio":
				retErr = unsupportedPartErr(fmt.Sprintf(`%q`, partType), msgNum, target)
				return false
			}
			return true
		})
		return retErr == nil
	})
	return retErr
}

// GeminiFileDataFields reads fileUri/file_uri and mimeType/mime_type from a
// Gemini fileData/file_data object, accepting mixed camelCase and snake_case keys.
func GeminiFileDataFields(fd gjson.Result) (uri, mime string) {
	uri = strings.TrimSpace(fd.Get("fileUri").String())
	if uri == "" {
		uri = strings.TrimSpace(fd.Get("file_uri").String())
	}
	mime = fd.Get("mimeType").String()
	if strings.TrimSpace(mime) == "" {
		mime = fd.Get("mime_type").String()
	}
	return uri, mime
}

// GeminiInlineMime reads mimeType/mime_type from a Gemini inlineData/inline_data
// object, accepting mixed camelCase and snake_case keys.
func GeminiInlineMime(inline gjson.Result) string {
	if mime := inline.Get("mimeType").String(); strings.TrimSpace(mime) != "" {
		return mime
	}
	return inline.Get("mime_type").String()
}

func validateGeminiAttachments(root gjson.Result, dst, target string) error {
	contents := root.Get("contents")
	if !contents.IsArray() {
		return nil
	}
	var retErr error
	msgNum := 0
	contents.ForEach(func(_, content gjson.Result) bool {
		msgNum++
		parts := content.Get("parts")
		if !parts.IsArray() {
			return true
		}
		parts.ForEach(func(_, part gjson.Result) bool {
			if part.Get("functionCall").Exists() || part.Get("functionResponse").Exists() {
				return true
			}
			inline := part.Get("inline_data")
			partName := "inline_data"
			if !inline.Exists() {
				inline = part.Get("inlineData")
				partName = "inlineData"
			}
			if inline.Exists() {
				mime := GeminiInlineMime(inline)
				data := strings.TrimSpace(inline.Get("data").String())
				if data == "" {
					retErr = unsupportedPartErr(fmt.Sprintf(`%q (empty data)`, partName), msgNum, target)
					return false
				}
				lowerMime := strings.ToLower(strings.TrimSpace(strings.SplitN(mime, ";", 2)[0]))
				if strings.HasPrefix(lowerMime, "audio/") {
					if dst == "openai" {
						if _, ok := OpenAIAudioFormatFromMime(lowerMime); ok {
							return true
						}
					}
					retErr = unsupportedPartErr(fmt.Sprintf(`%q (%s)`, partName, lowerMime), msgNum, target)
					return false
				}
				if dst == "codex" && lowerMime != "" && !strings.HasPrefix(lowerMime, "image/") && lowerMime != "application/pdf" {
					retErr = unsupportedPartErr(fmt.Sprintf(`%q (%s)`, partName, lowerMime), msgNum, target)
					return false
				}
				return true
			}

			fileData := part.Get("file_data")
			fileName := "file_data"
			if !fileData.Exists() {
				fileData = part.Get("fileData")
				fileName = "fileData"
			}
			if fileData.Exists() && (dst == "openai" || dst == "codex") {
				fileURI, fileMime := GeminiFileDataFields(fileData)
				lowerMime := strings.ToLower(strings.TrimSpace(strings.SplitN(fileMime, ";", 2)[0]))
				if !IsRemoteImageURL(fileURI) || (lowerMime != "" && !strings.HasPrefix(lowerMime, "image/")) {
					retErr = unsupportedPartErr(fmt.Sprintf(`%q (%s)`, fileName, lowerMime), msgNum, target)
					return false
				}
			}
			return true
		})
		return retErr == nil
	})
	return retErr
}
