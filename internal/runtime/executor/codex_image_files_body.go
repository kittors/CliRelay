package executor

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unsafe"
)

var (
	codexImageDataURLMarker = []byte("data:image/")
	errInvalidImageDataURL  = errors.New("codex image files: invalid image data URL")
)

type codexImageDataURLFormat struct {
	prefix string
	mime   string
	ext    string
}

var codexImageDataURLFormats = [...]codexImageDataURLFormat{
	{prefix: "data:image/png;base64,", mime: "image/png", ext: "png"},
	{prefix: "data:image/jpeg;base64,", mime: "image/jpeg", ext: "jpg"},
	{prefix: "data:image/jpg;base64,", mime: "image/jpeg", ext: "jpg"},
	{prefix: "data:image/webp;base64,", mime: "image/webp", ext: "webp"},
	{prefix: "data:image/gif;base64,", mime: "image/gif", ext: "gif"},
}

// codexInlineImage locates one replaceable inline image inside a Codex request
// body without retaining any slice of the body itself.
type codexInlineImage struct {
	// start and end delimit the whole `"image_url":"data:..."` member (key
	// quotes through value closing quote) in the request body.
	start int
	end   int
	// urlStart and urlEnd delimit the raw data URL bytes inside the value quotes.
	urlStart int
	urlEnd   int
	// digest is the full SHA-256 of body[urlStart:urlEnd]. Full width avoids
	// collisions that would show the model a different image.
	digest [sha256.Size]byte
}

func (img codexInlineImage) urlLen() int { return img.urlEnd - img.urlStart }

// findCodexInlineImages linearly scans the request body's top-level input
// array and returns every replaceable inline input_image. Bodies without
// "data:image/" return immediately after a single byte search.
func findCodexInlineImages(body []byte) []codexInlineImage {
	if !bytes.Contains(body, codexImageDataURLMarker) {
		return nil
	}
	inputStart, inputEnd, ok := findCodexInputArrayBounds(body)
	if !ok || !bytes.Contains(body[inputStart:inputEnd], codexImageDataURLMarker) {
		return nil
	}
	var images []codexInlineImage
	pos := skipJSONWhitespace(body, inputStart+1, inputEnd-1)
	for pos < inputEnd-1 {
		elemStart := pos
		elemEnd, ok := skipJSONValue(body, pos, inputEnd-1)
		if !ok {
			return nil
		}
		if body[elemStart] == '{' && bytes.Contains(body[elemStart:elemEnd], codexImageDataURLMarker) {
			images = scanCodexInlineImagesInItem(body, elemStart, elemEnd, images)
		}
		pos = skipJSONWhitespace(body, elemEnd, inputEnd-1)
		if pos >= inputEnd-1 {
			break
		}
		if body[pos] != ',' {
			return nil
		}
		pos = skipJSONWhitespace(body, pos+1, inputEnd-1)
	}
	return images
}

// findCodexInlineImagesInItems scans only the given input item ranges (from
// codexIncrementalRequest.items) and returns their replaceable inline images.
func findCodexInlineImagesInItems(body []byte, items []codexIncrementalInputItem) []codexInlineImage {
	if len(items) == 0 || !bytes.Contains(body, codexImageDataURLMarker) {
		return nil
	}
	var images []codexInlineImage
	for _, item := range items {
		if item.start < 0 || item.end > len(body) || item.start >= item.end {
			continue
		}
		if !bytes.Contains(body[item.start:item.end], codexImageDataURLMarker) {
			continue
		}
		images = scanCodexInlineImagesInItem(body, item.start, item.end, images)
	}
	return images
}

// replaceCodexInlineImages builds a new body with each selected image's
// `"image_url":"data:..."` member swapped for `"file_id":"..."` in a single
// pass. All other bytes (key order, detail, whitespace) remain byte-identical.
// When nothing is replaced, body is returned without copying.
func replaceCodexInlineImages(body []byte, images []codexInlineImage, fileIDs map[int]string) []byte {
	if len(images) == 0 || len(fileIDs) == 0 {
		return body
	}
	type replacement struct {
		start  int
		end    int
		quoted []byte
	}
	repls := make([]replacement, 0, min(len(images), len(fileIDs)))
	newLen := len(body)
	lastEnd := 0
	for i, img := range images {
		fileID := fileIDs[i]
		if fileID == "" {
			continue
		}
		if img.start < lastEnd || img.end > len(body) || img.start >= img.end {
			continue
		}
		quoted, err := json.Marshal(fileID)
		if err != nil {
			continue
		}
		repls = append(repls, replacement{start: img.start, end: img.end, quoted: quoted})
		newLen += len(`"file_id":`) + len(quoted) - (img.end - img.start)
		lastEnd = img.end
	}
	if len(repls) == 0 {
		return body
	}
	out := make([]byte, 0, max(newLen, 0))
	cursor := 0
	for _, repl := range repls {
		out = append(out, body[cursor:repl.start]...)
		out = append(out, `"file_id":`...)
		out = append(out, repl.quoted...)
		cursor = repl.end
	}
	out = append(out, body[cursor:]...)
	return out
}

// decodeCodexImageDataURL decodes a supported base64 image data URL into a
// freshly allocated byte slice along with its MIME type and file extension
// (without a leading dot). Invalid or empty base64 payloads return an error.
func decodeCodexImageDataURL(raw []byte) (data []byte, mime string, ext string, err error) {
	if len(raw) == 0 {
		return nil, "", "", errInvalidImageDataURL
	}
	view := codexImageStringView(raw, 0, len(raw))
	format, ok := matchCodexImageDataURLFormat(view)
	if !ok {
		return nil, "", "", errInvalidImageDataURL
	}
	encoded := raw[len(format.prefix):]
	if len(encoded) == 0 {
		return nil, "", "", errInvalidImageDataURL
	}
	decoded := make([]byte, base64.StdEncoding.DecodedLen(len(encoded)))
	n, err := base64.StdEncoding.Decode(decoded, encoded)
	if err != nil || n == 0 {
		return nil, "", "", fmt.Errorf("%w: invalid base64 payload", errInvalidImageDataURL)
	}
	return decoded[:n], format.mime, format.ext, nil
}

func codexImageDataURLDecodedCap(urlLen int) int {
	// Subtract the shortest supported prefix ("data:image/png;base64,").
	const minPrefixLen = len("data:image/png;base64,")
	if urlLen <= minPrefixLen {
		return 0
	}
	return base64.StdEncoding.DecodedLen(urlLen - minPrefixLen)
}

func matchCodexImageDataURLFormat(url string) (codexImageDataURLFormat, bool) {
	for _, format := range codexImageDataURLFormats {
		if strings.HasPrefix(url, format.prefix) {
			return format, true
		}
	}
	return codexImageDataURLFormat{}, false
}

func findCodexInputArrayBounds(body []byte) (int, int, bool) {
	pos := skipJSONWhitespace(body, 0, len(body))
	if pos >= len(body) || body[pos] != '{' {
		return 0, 0, false
	}
	pos = skipJSONWhitespace(body, pos+1, len(body))
	for pos < len(body) {
		if body[pos] == '}' {
			return 0, 0, false
		}
		keyStart := pos
		keyEnd, keyEscaped, ok := scanJSONStringEnd(body, pos)
		if !ok {
			return 0, 0, false
		}
		pos = skipJSONWhitespace(body, keyEnd, len(body))
		if pos >= len(body) || body[pos] != ':' {
			return 0, 0, false
		}
		valStart := skipJSONWhitespace(body, pos+1, len(body))
		valEnd, ok := skipJSONValue(body, valStart, len(body))
		if !ok {
			return 0, 0, false
		}
		if jsonStringEquals(body, keyStart, keyEnd, keyEscaped, "input") {
			if body[valStart] != '[' {
				return 0, 0, false
			}
			return valStart, valEnd, true
		}
		pos = skipJSONWhitespace(body, valEnd, len(body))
		if pos >= len(body) {
			return 0, 0, false
		}
		if body[pos] == '}' {
			return 0, 0, false
		}
		if body[pos] != ',' {
			return 0, 0, false
		}
		pos = skipJSONWhitespace(body, pos+1, len(body))
	}
	return 0, 0, false
}

func scanCodexInlineImagesInItem(body []byte, start, end int, out []codexInlineImage) []codexInlineImage {
	pos := skipJSONWhitespace(body, start, end)
	if pos >= end || body[pos] != '{' {
		return out
	}
	var (
		hasType         bool
		itemType        string
		typeAmbiguous   bool
		contentStart    int
		contentEnd      int
		contentCount    int
		outputStart     int
		outputEnd       int
		outputCount     int
	)
	pos = skipJSONWhitespace(body, pos+1, end)
	for pos < end {
		if body[pos] == '}' {
			break
		}
		keyStart := pos
		keyEnd, keyEscaped, ok := scanJSONStringEnd(body, pos)
		if !ok {
			return out
		}
		pos = skipJSONWhitespace(body, keyEnd, end)
		if pos >= end || body[pos] != ':' {
			return out
		}
		valStart := skipJSONWhitespace(body, pos+1, end)
		valEnd, ok := skipJSONValue(body, valStart, end)
		if !ok {
			return out
		}
		switch {
		case jsonStringEquals(body, keyStart, keyEnd, keyEscaped, "type"):
			if hasType {
				typeAmbiguous = true
			}
			hasType = true
			if body[valStart] == '"' {
				if valEnd, escaped, ok := scanJSONStringEnd(body, valStart); ok {
					switch {
					case jsonStringEquals(body, valStart, valEnd, escaped, "message"):
						itemType = "message"
					case jsonStringEquals(body, valStart, valEnd, escaped, "function_call_output"):
						itemType = "function_call_output"
					case jsonStringEquals(body, valStart, valEnd, escaped, "custom_tool_call_output"):
						itemType = "custom_tool_call_output"
					default:
						itemType = "other"
					}
				} else {
					typeAmbiguous = true
				}
			} else {
				typeAmbiguous = true
			}
		case jsonStringEquals(body, keyStart, keyEnd, keyEscaped, "content"):
			contentCount++
			if body[valStart] == '[' {
				contentStart, contentEnd = valStart, valEnd
			}
		case jsonStringEquals(body, keyStart, keyEnd, keyEscaped, "output"):
			outputCount++
			if body[valStart] == '[' {
				outputStart, outputEnd = valStart, valEnd
			}
		}
		pos = skipJSONWhitespace(body, valEnd, end)
		if pos >= end {
			return out
		}
		if body[pos] == '}' {
			break
		}
		if body[pos] != ',' {
			return out
		}
		pos = skipJSONWhitespace(body, pos+1, end)
	}
	if typeAmbiguous {
		return out
	}
	var arrStart, arrEnd int
	switch {
	case !hasType || itemType == "message":
		if contentCount == 1 && contentEnd > contentStart {
			arrStart, arrEnd = contentStart, contentEnd
		}
	case itemType == "function_call_output" || itemType == "custom_tool_call_output":
		if outputCount == 1 && outputEnd > outputStart {
			arrStart, arrEnd = outputStart, outputEnd
		}
	}
	if arrEnd <= arrStart || !bytes.Contains(body[arrStart:arrEnd], codexImageDataURLMarker) {
		return out
	}
	return scanCodexInlineImageArray(body, arrStart, arrEnd, out)
}

func scanCodexInlineImageArray(body []byte, start, end int, out []codexInlineImage) []codexInlineImage {
	pos := skipJSONWhitespace(body, start+1, end-1)
	for pos < end-1 {
		elemStart := pos
		elemEnd, ok := skipJSONValue(body, pos, end-1)
		if !ok {
			return out
		}
		if body[elemStart] == '{' && bytes.Contains(body[elemStart:elemEnd], codexImageDataURLMarker) {
			if img, ok := scanCodexInlineImagePart(body, elemStart, elemEnd); ok {
				out = append(out, img)
			}
		}
		pos = skipJSONWhitespace(body, elemEnd, end-1)
		if pos >= end-1 {
			break
		}
		if body[pos] != ',' {
			return out
		}
		pos = skipJSONWhitespace(body, pos+1, end-1)
	}
	return out
}

func scanCodexInlineImagePart(body []byte, start, end int) (codexInlineImage, bool) {
	pos := skipJSONWhitespace(body, start, end)
	if pos >= end || body[pos] != '{' {
		return codexInlineImage{}, false
	}
	var (
		hasType      bool
		isInputImage bool
		hasFileID    bool
		imageCount   int
		invalid      bool
		candidate    codexInlineImage
	)
	pos = skipJSONWhitespace(body, pos+1, end)
	for pos < end {
		if body[pos] == '}' {
			break
		}
		keyStart := pos
		keyEnd, keyEscaped, ok := scanJSONStringEnd(body, pos)
		if !ok {
			return codexInlineImage{}, false
		}
		pos = skipJSONWhitespace(body, keyEnd, end)
		if pos >= end || body[pos] != ':' {
			return codexInlineImage{}, false
		}
		valStart := skipJSONWhitespace(body, pos+1, end)
		if valStart >= end {
			return codexInlineImage{}, false
		}
		switch {
		case jsonStringEquals(body, keyStart, keyEnd, keyEscaped, "type"):
			valEnd, ok := skipJSONValue(body, valStart, end)
			if !ok {
				return codexInlineImage{}, false
			}
			if hasType {
				invalid = true
			}
			hasType = true
			if body[valStart] == '"' {
				if strEnd, escaped, ok := scanJSONStringEnd(body, valStart); ok && jsonStringEquals(body, valStart, strEnd, escaped, "input_image") {
					isInputImage = true
				}
			}
			pos = valEnd
		case jsonStringEquals(body, keyStart, keyEnd, keyEscaped, "file_id"):
			valEnd, ok := skipJSONValue(body, valStart, end)
			if !ok {
				return codexInlineImage{}, false
			}
			hasFileID = true
			pos = valEnd
		case jsonStringEquals(body, keyStart, keyEnd, keyEscaped, "image_url"):
			imageCount++
			if body[valStart] == '"' {
				strEnd, valEscaped, ok := scanJSONStringEnd(body, valStart)
				if !ok || strEnd > end {
					return codexInlineImage{}, false
				}
				pos = strEnd
				if keyEscaped || valEscaped {
					invalid = true
					break
				}
				urlStart := valStart + 1
				urlEnd := strEnd - 1
				urlView := codexImageStringView(body, urlStart, urlEnd)
				if _, ok := matchCodexImageDataURLFormat(urlView); !ok {
					invalid = true
					break
				}
				candidate = codexInlineImage{
					start:    keyStart,
					end:      strEnd,
					urlStart: urlStart,
					urlEnd:   urlEnd,
				}
				break
			}
			valEnd, ok := skipJSONValue(body, valStart, end)
			if !ok {
				return codexInlineImage{}, false
			}
			invalid = true
			pos = valEnd
		default:
			valEnd, ok := skipJSONValue(body, valStart, end)
			if !ok {
				return codexInlineImage{}, false
			}
			pos = valEnd
		}
		pos = skipJSONWhitespace(body, pos, end)
		if pos >= end {
			return codexInlineImage{}, false
		}
		if body[pos] == '}' {
			break
		}
		if body[pos] != ',' {
			return codexInlineImage{}, false
		}
		pos = skipJSONWhitespace(body, pos+1, end)
	}
	if invalid || !isInputImage || hasFileID || imageCount != 1 {
		return codexInlineImage{}, false
	}
	candidate.digest = sha256.Sum256(body[candidate.urlStart:candidate.urlEnd])
	return candidate, true
}

// codexImageStringView returns body[start:end] as a string without copying.
// The body is immutable for the duration of the scan; no substring read through
// this view may escape into stored values (see codexIncrementalRequest.itemView).
func codexImageStringView(body []byte, start, end int) string {
	if start < 0 || end > len(body) || start >= end {
		return ""
	}
	return unsafe.String(&body[start], end-start)
}

func jsonStringEquals(body []byte, start, end int, hasBackslash bool, want string) bool {
	if start < 0 || end > len(body) || end-start < 2 || body[start] != '"' || body[end-1] != '"' {
		return false
	}
	if !hasBackslash {
		return codexImageStringView(body, start+1, end-1) == want
	}
	// Escaped keys/type tags are rare and tiny; decode only small tokens.
	if end-start > 128 {
		return false
	}
	var decoded string
	if err := json.Unmarshal(body[start:end], &decoded); err != nil {
		return false
	}
	return decoded == want
}

func skipJSONWhitespace(data []byte, pos, limit int) int {
	for pos < limit {
		switch data[pos] {
		case ' ', '\t', '\r', '\n':
			pos++
		default:
			return pos
		}
	}
	return pos
}

// scanJSONStringEnd finds the index immediately after the closing quote of the
// JSON string starting at data[start] == '"', and reports whether any backslash
// appeared inside the raw string bytes.
func scanJSONStringEnd(data []byte, start int) (end int, hasBackslash bool, ok bool) {
	if start >= len(data) || data[start] != '"' {
		return 0, false, false
	}
	i := start + 1
	for i < len(data) {
		rel := bytes.IndexByte(data[i:], '"')
		if rel < 0 {
			return 0, hasBackslash, false
		}
		quote := i + rel
		bs := bytes.IndexByte(data[i:quote], '\\')
		if bs >= 0 {
			hasBackslash = true
			j := i + bs
			for j < quote {
				if data[j] == '\\' {
					if j+1 >= len(data) {
						return 0, true, false
					}
					j += 2
					continue
				}
				j++
			}
			if j > quote {
				// The quote at quote was escaped; resume after the escape pair.
				i = j
				continue
			}
		}
		return quote + 1, hasBackslash, true
	}
	return 0, hasBackslash, false
}

// skipJSONValue advances past one JSON value starting at pos within data[:limit]
// without recursion so deeply nested messages cannot overflow the stack.
func skipJSONValue(data []byte, pos, limit int) (int, bool) {
	pos = skipJSONWhitespace(data, pos, limit)
	if pos >= limit {
		return 0, false
	}
	switch data[pos] {
	case '"':
		end, _, ok := scanJSONStringEnd(data, pos)
		if !ok || end > limit {
			return 0, false
		}
		return end, true
	case '{', '[':
		depth := 1
		pos++
		for pos < limit && depth > 0 {
			switch data[pos] {
			case '"':
				end, _, ok := scanJSONStringEnd(data, pos)
				if !ok || end > limit {
					return 0, false
				}
				pos = end
			case '{', '[':
				depth++
				pos++
			case '}', ']':
				depth--
				pos++
			default:
				pos++
			}
		}
		if depth != 0 {
			return 0, false
		}
		return pos, true
	default:
		for pos < limit {
			switch data[pos] {
			case ' ', '\t', '\r', '\n', ',', '}', ']':
				return pos, true
			default:
				pos++
			}
		}
		return pos, true
	}
}
