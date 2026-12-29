package util

import (
	"bytes"
	"encoding/json"

	"github.com/router-for-me/CLIProxyAPI/v6/sdk/jsonview"
	"github.com/tidwall/gjson"
)

// MutateTopLevelObject rewrites a JSON object in one pass: apply top-level sets and deletes.
// values in set must be raw JSON (e.g. true, "x", [1], {...}).
// Nested paths are not supported; callers should mutate nested fragments first.
//
// This avoids N full-document copies from repeated sjson.Set/Delete on large bodies.
// When the rewrite would give back src byte for byte, src itself is returned, so
// the result shares its memory; neither may be modified afterwards.
func MutateTopLevelObject(src []byte, set map[string][]byte, del []string) []byte {
	values := make(map[string]memberValue, len(set))
	for name, raw := range set {
		values[name] = memberValue{raw: jsonview.String(raw)}
	}
	return mutateTopLevelObject(src, values, del)
}

// SetTopLevelArray is MutateTopLevelObject setting the member name to the array
// of elements, each raw JSON. The elements go straight into the result: joined
// into an array first, a conversation would be copied twice.
func SetTopLevelArray(src []byte, name string, elements []string) []byte {
	return mutateTopLevelObject(src, map[string]memberValue{name: {elements: elements, array: true}}, nil)
}

// memberValue is the value a member is set to: raw, or the array of elements.
type memberValue struct {
	raw      string
	elements []string
	array    bool
}

func (v memberValue) size() int {
	if !v.array {
		return len(v.raw)
	}
	size := len(`[]`) + max(0, len(v.elements)-1)
	for _, element := range v.elements {
		size += len(element)
	}
	return size
}

func (v memberValue) appendTo(out []byte) []byte {
	if !v.array {
		return append(out, v.raw...)
	}
	out = append(out, '[')
	for i, element := range v.elements {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, element...)
	}
	return append(out, ']')
}

func mutateTopLevelObject(src []byte, set map[string]memberValue, del []string) []byte {
	src = bytes.TrimSpace(src)
	if len(src) == 0 {
		src = []byte(`{}`)
	}
	root := jsonview.Parse(src)
	if !root.IsObject() {
		return src
	}

	delSet := make(map[string]struct{}, len(del))
	for _, k := range del {
		if k != "" {
			delSet[k] = struct{}{}
		}
	}
	pending := make(map[string]memberValue, len(set))
	for k, v := range set {
		if k == "" {
			continue
		}
		pending[k] = v
	}

	// The members are listed first and written once their size is known. The
	// values stay where they are in src until then: one of them is the whole
	// conversation.
	type pair struct {
		key   []byte
		value memberValue
	}
	pairs := make([]pair, 0, 24)
	size := len(`{}`)
	addPair := func(key string, value memberValue) {
		if !value.array && value.raw == "" {
			value.raw = "null"
		}
		keyJSON, err := json.Marshal(key)
		if err != nil {
			return
		}
		if len(pairs) > 0 {
			size++
		}
		pairs = append(pairs, pair{key: keyJSON, value: value})
		size += len(keyJSON) + len(`:`) + value.size()
	}

	same := true
	root.ForEach(func(key, value gjson.Result) bool {
		k := key.String()
		if _, drop := delSet[k]; drop {
			delete(pending, k)
			same = false
			return true
		}
		if value, ok := pending[k]; ok {
			addPair(k, value)
			delete(pending, k)
			same = false
			return true
		}
		addPair(k, memberValue{raw: value.Raw})
		same = same && string(pairs[len(pairs)-1].key) == key.Raw
		return true
	})
	for k, value := range pending {
		if _, drop := delSet[k]; drop {
			continue
		}
		addPair(k, value)
		same = false
	}
	// Every member would be written as it stands in src, in the same order. If
	// that also takes as many bytes as src has, there is nothing between them,
	// and the result is src.
	if same && size == len(src) {
		return src[:len(src):len(src)]
	}

	out := make([]byte, 0, size)
	out = append(out, '{')
	for i, p := range pairs {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, p.key...)
		out = append(out, ':')
		out = p.value.appendTo(out)
	}
	return append(out, '}')
}

// JSONString returns a JSON string literal for s.
func JSONString(s string) []byte {
	b, err := json.Marshal(s)
	if err != nil {
		return []byte(`""`)
	}
	return b
}

// JSONBool returns raw JSON true/false.
func JSONBool(v bool) []byte {
	if v {
		return []byte("true")
	}
	return []byte("false")
}
