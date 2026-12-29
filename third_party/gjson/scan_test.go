package gjson

import (
	"encoding/json"
	"math/rand"
	"strings"
	"testing"
)

// scanCases are strings around every length at which the helpers in scan.go
// change how they look, with a byte that stops them at every place that matters.
func scanCases(t *testing.T, check func(data string, from int)) {
	t.Helper()
	rng := rand.New(rand.NewSource(1))
	lengths := []int{0, 1, 7, 8, 9, 31, 32, 33, 63, 64, 65, 95, 96, 97, 160, 224, 225, 500, scanWindowMax, 2*scanWindowMax + 40}
	stops := []byte{'"', '\\', 0x00, 0x1f, '\n', 0x20, 0x7f, 0x80, 0xff}
	for _, n := range lengths {
		data := make([]byte, n)
		for i := range data {
			data[i] = byte(' ' + 1 + rng.Intn(90))
			if data[i] == '"' || data[i] == '\\' {
				data[i] = 'A'
			}
		}
		check(string(data), 0)
		places := make([]int, 0, 80)
		for i := range min(n, 70) {
			places = append(places, i, n-1-i)
		}
		for range 10 {
			if n > 0 {
				places = append(places, rng.Intn(n))
			}
		}
		for _, at := range places {
			stop := stops[rng.Intn(len(stops))]
			cut := append([]byte(nil), data...)
			cut[at] = stop
			// a second one behind it, which must not be found first
			cut[at+rng.Intn(n-at)] = stops[rng.Intn(len(stops))]
			for _, from := range []int{0, min(n, 3), at, rng.Intn(n + 1)} {
				check(string(cut), from)
			}
		}
	}
}

// byteWise is what the loops of gjson.go do: one byte after the other up to
// the first that stop accepts.
func byteWise(data string, from int, stop func(byte) bool) int {
	for ; from < len(data); from++ {
		if stop(data[from]) {
			return from
		}
	}
	return from
}

func TestScansStopWhereReadingByteByByteDoes(t *testing.T) {
	scanCases(t, func(data string, from int) {
		quote := byteWise(data, from, func(b byte) bool { return b == '"' })
		if got := nextQuote(data, from); got != quote {
			t.Fatalf("nextQuote(%d bytes, %d) = %d, want %d", len(data), from, got, quote)
		}
		escape := byteWise(data, from, func(b byte) bool { return b == '"' || b == '\\' })
		if got := nextQuoteOrEscape(data, from); got != escape {
			t.Fatalf("nextQuoteOrEscape(%d bytes, %d) = %d, want %d", len(data), from, got, escape)
		}
		control := byteWise(data, from, func(b byte) bool { return b < ' ' })
		if got := hasControl([]byte(data[from:])); got != (control < len(data)) {
			t.Fatalf("hasControl(%d bytes from %d) = %v, first at %d", len(data), from, got, control)
		}
		special := min(escape, control)
		got := skipPlain([]byte(data), from)
		if got < from || got > special {
			t.Fatalf("skipPlain(%d bytes, %d) = %d, past the byte at %d", len(data), from, got, special)
		}
		if control >= escape && got != special {
			t.Fatalf("skipPlain(%d bytes, %d) = %d, want %d", len(data), from, got, special)
		}
	})
}

// A value behind a long string is found, and the string comes back whole, for
// every place an escape can be in it.
func TestLongStringsAreReadAsEncodingJSONReadsThem(t *testing.T) {
	scanCases(t, func(data string, from int) {
		if from != 0 {
			return
		}
		quoted, err := json.Marshal(strings.ToValidUTF8(data, "?"))
		if err != nil {
			t.Fatal(err)
		}
		doc := `{"a":[{"s":` + string(quoted) + `}],"b":` + string(quoted) + `,"model":"m"}`
		if !Valid(doc) {
			t.Fatalf("refused %d bytes", len(doc))
		}
		var want struct {
			A     []struct{ S string }
			B     string
			Model string
		}
		if err := json.Unmarshal([]byte(doc), &want); err != nil {
			t.Fatal(err)
		}
		if got := Get(doc, "a.0.s").String(); got != want.A[0].S {
			t.Fatalf("nested string of %d bytes differs", len(data))
		}
		if got := Get(doc, "b"); got.String() != want.B || got.Raw != string(quoted) {
			t.Fatalf("string of %d bytes differs", len(data))
		}
		if got := Get(doc, "model").String(); got != "m" {
			t.Fatalf("model after %d bytes = %q", len(doc), got)
		}
		if raw := `{"s":"` + data + `"}`; Valid(raw) != json.Valid([]byte(raw)) {
			t.Fatalf("Valid disagrees with encoding/json about %d bytes", len(raw))
		}
	})
}
