package util

import (
	"strings"
	"testing"

	"github.com/tidwall/gjson"
)

func TestMutateTopLevelObject_SetDeletePreserve(t *testing.T) {
	src := []byte(`{"model":"gpt","input":[{"role":"user"}],"user":"u","temperature":0.2}`)
	out := MutateTopLevelObject(src, map[string][]byte{
		"stream":              []byte("true"),
		"store":               []byte("false"),
		"parallel_tool_calls": []byte("true"),
		"include":             []byte(`["reasoning.encrypted_content"]`),
	}, []string{"user", "temperature", "max_output_tokens"})

	if gjson.GetBytes(out, "model").String() != "gpt" {
		t.Fatalf("model lost: %s", out)
	}
	if !gjson.GetBytes(out, "stream").Bool() {
		t.Fatalf("stream not set: %s", out)
	}
	if gjson.GetBytes(out, "store").Bool() {
		t.Fatalf("store not false: %s", out)
	}
	if gjson.GetBytes(out, "user").Exists() || gjson.GetBytes(out, "temperature").Exists() {
		t.Fatalf("deleted keys remain: %s", out)
	}
	if got := gjson.GetBytes(out, "input.0.role").String(); got != "user" {
		t.Fatalf("input corrupted: %s", out)
	}
	if got := gjson.GetBytes(out, "include.0").String(); got != "reasoning.encrypted_content" {
		t.Fatalf("include wrong: %s", out)
	}
}

func TestMutateTopLevelObject_ReplaceExisting(t *testing.T) {
	src := []byte(`{"stream":false,"input":[1,2,3]}`)
	out := MutateTopLevelObject(src, map[string][]byte{
		"stream": []byte("true"),
		"input":  []byte(`[{"role":"developer"}]`),
	}, nil)
	if !gjson.GetBytes(out, "stream").Bool() {
		t.Fatalf("stream: %s", out)
	}
	if got := gjson.GetBytes(out, "input.0.role").String(); got != "developer" {
		t.Fatalf("input: %s", out)
	}
}

// A body that needs no change is handed back as it is: copying a conversation of
// tens of megabytes to get the same bytes is what this function is there to avoid.
func TestMutateTopLevelObject_ReturnsAnUnchangedBody(t *testing.T) {
	compact := []byte(`{"model":"gpt","input":[{"role":"user","content":"a b"}],"n":1.0}`)
	if out := MutateTopLevelObject(compact, nil, []string{"max_tokens"}); &out[0] != &compact[0] || len(out) != len(compact) {
		t.Fatalf("an unchanged body was copied: %s", out)
	}
	for name, tc := range map[string]struct{ src, want string }{
		"spaces between members": {`{"a": 1,"b":2}`, `{"a":1,"b":2}`},
		"spaces inside a value":  {`{"a":[1, 2] }`, `{"a":[1, 2]}`},
		"an escaped name":        {`{"\u0061":1}`, `{"a":1}`},
		"a name HTML escapes":    {`{"a<b":1}`, `{"a\u003cb":1}`},
		"spaces around the body": {" {\"a\":1}\n", `{"a":1}`},
		"no members":             {`{ }`, `{}`},
	} {
		if out := MutateTopLevelObject([]byte(tc.src), nil, []string{"x"}); string(out) != tc.want {
			t.Errorf("%s: MutateTopLevelObject(%s) = %s, want %s", name, tc.src, out, tc.want)
		}
	}
}

func TestMutateTopLevelObject_SetReplacesInPlace(t *testing.T) {
	src := []byte(`{"a":1,"b":{"c":2},"d":3}`)
	out := MutateTopLevelObject(src, map[string][]byte{"b": []byte(`"x"`), "e": nil}, []string{"d", "e"})
	if got, want := string(out), `{"a":1,"b":"x"}`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if got, want := string(MutateTopLevelObject(src, map[string][]byte{"a": nil}, nil)), `{"a":null,"b":{"c":2},"d":3}`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if string(src) != `{"a":1,"b":{"c":2},"d":3}` {
		t.Fatalf("the source was modified: %s", src)
	}
}

func TestSetTopLevelArray(t *testing.T) {
	elements := [][]string{nil, {`1`}, {`{"a":[1,2]}`, `"x"`, `null`}}
	for _, src := range []string{`{}`, `{"input":[1,2],"model":"m"}`, `{"model":"m","input":"text","x":{"input":3}}`, `{"model":"m"}`, `[1]`} {
		for _, list := range elements {
			want := MutateTopLevelObject([]byte(src), map[string][]byte{"input": []byte(`[` + strings.Join(list, ",") + `]`)}, nil)
			if got := SetTopLevelArray([]byte(src), "input", list); string(got) != string(want) {
				t.Errorf("SetTopLevelArray(%s, %v) = %s, want %s", src, list, got, want)
			}
		}
	}
}
