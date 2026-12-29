package jsonstrict

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"testing/iotest"
)

// skipPlain looks at eight bytes at a time; it must stop where looking at one
// does.
func TestSkipPlainStopsAtTheFirstByteThatMatters(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	bytesThatMatter := []byte{'"', '\\', 0x00, 0x01, 0x1f, '\n', 0x20, 0x21, 0x5b, 0x5d, 0x7f, 0x80, 0xa2, 0xdc, 0xff}
	for range 200000 {
		data := make([]byte, rng.Intn(40))
		for i := range data {
			data[i] = 'a' + byte(rng.Intn(26))
			if rng.Intn(6) == 0 {
				data[i] = bytesThatMatter[rng.Intn(len(bytesThatMatter))]
			}
		}
		from := rng.Intn(len(data) + 1)
		want := from
		for want < len(data) && plain[data[want]] {
			want++
		}
		if got := skipPlain(data, from); got != want {
			t.Fatalf("skipPlain(%q, %d) = %d, want %d", data, from, got, want)
		}
	}
}

func TestOutlineFindsTheTopLevelMembers(t *testing.T) {
	bodies := []string{
		`{}`,
		` { } `,
		`{"model":"m"}`,
		`{"model":"m","stream":true,"n":-1.5e3,"x":null}`,
		"\n{ \"model\" : \"m\" ,\t\"input\" : [ {\"model\":\"inner\"}, [1,2] ] , \"stream\" : false }\n",
		`{"a":{"model":"inner","b":{"c":[]}},"model":{"x":[{"y":"z"}]},"":1}`,
		`{"model":"a\"b\\","MODEL":"é","\ud83d\ude00":"\u0000"}`,
		`{"image":"` + strings.Repeat("iVBORw0KGgo", 500) + `","stream":true}`,
	}
	for _, body := range bodies {
		whole, err := CheckOutline([]byte(body))
		if err != nil {
			t.Fatalf("%.80q: %v", body, err)
		}
		streamed, err := CheckReaderOutline(iotest.OneByteReader(strings.NewReader(body)))
		if err != nil {
			t.Fatalf("%.80q one byte at a time: %v", body, err)
		}
		if fmt.Sprint(whole) != fmt.Sprint(streamed) {
			t.Fatalf("%.80q: whole %v, one byte at a time %v", body, whole, streamed)
		}
		if !whole.Object || whole.Truncated {
			t.Fatalf("%.80q: %+v", body, whole)
		}
		var want map[string]json.RawMessage
		if err := json.Unmarshal([]byte(body), &want); err != nil {
			t.Fatal(err)
		}
		if len(whole.Members) != len(want) {
			t.Fatalf("%.80q: %d members, want %d", body, len(whole.Members), len(want))
		}
		for _, member := range whole.Members {
			value := bytes.TrimSpace([]byte(body[member.Start:member.End]))
			if raw, ok := want[member.Name]; !ok || !bytes.Equal(value, raw) {
				t.Fatalf("%.80q: member %q is %.80q, want %.80q", body, member.Name, value, raw)
			}
		}
	}
}

func TestOutlineOfSomethingElse(t *testing.T) {
	for _, body := range []string{`[]`, `[{"model":"m"}]`, `"model"`, `1`, `null`} {
		outline, err := CheckOutline([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if outline.Object || len(outline.Members) != 0 {
			t.Errorf("%s: %+v", body, outline)
		}
	}
	if outline, err := CheckOutline([]byte(`{"a":1,"a":2}`)); err == nil || outline != nil {
		t.Errorf("a refused body has the outline %+v, error %v", outline, err)
	}
}

func TestOutlineSaysWhenItIsNotComplete(t *testing.T) {
	for _, members := range []int{maxOutlineMembers, maxOutlineMembers + 1, 2 * maxOutlineMembers} {
		parts := make([]string, members)
		for i := range parts {
			parts[i] = fmt.Sprintf(`"m%d":[%d]`, i, i)
		}
		body := `{` + strings.Join(parts, ",") + `}`
		outline, err := CheckOutline([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if outline.Truncated != (members > maxOutlineMembers) || len(outline.Members) != maxOutlineMembers {
			t.Fatalf("%d members: truncated %v, %d kept", members, outline.Truncated, len(outline.Members))
		}
	}
}
