package gjson

import (
	"bytes"
	"encoding/binary"
	"strings"
)

// The helpers in this file are the only code added to upstream gjson v1.18.0;
// see README.CliRelay.md. They answer "how far does this string run" for the
// loops in gjson.go, which otherwise read strings one byte at a time. A
// conversation with screenshots is almost entirely a few very long base64
// strings, and every lookup in such a request steps over all of them.
//
// None of them changes what a loop accepts or returns: each gives back the
// index of the byte the loop would have stopped at, or a position before it.

const (
	// scanAhead is how many bytes the callers read one by one before the
	// vectorized search takes over. Keys and short values end within it, so
	// they do not pay for the call.
	scanAhead = 32
	// A search for two different bytes runs in windows that double from
	// scanWindowMin to scanWindowMax. Without them, an escape near the start
	// of a long string would still cost a search for the quote at its far end.
	scanWindowMin = 64
	scanWindowMax = 64 << 10
)

// nextQuote returns the index of the first '"' at or after i, or len(json).
func nextQuote(json string, i int) int {
	for end := min(i+scanAhead, len(json)); i < end; i++ {
		if json[i] == '"' {
			return i
		}
	}
	if i >= len(json) {
		return len(json)
	}
	if n := strings.IndexByte(json[i:], '"'); n >= 0 {
		return i + n
	}
	return len(json)
}

// nextQuoteOrEscape returns the index of the first '"' or '\\' at or after i,
// or len(json).
func nextQuoteOrEscape(json string, i int) int {
	for end := min(i+scanAhead, len(json)); i < end; i++ {
		if json[i] == '"' || json[i] == '\\' {
			return i
		}
	}
	for size := scanWindowMin; i < len(json); size = min(size*2, scanWindowMax) {
		window := json[i:min(i+size, len(json))]
		plain := window
		if n := strings.IndexByte(plain, '"'); n >= 0 {
			plain = plain[:n]
		}
		if n := strings.IndexByte(plain, '\\'); n >= 0 {
			plain = plain[:n]
		}
		i += len(plain)
		if len(plain) < len(window) {
			return i
		}
	}
	return len(json)
}

// skipPlain returns an index at or after i that every byte before it is one
// validstring steps over: not a '"', a '\\' or a control character. It may stop
// early; the caller still looks at the byte it returns.
func skipPlain(data []byte, i int) int {
	for size := scanWindowMin; i < len(data); size = min(size*2, scanWindowMax) {
		window := data[i:min(i+size, len(data))]
		plain := window
		if n := bytes.IndexByte(plain, '"'); n >= 0 {
			plain = plain[:n]
		}
		if n := bytes.IndexByte(plain, '\\'); n >= 0 {
			plain = plain[:n]
		}
		if hasControl(plain) {
			return i
		}
		i += len(plain)
		if len(plain) < len(window) {
			return i
		}
	}
	return i
}

// hasControl reports whether data holds a byte below ' '.
func hasControl(data []byte) bool {
	// For a byte b, (b-0x20)&^b has its top bit set exactly when b < 0x20. A
	// borrow can only leak out of a byte that is itself below 0x20, so eight
	// bytes at a time give the right answer for "is there any".
	const (
		spaces = 0x2020202020202020
		tops   = 0x8080808080808080
	)
	for len(data) >= 32 {
		a := binary.LittleEndian.Uint64(data)
		b := binary.LittleEndian.Uint64(data[8:])
		c := binary.LittleEndian.Uint64(data[16:])
		d := binary.LittleEndian.Uint64(data[24:])
		if ((a-spaces)&^a|(b-spaces)&^b|(c-spaces)&^c|(d-spaces)&^d)&tops != 0 {
			return true
		}
		data = data[32:]
	}
	for _, b := range data {
		if b < ' ' {
			return true
		}
	}
	return false
}
