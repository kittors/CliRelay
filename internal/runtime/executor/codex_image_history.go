package executor

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/jsonview"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var (
	// Inbound history hygiene: Desktop re-sends prior assistant text that may contain multi-MB
	// data:image URLs from our outbound display rewrite. Strip pixels, keep a short placeholder
	// so the model still knows an image existed — zero server-side image storage.
	codexMarkdownDataURLImage = regexp.MustCompile(`!\[([^\]]*)\]\((data:image\/[a-zA-Z0-9.+-]+;base64,[A-Za-z0-9+/=\r\n]{256,})\)`)
	codexBareDataURLImage     = regexp.MustCompile(`data:image\/[a-zA-Z0-9.+-]+;base64,[A-Za-z0-9+/=\r\n]{256,}`)
)

// codexHistoryImage is a single image extracted from the current request body only.
// Never written to disk or process-global cache — lives only for this sanitize call.
type codexHistoryImage struct {
	MIME   string
	Result string
}

// before upstream. Desktop keeps outbound data-url markdown for display, then re-sends it
// on the next turn as text — that blows the model context (context_length_exceeded).
func stripCodexHistoryDataURLImages(body []byte, edits ...*codexBodyEdits) []byte {
	store := gjson.GetBytes(body, "store")
	return stripCodexHistoryDataURLImagesForStore(body, store.Exists() && !store.Bool(), edits...)
}

// stripCodexHistoryDataURLImagesForStore also strips server-issued history item IDs when
// store is disabled. Those IDs otherwise make upstream attempt to resolve items that were
// never persisted, while the remaining inline payload is sufficient for stateless replay.
//
// Strategy (no server storage / no global cache):
//  1. Replace huge data URLs in history text with short cliproxy-image:N placeholders
//  2. Re-attach at most the last extracted image as a structured input_image on the latest
//     user turn so the model can re-identify / edit without keeping base64-as-text history
//  3. With store=false, strip top-level item IDs and drop reference-only history shells
//  4. All image bytes come from the current request body and die with the request
//
// Implementation rebuilds the input array once. Never call sjson.Set/Delete on the full
// multi-MB body for each history item — that was the production RSS spike path.
//
// edits is an optional tally of what the pass changed (see codexBodyEdits). It is
// kept as plain counters beside the loop below: the same body is not read again to
// work them out.
func stripCodexHistoryDataURLImagesForStore(body []byte, stripStoredItemIDs bool, edits ...*codexBodyEdits) []byte {
	return stripCodexInputHistoryImages(body, gjson.Get(jsonview.String(body), "input"), stripStoredItemIDs, edits...)
}

// stripCodexInputHistoryImages is stripCodexHistoryDataURLImagesForStore for a caller
// that already knows where the input is. input shares body's memory (see jsonview): it is
// nearly all of the body, and copying it to look for something to strip costs as much as
// stripping would.
func stripCodexInputHistoryImages(body []byte, input gjson.Result, stripStoredItemIDs bool, edits ...*codexBodyEdits) []byte {
	if len(body) == 0 {
		return body
	}
	// Fast path: nothing to do when payload has neither markdown data URLs nor a large
	// image_generation_call.result nor stored history item IDs.
	hasDataURL := bytes.Contains(body, []byte("data:image/"))
	if !hasDataURL &&
		!(bytes.Contains(body, []byte(`"image_generation_call"`)) && bytes.Contains(body, []byte(`"result"`))) &&
		!(stripStoredItemIDs && bytes.Contains(body, []byte(`"id"`))) {
		return body
	}
	seq := 0
	var lastImage *codexHistoryImage
	remember := func(dataURL string) {
		if img, ok := parseCodexDataURLImage(dataURL); ok {
			// Keep only the latest image from this request (bounded: 1).
			cp := img
			lastImage = &cp
		}
	}
	nextPlaceholder := func(alt string) string {
		seq++
		alt = strings.TrimSpace(alt)
		if alt == "" {
			alt = "generated image"
		}
		// Keep alt for model semantics; URL is a stable non-pixel ref.
		return fmt.Sprintf("![%s](cliproxy-image:%d)", alt, seq)
	}

	if input.Type == gjson.String {
		if next, ok := replaceCodexDataURLImagesInText(input.String(), nextPlaceholder, remember); ok {
			firstCodexEdits(edits).noteHistory(0, 0, seq, 0, false)
			return util.MutateTopLevelObject(body, map[string][]byte{
				"input": util.JSONString(next),
			}, nil)
		}
		// Cannot attach input_image to string input safely; placeholders only.
		return body
	}
	if !input.IsArray() {
		return body
	}
	items := input.Array()
	// Keep original raw strings for unchanged fragments; only allocate rewritten ones.
	itemRaws := make([]string, 0, len(items))
	changed := false
	// Tallies for edits: items that kept their place and lost an id, items that
	// went whole, pixels removed from image_generation_call items, and whether the
	// last extracted image was put back on the latest user turn.
	var idsStripped, shellsDropped, imageResultsDropped int
	reattached := false
	for _, item := range items {
		itemRaw := item.Raw
		fields := readCodexHistoryItem(item)
		itemType := strings.TrimSpace(fields.itemType.String())
		// Drop base64 from any re-sent image_generation_call history items; remember last.
		if itemType == "image_generation_call" {
			if result := fields.result; result.Exists() {
				resultStr := strings.TrimSpace(result.String())
				if len(resultStr) >= 256 {
					// Only reattach if within soft cap; avoid building a huge data URL otherwise.
					if len(resultStr) <= 8<<20 {
						mime := codexImageMIMEFromFormat(fields.outputFormat.String())
						remember(fmt.Sprintf("data:%s;base64,%s", mime, resultStr))
					}
					if next, err := sjson.Delete(item.Raw, "result"); err == nil {
						itemRaw = next
						changed = true
						imageResultsDropped++
					}
				}
			}
		} else if hasDataURL {
			// message / content text fields
			if rewritten, ok := stripCodexDataURLImagesInField(fields.content, itemRaw, "content", nextPlaceholder, remember); ok {
				itemRaw = rewritten
				changed = true
			}
			// function_call_output / custom_tool_call_output may embed base64 images
			// as plain text inside "output". Strip them without re-attaching as a
			// generated assistant image.
			if rewritten, ok := stripCodexDataURLImagesInField(fields.output, itemRaw, "output", nextPlaceholder, nil); ok {
				itemRaw = rewritten
				changed = true
			}
		}
		// Without an id of its own only an image_generation_call has anything to lose here.
		if stripStoredItemIDs && (itemType == "image_generation_call" || strings.TrimSpace(fields.id.String()) != "") {
			var itemChanged, drop bool
			itemRaw, itemChanged, drop = stripCodexStoredHistoryItemReference(itemRaw)
			changed = changed || itemChanged
			if drop {
				shellsDropped++
				continue
			}
			if itemChanged {
				idsStripped++
			}
		}
		itemRaws = append(itemRaws, itemRaw)
	}

	// Re-identify / edit: move last history image into structured input_image (not text tokens).
	if lastImage != nil {
		if nextItems, ok := attachCodexHistoryImageToItemRaws(itemRaws, *lastImage); ok {
			itemRaws = nextItems
			changed = true
			reattached = true
		}
	}
	if !changed {
		return body
	}
	firstCodexEdits(edits).noteHistory(idsStripped, shellsDropped, seq, imageResultsDropped, reattached)

	return util.SetTopLevelArray(body, "input", itemRaws)
}

// codexHistoryItemFields are the members of an input item or chat message that decide what
// is stripped from it.
type codexHistoryItemFields struct {
	itemType, role, id, content, output, result, outputFormat gjson.Result
}

// readCodexHistoryItem finds them in one walk of the item. Items without one of these
// members are the rule, and every lookup of a missing member walks all of the item, its
// screenshots included. Of members that share a name the first counts, as in gjson.
func readCodexHistoryItem(item gjson.Result) codexHistoryItemFields {
	var fields codexHistoryItemFields
	if !item.IsObject() {
		return fields
	}
	item.ForEach(func(key, value gjson.Result) bool {
		var field *gjson.Result
		switch key.Str {
		case "type":
			field = &fields.itemType
		case "role":
			field = &fields.role
		case "id":
			field = &fields.id
		case "content":
			field = &fields.content
		case "output":
			field = &fields.output
		case "result":
			field = &fields.result
		case "output_format":
			field = &fields.outputFormat
		default:
			return true
		}
		if !field.Exists() {
			*field = value
		}
		return true
	})
	return fields
}

func replaceCodexDataURLImagesInText(text string, nextPlaceholder func(alt string) string, remember func(dataURL string)) (string, bool) {
	if text == "" || !strings.Contains(text, "data:image/") {
		return text, false
	}
	out := text
	out = codexMarkdownDataURLImage.ReplaceAllStringFunc(out, func(match string) string {
		sub := codexMarkdownDataURLImage.FindStringSubmatch(match)
		alt := ""
		if len(sub) >= 2 {
			alt = sub[1]
		}
		if len(sub) >= 3 && remember != nil {
			remember(sub[2])
		}
		return nextPlaceholder(alt)
	})
	// Remaining bare data URLs (not wrapped in markdown).
	if strings.Contains(out, "data:image/") {
		out = codexBareDataURLImage.ReplaceAllStringFunc(out, func(match string) string {
			if remember != nil {
				remember(match)
			}
			return nextPlaceholder("generated image")
		})
	}
	if out == text {
		return text, false
	}
	return out, true
}

func parseCodexDataURLImage(dataURL string) (codexHistoryImage, bool) {
	dataURL = strings.TrimSpace(dataURL)
	if !strings.HasPrefix(dataURL, "data:image/") {
		return codexHistoryImage{}, false
	}
	// data:image/png;base64,<payload>
	rest := strings.TrimPrefix(dataURL, "data:")
	parts := strings.SplitN(rest, ",", 2)
	if len(parts) != 2 {
		return codexHistoryImage{}, false
	}
	meta, payload := parts[0], strings.TrimSpace(parts[1])
	if !strings.Contains(meta, "base64") || len(payload) < 256 {
		return codexHistoryImage{}, false
	}
	// Soft cap: refuse absurd single images to protect request path (no store, but still RAM).
	// 8MB base64 ≈ ~6MB binary — enough for normal Codex outputs, blocks pathological payloads.
	if len(payload) > 8<<20 {
		return codexHistoryImage{}, false
	}
	mime := strings.TrimSpace(strings.Split(meta, ";")[0])
	if mime == "" {
		mime = "image/png"
	}
	return codexHistoryImage{MIME: mime, Result: payload}, true
}

// attachCodexHistoryImageToItemRaws adds at most one input_image to the latest user message
// inside a pre-rewritten input item list. Mutates only that item fragment.
func attachCodexHistoryImageToItemRaws(items []string, img codexHistoryImage) ([]string, bool) {
	lastUser := -1
	for i := len(items) - 1; i >= 0; i-- {
		if strings.TrimSpace(gjson.Get(items[i], "role").String()) == "user" {
			lastUser = i
			break
		}
	}
	if lastUser < 0 {
		return items, false
	}
	itemRaw := items[lastUser]
	item := gjson.Parse(itemRaw)
	// Skip if this user turn already has an input_image (user-uploaded).
	if content := item.Get("content"); content.IsArray() {
		for _, part := range content.Array() {
			if strings.TrimSpace(part.Get("type").String()) == "input_image" {
				return items, false
			}
		}
	}
	dataURL := fmt.Sprintf("data:%s;base64,%s", img.MIME, img.Result)
	imagePartJSON, err := sjson.Set(`{"type":"input_image"}`, "image_url", dataURL)
	if err != nil {
		return items, false
	}

	content := item.Get("content")
	var rewritten string
	switch {
	case content.Type == gjson.String:
		// Promote string content to multipart so we can attach the image.
		textPart, err := sjson.Set(`{"type":"input_text"}`, "text", content.String())
		if err != nil {
			return items, false
		}
		var contentBuf bytes.Buffer
		contentBuf.WriteByte('[')
		contentBuf.WriteString(textPart)
		contentBuf.WriteByte(',')
		contentBuf.WriteString(imagePartJSON)
		contentBuf.WriteByte(']')
		rewritten, err = sjson.SetRaw(itemRaw, "content", contentBuf.String())
		if err != nil {
			return items, false
		}
	case content.IsArray():
		rewritten, err = sjson.SetRaw(itemRaw, "content.-1", imagePartJSON)
		if err != nil {
			return items, false
		}
	default:
		var contentBuf bytes.Buffer
		contentBuf.WriteByte('[')
		contentBuf.WriteString(imagePartJSON)
		contentBuf.WriteByte(']')
		rewritten, err = sjson.SetRaw(itemRaw, "content", contentBuf.String())
		if err != nil {
			return items, false
		}
	}
	out := make([]string, len(items))
	copy(out, items)
	out[lastUser] = rewritten
	return out, true
}

// stripCodexDataURLImagesInField strips text-embedded data:image URLs inside a
// single string or multimodal content/output array field while leaving
// structured image parts (input_image / image_url) untouched. val is the value
// of field in itemRaw.
func stripCodexDataURLImagesInField(val gjson.Result, itemRaw, field string, nextPlaceholder func(alt string) string, remember func(dataURL string)) (string, bool) {
	if val.Type == gjson.String {
		if next, ok := replaceCodexDataURLImagesInText(val.String(), nextPlaceholder, remember); ok {
			if rewritten, err := sjson.Set(itemRaw, field, next); err == nil {
				return rewritten, true
			}
		}
		return itemRaw, false
	}
	if !val.IsArray() {
		return itemRaw, false
	}
	parts := val.Array()
	partRaws := make([]string, len(parts))
	partChanged := false
	partOutLen := 2
	for partIndex, part := range parts {
		partRaws[partIndex] = part.Raw
		partType := strings.TrimSpace(part.Get("type").String())
		// Only rewrite text parts. Do not touch structured input_image / image_url
		// (user uploads / vision) — those are intentional pixels, not Desktop
		// session replay of outbound markdown data URLs.
		if partType == "input_text" || partType == "output_text" || partType == "text" {
			text := part.Get("text").String()
			if next, ok := replaceCodexDataURLImagesInText(text, nextPlaceholder, remember); ok {
				if rewritten, err := sjson.Set(part.Raw, "text", next); err == nil {
					partRaws[partIndex] = rewritten
					partChanged = true
				}
			}
		}
		if partIndex > 0 {
			partOutLen++
		}
		partOutLen += len(partRaws[partIndex])
	}
	if !partChanged {
		return itemRaw, false
	}
	var buf bytes.Buffer
	buf.Grow(partOutLen)
	buf.WriteByte('[')
	for i, p := range partRaws {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.WriteString(p)
	}
	buf.WriteByte(']')
	if rewritten, err := sjson.SetRaw(itemRaw, field, buf.String()); err == nil {
		return rewritten, true
	}
	return itemRaw, false
}

// stripCodexChatHistoryDataURLImages performs the OpenAI Chat Completions
// ("messages") equivalent of stripCodexHistoryDataURLImages before request
// translation so multi-MB Desktop/Orca histories are shrunk before the
// translator allocates copies of the full payload.
func stripCodexChatHistoryDataURLImages(body []byte, edits ...*codexBodyEdits) []byte {
	if len(body) == 0 || !bytes.Contains(body, []byte("data:image/")) {
		return body
	}
	messages := gjson.Get(jsonview.String(body), "messages")
	if !messages.IsArray() {
		return body
	}
	items := messages.Array()
	itemRaws := make([]string, len(items))
	seq := 0
	var lastImage *codexHistoryImage
	remember := func(dataURL string) {
		if img, ok := parseCodexDataURLImage(dataURL); ok {
			cp := img
			lastImage = &cp
		}
	}
	nextPlaceholder := func(alt string) string {
		seq++
		alt = strings.TrimSpace(alt)
		if alt == "" {
			alt = "generated image"
		}
		return fmt.Sprintf("![%s](cliproxy-image:%d)", alt, seq)
	}
	changed := false
	for i, item := range items {
		itemRaw := item.Raw
		// Only assistant/user message history can supply a prior generated image to
		// reattach; tool outputs are stripped without reattaching.
		fields := readCodexHistoryItem(item)
		role := strings.TrimSpace(fields.role.String())
		rem := remember
		if role == "tool" {
			rem = nil
		}
		if rewritten, ok := stripCodexDataURLImagesInField(fields.content, itemRaw, "content", nextPlaceholder, rem); ok {
			itemRaw = rewritten
			changed = true
		}
		itemRaws[i] = itemRaw
	}
	reattached := false
	if lastImage != nil {
		if nextItems, ok := attachCodexChatHistoryImageToItemRaws(itemRaws, *lastImage); ok {
			itemRaws = nextItems
			changed = true
			reattached = true
		}
	}
	if !changed {
		return body
	}
	firstCodexEdits(edits).noteHistory(0, 0, seq, 0, reattached)

	return util.SetTopLevelArray(body, "messages", itemRaws)
}

func attachCodexChatHistoryImageToItemRaws(items []string, img codexHistoryImage) ([]string, bool) {
	lastUser := -1
	for i := len(items) - 1; i >= 0; i-- {
		if strings.TrimSpace(gjson.Get(items[i], "role").String()) == "user" {
			lastUser = i
			break
		}
	}
	if lastUser < 0 {
		return items, false
	}
	itemRaw := items[lastUser]
	item := gjson.Parse(itemRaw)
	if content := item.Get("content"); content.IsArray() {
		for _, part := range content.Array() {
			t := strings.TrimSpace(part.Get("type").String())
			if t == "image_url" || t == "input_image" {
				return items, false
			}
		}
	}
	dataURL := fmt.Sprintf("data:%s;base64,%s", img.MIME, img.Result)
	imagePartJSON, err := sjson.Set(`{"type":"image_url","image_url":{}}`, "image_url.url", dataURL)
	if err != nil {
		return items, false
	}
	content := item.Get("content")
	var rewritten string
	switch {
	case content.Type == gjson.String:
		textPart, err := sjson.Set(`{"type":"text"}`, "text", content.String())
		if err != nil {
			return items, false
		}
		rewritten, err = sjson.SetRaw(itemRaw, "content", "["+textPart+","+imagePartJSON+"]")
		if err != nil {
			return items, false
		}
	case content.IsArray():
		rewritten, err = sjson.SetRaw(itemRaw, "content.-1", imagePartJSON)
		if err != nil {
			return items, false
		}
	default:
		rewritten, err = sjson.SetRaw(itemRaw, "content", "["+imagePartJSON+"]")
		if err != nil {
			return items, false
		}
	}
	out := make([]string, len(items))
	copy(out, items)
	out[lastUser] = rewritten
	return out, true
}
