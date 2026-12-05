package executor

import (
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
	hasWords   bool
	byFirst    [256][]string // deduplicated lowercase words grouped by first lowercase byte, longest first
	firstBytes [256]bool
}

func (m *SensitiveWordMatcher) isEmpty() bool {
	if m == nil || !m.hasWords {
		return true
	}
	return !m.asciiFast && m.regex == nil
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

	asciiFast := true
	for _, w := range validWords {
		for j := 0; j < len(w); j++ {
			if w[j] >= utf8.RuneSelf {
				asciiFast = false
				break
			}
		}
		if !asciiFast {
			break
		}
	}

	matcher := &SensitiveWordMatcher{asciiFast: asciiFast, hasWords: true}
	if asciiFast {
		// Skip regexp.Compile completely for all-ASCII word lists; deduplicate
		// case-folded entries while preserving longest-first match priority.
		seenLower := make(map[string]struct{}, len(validWords))
		for _, w := range validWords {
			lw := strings.ToLower(w)
			if _, dup := seenLower[lw]; dup {
				continue
			}
			seenLower[lw] = struct{}{}
			b := lw[0]
			matcher.byFirst[b] = append(matcher.byFirst[b], lw)
			matcher.firstBytes[b] = true
			if b >= 'a' && b <= 'z' {
				matcher.firstBytes[b-('a'-'A')] = true
			}
		}
	} else {
		escaped := make([]string, len(validWords))
		for i, w := range validWords {
			escaped[i] = regexp.QuoteMeta(w)
		}
		pattern := "(?i)" + strings.Join(escaped, "|")
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil
		}
		matcher.regex = re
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
	if m.isEmpty() || len(text) < 2 {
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
	if matcher.isEmpty() {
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
	if matcher.isEmpty() {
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
				payload, _ = sjson.SetRawBytes(payload, path, appendJSONStringNoEscape(nil, obfuscated))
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
				payload, _ = sjson.SetRawBytes(payload, path+".parts."+key.String()+".text", appendJSONStringNoEscape(nil, obfuscated))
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
					payload, _ = sjson.SetRawBytes(payload, path, appendJSONStringNoEscape(nil, obfuscated))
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
			payload, _ = sjson.SetRawBytes(payload, "system", appendJSONStringNoEscape(nil, obfuscated))
		}
	}

	return payload
}

const hexDigits = "0123456789abcdef"

// appendJSONStringNoEscape appends s as a RFC 8259 JSON string literal matching
// encoding/json with SetEscapeHTML(false): '<', '>', and '&' stay literal while
// quotes, backslashes, control chars, U+2028/U+2029, and invalid UTF-8 bytes
// are escaped identically to the standard library.
func appendJSONStringNoEscape(dst []byte, s string) []byte {
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); {
		if b := s[i]; b < utf8.RuneSelf {
			if b >= 0x20 && b != '\\' && b != '"' {
				i++
				continue
			}
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			switch b {
			case '\\', '"':
				dst = append(dst, '\\', b)
			case '\b':
				dst = append(dst, '\\', 'b')
			case '\f':
				dst = append(dst, '\\', 'f')
			case '\n':
				dst = append(dst, '\\', 'n')
			case '\r':
				dst = append(dst, '\\', 'r')
			case '\t':
				dst = append(dst, '\\', 't')
			default:
				dst = append(dst, '\\', 'u', '0', '0', hexDigits[b>>4], hexDigits[b&0x0f])
			}
			i++
			start = i
			continue
		}
		c, size := utf8.DecodeRuneInString(s[i:])
		if c == utf8.RuneError && size == 1 {
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = append(dst, `\ufffd`...)
			i += size
			start = i
			continue
		}
		if c == '\u2028' || c == '\u2029' {
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = append(dst, '\\', 'u', '2', '0', '2', hexDigits[c&0x0f])
			i += size
			start = i
			continue
		}
		i += size
	}
	if start < len(s) {
		dst = append(dst, s[start:]...)
	}
	return append(dst, '"')
}

type jsonStringPatch struct {
	start int
	end   int
	value string
}

// applyJSONStringPatches splices sorted non-overlapping JSON string
// replacements in a single O(len(payload)) pass without intermediate encoding
// buffers or HTML escaping drift.
func applyJSONStringPatches(payload []byte, patches []jsonStringPatch) []byte {
	if len(patches) == 0 {
		return payload
	}
	extra := 0
	for _, p := range patches {
		if d := len(p.value) + 2 - (p.end - p.start); d > 0 {
			extra += d
		}
	}
	out := make([]byte, 0, len(payload)+extra)
	cursor := 0
	for _, p := range patches {
		if p.start < cursor || p.end > len(payload) {
			return payload
		}
		out = append(out, payload[cursor:p.start]...)
		out = appendJSONStringNoEscape(out, p.value)
		cursor = p.end
	}
	out = append(out, payload[cursor:]...)
	return out
}

// obfuscateMessages obfuscates sensitive words in message content.
func obfuscateMessages(payload []byte, matcher *SensitiveWordMatcher) []byte {
	messages := gjson.GetBytes(payload, "messages")
	if !messages.Exists() || !messages.IsArray() {
		return payload
	}

	var patches []jsonStringPatch
	recordPatch := func(node gjson.Result, obfuscated string) {
		if node.Index <= 0 || node.Index+len(node.Raw) > len(payload) {
			return
		}
		patches = append(patches, jsonStringPatch{
			start: node.Index,
			end:   node.Index + len(node.Raw),
			value: obfuscated,
		})
	}

	messages.ForEach(func(_, msg gjson.Result) bool {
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
					if textNode.Type != gjson.String {
						return true
					}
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

	return applyJSONStringPatches(payload, patches)
}
