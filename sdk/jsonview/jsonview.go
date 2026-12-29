// Package jsonview reads a large JSON request body without going over it again
// for every question asked about it.
//
// A coding conversation with screenshots is tens of megabytes, nearly all of it
// base64 inside one member ("messages" or "input"). gjson.GetBytes answers one
// question at a time: each call walks the body up to the member it wants, and
// all of it when the member is missing, and then copies what it found. The
// relay asks some eighty such questions before a turn goes upstream, which on
// 2026-12-30 took seven seconds of a 57 MB conversation.
//
// ParseObject walks the body once and remembers where the top-level members
// are; everything after that is a lookup in a short list.
//
// The answers are those gjson gives: the first of two members that share a name
// wins, and a dotted path that is missing from the first is looked for in the
// next. The body must be valid JSON; the gateway refuses anything else before
// it gets this far (sdk/jsonstrict).
package jsonview

import (
	"strings"
	"unsafe"

	"github.com/tidwall/gjson"
)

// String returns body as a string that shares its memory instead of copying it.
// The body must not be modified while the string, or anything cut out of it, is
// in use; request bodies in the relay never are.
func String(body []byte) string {
	return unsafe.String(unsafe.SliceData(body), len(body))
}

// Parse is gjson.ParseBytes without the copy it makes of the whole body. The
// result shares the body's memory (see String).
func Parse(body []byte) gjson.Result {
	return gjson.Parse(String(body))
}

// Object is the top level of a JSON object.
type Object struct {
	members []member
}

type member struct {
	name  string
	value gjson.Result
}

// ParseObject reads the top level of body. A body that is not an object gives
// an Object without members.
func ParseObject(body []byte) Object {
	return ObjectOf(Parse(body))
}

// ObjectOf reads the members of a value that is already parsed.
func ObjectOf(value gjson.Result) Object {
	var o Object
	if !value.IsObject() {
		return o
	}
	o.members = make([]member, 0, 24)
	value.ForEach(func(key, value gjson.Result) bool {
		o.members = append(o.members, member{name: key.Str, value: value})
		return true
	})
	return o
}

// View returns the value at path, a member name or names joined with dots. No
// other gjson path syntax is understood in the first name. The result shares the
// body's memory: a caller that keeps it, or a string cut out of it, beyond the
// request keeps the whole body alive. Use Get for a value that is stored.
func (o Object) View(path string) gjson.Result {
	name, rest, nested := strings.Cut(path, ".")
	for i := range o.members {
		if o.members[i].name != name {
			continue
		}
		if !nested {
			return o.members[i].value
		}
		if value := o.members[i].value; value.Type == gjson.JSON {
			if found := value.Get(rest); found.Exists() {
				return found
			}
		}
	}
	return gjson.Result{}
}

// Get is View with the value copied out of the body, as gjson.GetBytes does.
func (o Object) Get(path string) gjson.Result {
	found := o.View(path)
	raw := strings.Clone(found.Raw)
	if len(found.Str) == len(raw)-2 && raw[1:len(raw)-1] == found.Str {
		found.Str = raw[1 : len(raw)-1]
	} else {
		found.Str = strings.Clone(found.Str)
	}
	found.Raw = raw
	return found
}
