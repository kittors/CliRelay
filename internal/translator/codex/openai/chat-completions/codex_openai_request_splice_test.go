package chat_completions

import (
	"bytes"
	"strings"
	"testing"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// The envelope is written around the history in its own buffer. What comes out
// is what setting the history in the envelope gives, also for an envelope that
// does not fit in the room left for it.
func TestSpliceInputWritesTheEnvelopeAroundTheHistory(t *testing.T) {
	histories := []string{`[]`, `[{"type":"message","role":"user"}]`, `[` + strings.Repeat(`{"a":"b"},`, 5000) + `1]`}
	for _, history := range histories {
		for _, name := range []int{0, 10, envelopeRoom - 40, envelopeRoom - 20, envelopeRoom, 3 * envelopeRoom} {
			for _, envelope := range []string{
				`{"model":"` + strings.Repeat("m", name) + `","input":[],"store":false}`,
				`{"input":[],"model":"` + strings.Repeat("m", name) + `"}`,
				`{"model":"` + strings.Repeat("m", name) + `"}`,
			} {
				var buf bytes.Buffer
				buf.Write(make([]byte, envelopeRoom))
				buf.WriteString(history)
				want, err := sjson.SetRawBytes([]byte(envelope), "input", []byte(history))
				if err != nil {
					t.Fatal(err)
				}
				if got := spliceInput(envelope, &buf); !bytes.Equal(got, want) {
					t.Fatalf("envelope of %d bytes, history of %d: got %.120s, want %.120s", len(envelope), len(history), got, want)
				}
			}
		}
	}
}

func TestAnOverlongModelNameSurvivesTheTranslation(t *testing.T) {
	model := strings.Repeat("m", 2*envelopeRoom)
	body := ConvertOpenAIRequestToCodex(model, []byte(`{"messages":[{"role":"user","content":"hi"}]}`), true)
	if !gjson.ValidBytes(body) || gjson.GetBytes(body, "model").String() != model || gjson.GetBytes(body, "input.0.content.0.text").String() != "hi" {
		t.Fatalf("translated to %.200s", body)
	}
}
