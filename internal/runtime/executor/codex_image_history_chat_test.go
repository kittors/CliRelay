package executor

import (
	"strings"
	"testing"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	"github.com/tidwall/gjson"
)

func TestStripCodexHistoryDataURLImagesStripsToolOutputTextAndArray(t *testing.T) {
	b64 := strings.Repeat("T", 400)
	body := []byte(`{
		"input":[
			{"type":"message","role":"user","content":[{"type":"input_text","text":"run tool"}]},
			{"type":"function_call_output","call_id":"call_1","output":"screenshot: data:image/png;base64,` + b64 + `"},
			{"type":"function_call_output","call_id":"call_2","output":[
				{"type":"input_text","text":"inline ![snap](data:image/jpeg;base64,` + b64 + `)"},
				{"type":"input_image","image_url":"data:image/png;base64,aGVsbG8="}
			]},
			{"type":"message","role":"user","content":[{"type":"input_text","text":"continue"}]}
		]
	}`)

	out := stripCodexHistoryDataURLImages(body)

	out1 := gjson.GetBytes(out, "input.1.output").String()
	if strings.Contains(out1, "base64,") || !strings.Contains(out1, "cliproxy-image:1") {
		t.Fatalf("string tool output not stripped: %q", out1)
	}
	out2Text := gjson.GetBytes(out, "input.2.output.0.text").String()
	if strings.Contains(out2Text, "base64,") || !strings.Contains(out2Text, "cliproxy-image:2") {
		t.Fatalf("array tool output text not stripped: %q", out2Text)
	}
	// Structured input_image inside tool output must remain untouched.
	if got := gjson.GetBytes(out, "input.2.output.1.image_url").String(); got != "data:image/png;base64,aGVsbG8=" {
		t.Fatalf("structured input_image altered: %q", got)
	}
	// Tool output base64 leaks must not be reattached to the latest user turn.
	if got := gjson.GetBytes(out, "input.3.content.#").Int(); got != 1 {
		t.Fatalf("latest user turn content len = %d, want 1 (must not reattach tool leak)", got)
	}
}

func TestStripCodexChatHistoryDataURLImagesStripsAndPreservesVision(t *testing.T) {
	b64 := strings.Repeat("M", 400)
	payload := []byte(`{
		"model":"gpt-5.4",
		"messages":[
			{"role":"user","content":"画只猫"},
			{"role":"assistant","content":"画好了 ![cat](data:image/png;base64,` + b64 + `)"},
			{"role":"tool","tool_call_id":"tc1","content":"leak data:image/png;base64,` + b64 + `"},
			{"role":"user","content":"把它改成蓝色"}
		]
	}`)

	req, opts := maybeStripCodexHistoryDataURLImagesOnRequest(
		cliproxyexecutor.Request{Model: "gpt-5.4", Payload: payload},
		cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI, OriginalRequest: payload},
	)
	out := req.Payload
	if string(opts.OriginalRequest) != string(out) {
		t.Fatalf("OriginalRequest not kept in lockstep with stripped Payload")
	}
	asst := gjson.GetBytes(out, "messages.1.content").String()
	if strings.Contains(asst, "base64,") || !strings.Contains(asst, "![cat](cliproxy-image:1)") {
		t.Fatalf("assistant markdown data url not stripped: %q", asst)
	}
	tool := gjson.GetBytes(out, "messages.2.content").String()
	if strings.Contains(tool, "base64,") || !strings.Contains(tool, "cliproxy-image:2") {
		t.Fatalf("tool data url not stripped: %q", tool)
	}
	// Assistant's last generated image is reattached once to the latest user turn.
	userContent := gjson.GetBytes(out, "messages.3.content")
	if !userContent.IsArray() || userContent.Get("#").Int() != 2 {
		t.Fatalf("latest user turn content = %s, want text + reattached image_url", userContent.Raw)
	}
	if got := userContent.Get("1.type").String(); got != "image_url" {
		t.Fatalf("reattached part type = %q, want image_url", got)
	}
	if !strings.Contains(userContent.Get("1.image_url.url").String(), "base64,"+b64) {
		t.Fatalf("reattached image_url missing bytes: %s", userContent.Get("1").Raw)
	}

	// Intentional user-uploaded image_url must remain untouched and prevent duplicate reattachment.
	visionPayload := []byte(`{
		"model":"gpt-5.4",
		"messages":[
			{"role":"assistant","content":"![old](data:image/png;base64,` + b64 + `)"},
			{"role":"user","content":[
				{"type":"text","text":"看看这张"},
				{"type":"image_url","image_url":{"url":"data:image/png;base64,aGVsbG8="}}
			]}
		]
	}`)
	outVision := stripCodexChatHistoryDataURLImages(visionPayload)
	if got := gjson.GetBytes(outVision, "messages.1.content.#").Int(); got != 2 {
		t.Fatalf("user vision message parts = %d, want 2 (no duplicate reattach)", got)
	}
	if got := gjson.GetBytes(outVision, "messages.1.content.1.image_url.url").String(); got != "data:image/png;base64,aGVsbG8=" {
		t.Fatalf("user vision image_url altered: %q", got)
	}
}
