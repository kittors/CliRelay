package jsonview

import (
	"testing"
	"unsafe"

	"github.com/tidwall/gjson"
)

const doc = ` {"model":"m\u0031","a":{"b":1},"a":{"b":2,"c":{"d":"x"}},"n":null,"s":"plain","e":"say \"hi\"",` +
	`"list":[{"id":7},{"id":8}],"empty":"","t":true,"num":-1.5e3,"key\u0041":"escaped","s":"second"} `

// The answers must be the ones gjson.GetBytes gives.
func TestObjectAnswersAsGJSON(t *testing.T) {
	body := []byte(doc)
	object := ParseObject(body)
	for _, path := range []string{
		"model", "a", "a.b", "a.c", "a.c.d", "a.c.missing", "a.missing", "n", "n.x", "s", "s.x", "e",
		"list", "list.1.id", "list.#.id", "empty", "t", "num", "keyA", "missing", "missing.x",
	} {
		want := gjson.GetBytes(body, path)
		for name, got := range map[string]gjson.Result{"View": object.View(path), "Get": object.Get(path)} {
			if got.Type != want.Type || got.Raw != want.Raw || got.Str != want.Str || got.Num != want.Num || got.Index != want.Index {
				t.Errorf("%s(%q) = %+v, gjson gives %+v", name, path, got, want)
			}
		}
	}
}

func TestObjectOfSomethingElse(t *testing.T) {
	for _, body := range []string{"", "null", `"text"`, `[1,{"a":2}]`, "12"} {
		if got := ParseObject([]byte(body)).View("a"); got.Exists() {
			t.Errorf("ParseObject(%q) has a member: %+v", body, got)
		}
	}
}

// Get is for values that outlive the request, so nothing in it may point into
// the body; View is for the ones that would be expensive to copy.
func TestGetCopiesAndViewDoesNot(t *testing.T) {
	body := []byte(doc)
	object := ParseObject(body)
	shared := func(s string) bool {
		start, at := uintptr(unsafe.Pointer(unsafe.SliceData(body))), uintptr(unsafe.Pointer(unsafe.StringData(s)))
		return at >= start && at < start+uintptr(len(body))
	}
	for _, path := range []string{"s", "a", "list"} {
		if got := object.Get(path); shared(got.Raw) || got.Str != "" && shared(got.Str) {
			t.Errorf("Get(%q) shares the body's memory", path)
		}
		if got := object.View(path); !shared(got.Raw) {
			t.Errorf("View(%q) copied the value", path)
		}
	}
}
