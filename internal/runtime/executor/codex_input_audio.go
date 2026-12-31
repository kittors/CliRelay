package executor

import (
	"bytes"

	translatorcommon "github.com/router-for-me/CLIProxyAPI/v6/internal/translator/common"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/jsonview"
	"github.com/tidwall/gjson"
)

// normalizeCodexInputAudio rewrites each input_audio part written as the OpenAI
// SDKs write one, {"input_audio":{"data","format"}}, in the shape Codex sends
// and its backend reads, {"audio_url":"data:audio/…;base64,…"}. Parts already in
// that shape, which is what Codex itself sends, stay as they came.
//
// It runs on the body about to go upstream rather than in the Responses
// translator because the websocket transport forwards the client's body without
// translating it.
func normalizeCodexInputAudio(body []byte) []byte {
	if !bytes.Contains(body, []byte(`"input_audio"`)) {
		return body
	}
	input := gjson.Get(jsonview.String(body), "input")
	if !input.IsArray() {
		return body
	}
	var out bytes.Buffer
	first, changed := true, false
	out.WriteByte('[')
	input.ForEach(func(_, item gjson.Result) bool {
		raw := item.Raw
		// A message's content, and a tool's output given as parts.
		for _, member := range []string{"content", "output"} {
			parts, ok := codexInputAudioParts(item.Get(member))
			if !ok {
				continue
			}
			raw = string(util.MutateTopLevelObject([]byte(raw), map[string][]byte{member: parts}, nil))
			changed = true
		}
		if !first {
			out.WriteByte(',')
		}
		first = false
		out.WriteString(raw)
		return true
	})
	if !changed {
		return body
	}
	out.WriteByte(']')
	return util.MutateTopLevelObject(body, map[string][]byte{"input": out.Bytes()}, nil)
}

// codexInputAudioParts rewrites the content parts of one item, or returns
// ok=false when none of them needs it.
func codexInputAudioParts(parts gjson.Result) ([]byte, bool) {
	if !parts.IsArray() {
		return nil, false
	}
	var out bytes.Buffer
	first, changed := true, false
	out.WriteByte('[')
	parts.ForEach(func(_, part gjson.Result) bool {
		raw := part.Raw
		if part.Get("type").String() == "input_audio" && part.Get("input_audio").IsObject() {
			if rewritten, ok := translatorcommon.ParseInputAudio(part).CodexInputAudioPart(); ok {
				raw, changed = rewritten, true
			}
		}
		if !first {
			out.WriteByte(',')
		}
		first = false
		out.WriteString(raw)
		return true
	})
	out.WriteByte(']')
	return out.Bytes(), changed
}
