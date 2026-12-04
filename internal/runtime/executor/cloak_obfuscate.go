package executor

import (
	"bytes"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// zeroWidthSpace is the Unicode zero-width space character used for obfuscation.
const (
	zeroWidthSpace               = "\u200B"
	maxSensitiveWordMatcherCache = 256
)

var (
	sensitiveWordMatcherMu    sync.RWMutex
	sensitiveWordMatcherCache = make(map[string]*SensitiveWordMatcher)
)

// SensitiveWordMatcher holds the compiled matcher for sensitive words.
type SensitiveWordMatcher struct {
	regex      *regexp.Regexp
	asciiFast  bool
	byFirst    [256][]string // lowercase words grouped by first lowercase byte, longest first
	firstBytes [256]bool
}

// buildSensitiveWordMatcher compiles (or returns a cached) matcher from the word list.
// Words are sorted by length (longest first) for proper matching.
func buildSensitiveWordMatcher(words []string) *SensitiveWordMatcher {
	if len(words) == 0 {
		return nil
	}

	// Filter and normalize words
	validWords := make([]string, 0, len(words))
	for _, w := range words {
		w = strings.TrimSpace(w)
		if utf8.RuneCountInString(w) >= 2 && !strings.Contains(w, zeroWidthSpace) {
			validWords = append(validWords, w)
		}
	}

	if len(validWords) == 0 {
		return nil
	}

	// Sort by length (longest first), tie-break lexically for deterministic cache keys.
	sort.Slice(validWords, func(i, j int) bool {
		if len(validWords[i]) != len(validWords[j]) {
			return len(validWords[i]) > len(validWords[j])
		}
		return validWords[i] < validWords[j]
	})

	cacheKey := strings.Join(validWords, "\x00")
	sensitiveWordMatcherMu.RLock()
	if cached, ok := sensitiveWordMatcherCache[cacheKey]; ok {
		sensitiveWordMatcherMu.RUnlock()
		return cached
	}
	sensitiveWordMatcherMu.RUnlock()

	// Escape and join
	escaped := make([]string, len(validWords))
	asciiFast := true
	for i, w := range validWords {
		escaped[i] = regexp.QuoteMeta(w)
		for j := 0; j < len(w); j++ {
			if w[j] >= utf8.RuneSelf {
				asciiFast = false
				break
			}
		}
	}

	pattern := "(?i)" + strings.Join(escaped, "|")
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil
	}

	matcher := &SensitiveWordMatcher{regex: re, asciiFast: asciiFast}
	if asciiFast {
		for _, w := range validWords {
			lw := strings.ToLower(w)
			b := lw[0]
			matcher.byFirst[b] = append(matcher.byFirst[b], lw)
			matcher.firstBytes[b] = true
			if b >= 'a' && b <= 'z' {
				matcher.firstBytes[b-('a'-'A')] = true
			}
		}
	}
	sensitiveWordMatcherMu.Lock()
	if len(sensitiveWordMatcherCache) >= maxSensitiveWordMatcherCache {
		sensitiveWordMatcherCache = make(map[string]*SensitiveWordMatcher, 32)
	}
	sensitiveWordMatcherCache[cacheKey] = matcher
	sensitiveWordMatcherMu.Unlock()
	return matcher
}

func asciiEqualFold(s, lowerWord string) bool {
	if len(s) < len(lowerWord) {
		return false
	}
	for i := 0; i < len(lowerWord); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lowerWord[i] {
			return false
		}
	}
	return true
}

// obfuscateWord inserts a zero-width space after the first grapheme.
func obfuscateWord(word string) string {
	if strings.Contains(word, zeroWidthSpace) {
		return word
	}

	// Get first rune
	r, size := utf8.DecodeRuneInString(word)
	if r == utf8.RuneError || size >= len(word) {
		return word
	}

	return string(r) + zeroWidthSpace + word[size:]
}

// obfuscateText replaces all sensitive words in the text.
func (m *SensitiveWordMatcher) obfuscateText(text string) string {
	if m == nil || m.regex == nil || len(text) < 2 {
		return text
	}
	if !m.asciiFast {
		return m.regex.ReplaceAllStringFunc(text, obfuscateWord)
	}
	var b strings.Builder
	last := 0
	for i := 0; i < len(text); {
		ch := text[i]
		if !m.firstBytes[ch] {
			i++
			continue
		}
		lb := ch
		if lb >= 'A' && lb <= 'Z' {
			lb += 'a' - 'A'
		}
		matchedLen := 0
		for _, lw := range m.byFirst[lb] {
			if asciiEqualFold(text[i:], lw) {
				matchedLen = len(lw)
				break
			}
		}
		if matchedLen == 0 {
			i++
			continue
		}
		if b.Cap() == 0 {
			b.Grow(len(text) + 16)
		}
		b.WriteString(text[last:i])
		b.WriteByte(text[i])
		b.WriteString(zeroWidthSpace)
		b.WriteString(text[i+1 : i+matchedLen])
		i += matchedLen
		last = i
	}
	if last == 0 {
		return text
	}
	b.WriteString(text[last:])
	return b.String()
}

// obfuscateSensitiveWords processes the payload and obfuscates sensitive words
// in system blocks and message content.
func obfuscateSensitiveWords(payload []byte, matcher *SensitiveWordMatcher) []byte {
	if matcher == nil || matcher.regex == nil {
		return payload
	}

	// Obfuscate in system blocks
	payload = obfuscateSystemBlocks(payload, matcher)

	// Obfuscate in messages
	payload = obfuscateMessages(payload, matcher)

	return payload
}

// obfuscateSensitiveWordsInSystemInstruction obfuscates sensitive words in an Antigravity system instruction.
func obfuscateSensitiveWordsInSystemInstruction(payload []byte, matcher *SensitiveWordMatcher) []byte {
	if matcher == nil || matcher.regex == nil {
		return payload
	}

	for _, path := range []string{"request.systemInstruction", "request.system_instruction"} {
		instruction := gjson.GetBytes(payload, path)
		if !instruction.Exists() {
			continue
		}
		if instruction.Type == gjson.String {
			text := instruction.String()
			if obfuscated := matcher.obfuscateText(text); obfuscated != text {
				payload, _ = sjson.SetBytes(payload, path, obfuscated)
			}
			continue
		}

		parts := instruction.Get("parts")
		if !parts.IsArray() {
			continue
		}
		parts.ForEach(func(key, part gjson.Result) bool {
			if part.Get("text").Type != gjson.String {
				return true
			}
			text := part.Get("text").String()
			if obfuscated := matcher.obfuscateText(text); obfuscated != text {
				payload, _ = sjson.SetBytes(payload, path+".parts."+key.String()+".text", obfuscated)
			}
			return true
		})
	}

	return payload
}

// obfuscateSystemBlocks obfuscates sensitive words in system blocks.
func obfuscateSystemBlocks(payload []byte, matcher *SensitiveWordMatcher) []byte {
	system := gjson.GetBytes(payload, "system")
	if !system.Exists() {
		return payload
	}

	if system.IsArray() {
		modified := false
		system.ForEach(func(key, value gjson.Result) bool {
			if value.Get("type").String() == "text" {
				text := value.Get("text").String()
				obfuscated := matcher.obfuscateText(text)
				if obfuscated != text {
					path := "system." + key.String() + ".text"
					payload, _ = sjson.SetBytes(payload, path, obfuscated)
					modified = true
				}
			}
			return true
		})
		if modified {
			return payload
		}
	} else if system.Type == gjson.String {
		text := system.String()
		obfuscated := matcher.obfuscateText(text)
		if obfuscated != text {
			payload, _ = sjson.SetBytes(payload, "system", obfuscated)
		}
	}

	return payload
}

type jsonBytePatch struct {
	start       int
	end         int
	replacement []byte
}

// applyJSONBytePatches splices sorted non-overlapping raw JSON string replacements
// in one O(len(payload)) pass, avoiding O(N*len(payload)) repeated sjson.SetBytes copies.
func applyJSONBytePatches(payload []byte, patches []jsonBytePatch) []byte {
	if len(patches) == 0 {
		return payload
	}
	delta := 0
	for _, p := range patches {
		delta += len(p.replacement) - (p.end - p.start)
	}
	var out bytes.Buffer
	out.Grow(len(payload) + max(delta, 0))
	cursor := 0
	for _, p := range patches {
		if p.start < cursor || p.end > len(payload) {
			return nil
		}
		out.Write(payload[cursor:p.start])
		out.Write(p.replacement)
		cursor = p.end
	}
	out.Write(payload[cursor:])
	return out.Bytes()
}

// obfuscateMessages obfuscates sensitive words in message content.
func obfuscateMessages(payload []byte, matcher *SensitiveWordMatcher) []byte {
	messages := gjson.GetBytes(payload, "messages")
	if !messages.Exists() || !messages.IsArray() {
		return payload
	}

	var patches []jsonBytePatch
	canSplice := true

	recordPatch := func(node gjson.Result, obfuscated string) {
		if !canSplice {
			return
		}
		if node.Index <= 0 || node.Index+len(node.Raw) > len(payload) {
			canSplice = false
			return
		}
		encoded, err := json.Marshal(obfuscated)
		if err != nil {
			canSplice = false
			return
		}
		patches = append(patches, jsonBytePatch{
			start:       node.Index,
			end:         node.Index + len(node.Raw),
			replacement: encoded,
		})
	}

	messages.ForEach(func(msgKey, msg gjson.Result) bool {
		content := msg.Get("content")
		if !content.Exists() {
			return true
		}

		if content.Type == gjson.String {
			text := content.String()
			if obfuscated := matcher.obfuscateText(text); obfuscated != text {
				recordPatch(content, obfuscated)
			}
		} else if content.IsArray() {
			content.ForEach(func(_, block gjson.Result) bool {
				if block.Get("type").String() == "text" {
					textNode := block.Get("text")
					text := textNode.String()
					if obfuscated := matcher.obfuscateText(text); obfuscated != text {
						recordPatch(textNode, obfuscated)
					}
				}
				return true
			})
		}
		return true
	})

	if len(patches) == 0 && canSplice {
		return payload
	}
	if canSplice {
		if spliced := applyJSONBytePatches(payload, patches); spliced != nil {
			return spliced
		}
	}

	// Fallback to path-based sjson updates if byte offsets were unavailable.
	messages.ForEach(func(msgKey, msg gjson.Result) bool {
		content := msg.Get("content")
		if !content.Exists() {
			return true
		}
		msgPath := "messages." + msgKey.String()
		if content.Type == gjson.String {
			text := content.String()
			if obfuscated := matcher.obfuscateText(text); obfuscated != text {
				payload, _ = sjson.SetBytes(payload, msgPath+".content", obfuscated)
			}
		} else if content.IsArray() {
			content.ForEach(func(blockKey, block gjson.Result) bool {
				if block.Get("type").String() == "text" {
					text := block.Get("text").String()
					if obfuscated := matcher.obfuscateText(text); obfuscated != text {
						payload, _ = sjson.SetBytes(payload, msgPath+".content."+blockKey.String()+".text", obfuscated)
					}
				}
				return true
			})
		}
		return true
	})

	return payload
}
