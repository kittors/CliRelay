package responses

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/translator/gemini/common"
	"github.com/tidwall/gjson"
)

var (
	// Real Gemini Vertex/AI Studio signature from gemini_openai-responses_response_test.go
	// (double-base64 wrapped protobuf starting with 0x12).
	testGeminiDoubleB64Sig = "RXE0RENrZ0lDeEFDR0FJcVFOZDdjUzlleGFuRktRdFcvSzNyZ2MvWDNCcDQ4RmxSbGxOWUlOVU5kR1l1UHMrMGdkMVp0Vkg3ekdKU0g4YVljc2JjN3lNK0FrdGpTNUdqamI4T3Z0VVNETzdQd3pmcFhUOGl3U3hXUEJvTVFRQ09mWTFyMEtTWGZxUUlJakFqdmFGWk83RW1XRlBKckJVOVpkYzdDKw=="
	// Gemini thought signature starting with protobuf field 1 (0x0a).
	testGeminiField1Sig = "CiQBjz1rX5mS3o8pQ0Zx7oRmqf3t0V2c1k8s9Hn6Gq0Yw1y2u3i4o5p6a7s8d9f0g1h2j3k4l5z6x7c8v9b0"
	// Claude current ("CAIS...", 0x08), classic (0x12), and redacted signatures.
	testClaudeCAISSig    = base64.StdEncoding.EncodeToString(append([]byte{0x08, 0x02, 0x12}, []byte(strings.Repeat("claude-signature-body-", 6))...))
	testClaudeClassicSig = "EqQBCkYIAxgCKkD5mZ7kZ9vQ1Zx7oRmqf3t0V2c1k8s9Hn6Gq0Yw1y2u3i4o5p6a7s8d9f0g1h2j3k4l5z6x7c8v9b0"
	testClaudeRedacted   = "claude-redacted-thinking:EmwKAhgBEgxmb29iYXI="
	// OpenAI/Codex Fernet reasoning ciphertext.
	testGPTFernetSig = "gAAAAABpAbCdEfGhIjKlMnOpQrStUvWxYz0123456789_-abcdefghijklmnopqrstuvwxyzAAAA"
)

func buildReasoningRequest(model, summary, encrypted string) []byte {
	summaryJSON := "[]"
	if summary != "" {
		summaryJSON = fmt.Sprintf(`[{"type":"summary_text","text":%q}]`, summary)
	}
	return []byte(fmt.Sprintf(`{"model":%q,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]},{"type":"reasoning","summary":%s,"encrypted_content":%q}]}`, model, summaryJSON, encrypted))
}

func TestConvertOpenAIResponsesRequestToGemini_ThoughtSignatureValidation(t *testing.T) {
	cases := []struct {
		name        string
		model       string
		summary     string
		encrypted   string
		wantKept    bool
		wantSig     string
		wantAbsent  bool
	}{
		{
			name:      "gemini double-base64 signature preserved",
			model:     "gemini-3-pro-preview",
			summary:   "gemini thought",
			encrypted: testGeminiDoubleB64Sig,
			wantKept:  true,
			wantSig:   testGeminiDoubleB64Sig,
		},
		{
			name:      "gemini field-1 signature preserved",
			model:     "gemini-3-pro-preview",
			summary:   "gemini thought",
			encrypted: testGeminiField1Sig,
			wantKept:  true,
			wantSig:   testGeminiField1Sig,
		},
		{
			name:      "gemini prefixed signature stripped and preserved",
			model:     "gemini-3-pro-preview",
			summary:   "gemini thought",
			encrypted: "gemini#" + testGeminiField1Sig,
			wantKept:  true,
			wantSig:   testGeminiField1Sig,
		},
		{
			name:      "gemini skip sentinel preserved",
			model:     "my-proxy-alias",
			summary:   "gemini thought",
			encrypted: common.SkipThoughtSignatureSentinel,
			wantKept:  true,
			wantSig:   common.SkipThoughtSignatureSentinel,
		},
		{
			name:      "gemini signature without summary kept",
			model:     "my-proxy-alias",
			summary:   "",
			encrypted: testGeminiField1Sig,
			wantKept:  true,
			wantSig:   testGeminiField1Sig,
		},
		{
			name:       "claude CAIS signature replaced with sentinel",
			model:      "gemini-3-pro-preview",
			summary:    "claude thought",
			encrypted:  testClaudeCAISSig,
			wantKept:   true,
			wantSig:    common.SkipThoughtSignatureSentinel,
			wantAbsent: true,
		},
		{
			name:       "claude classic 0x12 signature replaced with sentinel",
			model:      "gemini-3-pro-preview",
			summary:    "claude thought",
			encrypted:  testClaudeClassicSig,
			wantKept:   true,
			wantSig:    common.SkipThoughtSignatureSentinel,
			wantAbsent: true,
		},
		{
			name:       "claude redacted thinking replaced with sentinel",
			model:      "gemini-3-pro-preview",
			summary:    "claude redacted",
			encrypted:  testClaudeRedacted,
			wantKept:   true,
			wantSig:    common.SkipThoughtSignatureSentinel,
			wantAbsent: true,
		},
		{
			name:       "claude prefixed gemini signature rejected",
			model:      "gemini-3-pro-preview",
			summary:    "claude prefixed",
			encrypted:  "claude#" + testGeminiField1Sig,
			wantKept:   true,
			wantSig:    common.SkipThoughtSignatureSentinel,
			wantAbsent: true,
		},
		{
			name:       "gpt fernet ciphertext replaced with sentinel",
			model:      "gemini-3-pro-preview",
			summary:    "gpt thought",
			encrypted:  testGPTFernetSig,
			wantKept:   true,
			wantSig:    common.SkipThoughtSignatureSentinel,
			wantAbsent: true,
		},
		{
			name:       "gpt prefixed gemini signature rejected",
			model:      "gemini-3-pro-preview",
			summary:    "gpt prefixed",
			encrypted:  "gpt#" + testGeminiField1Sig,
			wantKept:   true,
			wantSig:    common.SkipThoughtSignatureSentinel,
			wantAbsent: true,
		},
		{
			name:       "garbled non-base64 replaced with sentinel",
			model:      "gemini-3-pro-preview",
			summary:    "garbled thought",
			encrypted:  "!!!not-base64-garbled-signature-longer-than-fifty-chars!!!",
			wantKept:   true,
			wantSig:    common.SkipThoughtSignatureSentinel,
			wantAbsent: true,
		},
		{
			name:       "repeated E garbage replaced with sentinel",
			model:      "gemini-3-pro-preview",
			summary:    "garbage E",
			encrypted:  strings.Repeat("E", 120),
			wantKept:   true,
			wantSig:    common.SkipThoughtSignatureSentinel,
			wantAbsent: true,
		},
		{
			name:       "foreign signature with empty summary dropped",
			model:      "gemini-3-pro-preview",
			summary:    "",
			encrypted:  testGPTFernetSig,
			wantKept:   false,
			wantAbsent: true,
		},
		{
			name:       "garbled signature with empty summary dropped",
			model:      "gemini-3-pro-preview",
			summary:    "",
			encrypted:  "short-bad",
			wantKept:   false,
			wantAbsent: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := string(ConvertOpenAIResponsesRequestToGemini(tc.model, buildReasoningRequest(tc.model, tc.summary, tc.encrypted), true))
			if tc.wantAbsent && strings.Contains(got, tc.encrypted) {
				t.Fatalf("foreign/invalid signature %q leaked into output: %s", tc.encrypted, got)
			}
			var thoughts []gjson.Result
			gjson.Get(got, "contents").ForEach(func(_, content gjson.Result) bool {
				content.Get("parts").ForEach(func(_, part gjson.Result) bool {
					if part.Get("thought").Bool() {
						thoughts = append(thoughts, part)
					}
					return true
				})
				return true
			})
			if !tc.wantKept {
				if len(thoughts) != 0 {
					t.Fatalf("expected thought part to be dropped, got %d: %s", len(thoughts), got)
				}
				return
			}
			if len(thoughts) != 1 {
				t.Fatalf("expected 1 thought part, got %d: %s", len(thoughts), got)
			}
			if gotSig := thoughts[0].Get("thoughtSignature").String(); gotSig != tc.wantSig {
				t.Fatalf("thoughtSignature = %q, want %q; full=%s", gotSig, tc.wantSig, got)
			}
		})
	}
}

func TestConvertOpenAIResponsesRequestToGemini_MultiTurnThoughtAndFunctionCall(t *testing.T) {
	req := []byte(fmt.Sprintf(`{
		"model": "gemini-3-pro-preview",
		"input": [
			{"type":"message","role":"user","content":[{"type":"input_text","text":"check files and summarize"}]},
			{"type":"reasoning","summary":[{"type":"summary_text","text":"plan step 1"}],"encrypted_content":%q},
			{"type":"function_call","name":"list_files","call_id":"call_1","arguments":"{\"path\":\".\"}"},
			{"type":"function_call_output","call_id":"call_1","output":"{\"files\":[\"a.go\"]}"},
			{"type":"reasoning","summary":[{"type":"summary_text","text":"switch from claude"}],"encrypted_content":%q},
			{"type":"function_call","name":"read_file","call_id":"call_2","arguments":"{\"path\":\"a.go\"}"},
			{"type":"function_call_output","call_id":"call_2","output":"package main"},
			{"type":"reasoning","summary":[],"encrypted_content":%q},
			{"type":"function_call","name":"finish","call_id":"call_3","arguments":"{}"},
			{"type":"function_call_output","call_id":"call_3","output":"ok"},
			{"type":"reasoning","summary":[{"type":"summary_text","text":"trailing thought"}],"encrypted_content":%q}
		]
	}`, testGeminiDoubleB64Sig, testClaudeCAISSig, testGPTFernetSig, testGeminiField1Sig))

	got := string(ConvertOpenAIResponsesRequestToGemini("gemini-3-pro-preview", req, true))
	if strings.Contains(got, testClaudeCAISSig) || strings.Contains(got, testGPTFernetSig) {
		t.Fatalf("foreign signature leaked into multi-turn output: %s", got)
	}

	contents := gjson.Get(got, "contents").Array()
	if len(contents) != 8 {
		t.Fatalf("contents length = %d, want 8 (user, model[thought+fc1], func[fr1], model[thought+fc2], func[fr2], model[fc3], func[fr3], model[thought]); got=%s", len(contents), got)
	}

	// Turn 1: Gemini thought + function_call share one model turn.
	if contents[1].Get("role").String() != "model" || contents[1].Get("parts.#").Int() != 2 {
		t.Fatalf("turn 1 should merge thought + functionCall into one model content, got: %s", contents[1].Raw)
	}
	if !contents[1].Get("parts.0.thought").Bool() || contents[1].Get("parts.0.thoughtSignature").String() != testGeminiDoubleB64Sig {
		t.Fatalf("turn 1 part 0 unexpected: %s", contents[1].Get("parts.0").Raw)
	}
	if contents[1].Get("parts.1.functionCall.name").String() != "list_files" {
		t.Fatalf("turn 1 part 1 unexpected: %s", contents[1].Get("parts.1").Raw)
	}
	if contents[2].Get("role").String() != "function" || contents[2].Get("parts.0.functionResponse.id").String() != "call_1" {
		t.Fatalf("turn 2 unexpected functionResponse: %s", contents[2].Raw)
	}

	// Turn 2: Claude thought sanitized with sentinel + merged with function_call.
	if contents[3].Get("role").String() != "model" || contents[3].Get("parts.#").Int() != 2 {
		t.Fatalf("turn 3 should merge sanitized thought + functionCall, got: %s", contents[3].Raw)
	}
	if contents[3].Get("parts.0.thoughtSignature").String() != common.SkipThoughtSignatureSentinel {
		t.Fatalf("turn 3 part 0 signature unexpected: %s", contents[3].Get("parts.0").Raw)
	}
	if contents[3].Get("parts.1.functionCall.name").String() != "read_file" {
		t.Fatalf("turn 3 part 1 unexpected: %s", contents[3].Get("parts.1").Raw)
	}
	if contents[4].Get("role").String() != "function" || contents[4].Get("parts.0.functionResponse.id").String() != "call_2" {
		t.Fatalf("turn 4 unexpected functionResponse: %s", contents[4].Raw)
	}

	// Turn 3: Empty GPT thought dropped, only functionCall remains.
	if contents[5].Get("role").String() != "model" || contents[5].Get("parts.#").Int() != 1 || contents[5].Get("parts.0.functionCall.name").String() != "finish" {
		t.Fatalf("turn 5 should contain only functionCall after dropping empty GPT thought, got: %s", contents[5].Raw)
	}
	if contents[6].Get("role").String() != "function" || contents[6].Get("parts.0.functionResponse.id").String() != "call_3" {
		t.Fatalf("turn 6 unexpected functionResponse: %s", contents[6].Raw)
	}

	// Trailing thought is flushed in order.
	if contents[7].Get("role").String() != "model" || contents[7].Get("parts.0.thoughtSignature").String() != testGeminiField1Sig {
		t.Fatalf("turn 7 trailing thought unexpected: %s", contents[7].Raw)
	}
}
