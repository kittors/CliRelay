package openai

import (
	"strings"
	"testing"

	"github.com/tidwall/gjson"
)

// The executor compares an expanded turn with the previous request byte by byte
// to send upstream only what is new, so expanding must not rewrite the items a
// full request brought in. Every Codex request opens with items like this one.
func TestResponsesWebsocketExpandsWithoutRewritingItems(t *testing.T) {
	exec := newWSScriptExecutor(t)
	conn := wsScriptDial(t, newWSScriptServer(t, exec, nil), nil)

	opening := `{"type":"message","role":"developer","id":"d1","content":[{"type":"input_text","text":"<permissions instructions> a && b </permissions instructions>"}]}`
	wsScriptTurn(t, conn, wsScriptCreate("["+opening+", "+wsScriptUser("u1")+"]", ""))
	wsScriptTurn(t, conn, wsScriptCreate("["+wsScriptUser("u2")+"]", `"previous_response_id":"resp_1"`))
	wsScriptTurn(t, conn, wsScriptCreate("["+wsScriptUser("u3")+"]", `"previous_response_id":"resp_2"`))

	upstream := exec.upstream(t)
	for turn, payload := range upstream {
		if got := gjson.GetBytes(payload, "input.0").Raw; got != opening {
			t.Fatalf("turn %d opens with %s, want the client's bytes %s", turn+1, got, opening)
		}
	}
	first := strings.TrimSuffix(gjson.GetBytes(upstream[0], "input").Raw, "]")
	if second := gjson.GetBytes(upstream[1], "input").Raw; !strings.HasPrefix(second, first) {
		t.Fatalf("turn 2 input %s does not continue turn 1 input %s", second, first)
	}
}

func TestMergeJSONArrayRaw(t *testing.T) {
	for _, tc := range []struct {
		name, existing, appended, want string
		fails                          bool
	}{
		{name: "both", existing: `[{"a":"<&>"}]`, appended: `[1, 2]`, want: `[{"a":"<&>"},1, 2]`},
		{name: "nothing before", existing: "", appended: `[1]`, want: `[1]`},
		{name: "empty before", existing: "[ ]", appended: `[1]`, want: `[1]`},
		{name: "nothing after", existing: ` [1] `, appended: "null", want: `[1]`},
		{name: "nothing at all", existing: "[]", appended: "[]", want: `[]`},
		{name: "not an array", existing: `[1]`, appended: `{"a":1}`, fails: true},
		{name: "cut short", existing: `[1`, appended: `[2]`, fails: true},
		{name: "two arrays", existing: `[1][2]`, appended: `[3]`, fails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := mergeJSONArrayRaw(tc.existing, tc.appended)
			if (err != nil) != tc.fails || got != tc.want {
				t.Fatalf("mergeJSONArrayRaw() = %q, %v; want %q, error %t", got, err, tc.want, tc.fails)
			}
		})
	}
}
