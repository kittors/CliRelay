package handlers

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/routetrace"
)

func (p *VirtualModelPlan) forRequest(eligible func() bool) *VirtualModelPlan {
	var filtered *VirtualModelPlan
	for i, member := range p.Members {
		if !member.TextOnly || member.Skip != "" {
			continue
		}
		if filtered == nil {
			if eligible != nil && eligible() {
				return p
			}
			copy := *p
			copy.Members = slices.Clone(p.Members)
			filtered = &copy
		}
		filtered.Members[i].Skip = routetrace.MemberNotAllowed
		filtered.Members[i].Detail = "member requires non-streaming text inference without tools"
	}
	if filtered == nil {
		return p
	}
	return filtered
}

// virtualModelTextRequest accepts the text subset of the original protocol.
// Reject unfamiliar fields rather than forwarding tool, media, or stored
// conversation requests to a member that cannot serve them.
func virtualModelTextRequest(format string, raw []byte) bool {
	var body map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil || len(body) == 0 || !uniqueJSONValue(json.NewDecoder(bytes.NewReader(raw))) {
		return false
	}
	if stream, ok := body["stream"]; ok && strings.TrimSpace(string(stream)) != "false" {
		return false
	}
	// A restricted text member may not support sampling, stop, or storage
	// controls. Keep requests with these controls on other members.
	for field, neutral := range map[string]float64{
		"temperature": 1, "top_p": 1, "frequency_penalty": 0, "presence_penalty": 0, "n": 1,
	} {
		if value, ok := body[field]; ok {
			var number *float64
			if json.Unmarshal(value, &number) != nil || number == nil || *number != neutral {
				return false
			}
		}
	}
	for _, field := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		if value, ok := body[field]; ok {
			var number int
			if json.Unmarshal(value, &number) != nil || number <= 0 {
				return false
			}
		}
	}
	switch format {
	case "openai":
		return textFields(body, "model", "messages", "stream", "max_tokens", "max_completion_tokens", "temperature", "top_p", "frequency_penalty", "presence_penalty", "n", "user", "metadata") &&
			textMessages(body["messages"], "text", false)
	case "claude":
		system, ok := body["system"]
		return textFields(body, "model", "messages", "system", "stream", "max_tokens", "temperature", "top_p", "metadata", "cache_control") &&
			(!ok || textContent(system, "text", false)) && textMessages(body["messages"], "text", false)
	case "openai-response":
		instructions, ok := body["instructions"]
		return textFields(body, "model", "input", "instructions", "stream", "max_output_tokens", "temperature", "top_p", "user", "metadata") &&
			(!ok || textString(instructions)) &&
			(textString(body["input"]) || textMessages(body["input"], "input_text", true))
	default:
		return false
	}
}

func textFields(body map[string]json.RawMessage, allowed ...string) bool {
	for key := range body {
		if !slices.Contains(allowed, key) {
			return false
		}
	}
	return true
}

func textString(raw json.RawMessage) bool {
	var text string
	return json.Unmarshal(raw, &text) == nil && strings.TrimSpace(text) != ""
}

func textMessages(raw json.RawMessage, blockType string, responses bool) bool {
	var messages []map[string]json.RawMessage
	if json.Unmarshal(raw, &messages) != nil || len(messages) == 0 {
		return false
	}
	for i, message := range messages {
		if !textFields(message, "role", "content", "type") {
			return false
		}
		if kind, ok := message["type"]; ok && (!responses || string(kind) != `"message"`) {
			return false
		}
		var role string
		if json.Unmarshal(message["role"], &role) != nil ||
			!slices.Contains([]string{"user", "assistant", "system", "developer"}, role) ||
			(i == len(messages)-1 && role != "user") {
			return false
		}
		if !textContent(message["content"], blockType, responses && role == "assistant") {
			return false
		}
	}
	return true
}

func textContent(raw json.RawMessage, blockType string, allowOutput bool) bool {
	if textString(raw) {
		return true
	}
	var blocks []map[string]json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil || len(blocks) == 0 {
		return false
	}
	for _, block := range blocks {
		var kind string
		if !textFields(block, "type", "text", "cache_control") ||
			json.Unmarshal(block["type"], &kind) != nil ||
			(kind != blockType && !(allowOutput && kind == "output_text")) ||
			!textString(block["text"]) {
			return false
		}
	}
	return true
}

// Duplicate object keys are ambiguous: the typed parser and the upstream
// translators need not choose the same occurrence.
func uniqueJSONValue(dec *json.Decoder) bool {
	token, err := dec.Token()
	if err != nil {
		return false
	}
	switch token {
	case json.Delim('{'):
		keys := make(map[string]struct{})
		for dec.More() {
			key, err := dec.Token()
			name, ok := key.(string)
			if err != nil || !ok {
				return false
			}
			if _, duplicate := keys[name]; duplicate {
				return false
			}
			keys[name] = struct{}{}
			if !uniqueJSONValue(dec) {
				return false
			}
		}
	case json.Delim('['):
		for dec.More() {
			if !uniqueJSONValue(dec) {
				return false
			}
		}
	default:
		return true
	}
	_, err = dec.Token()
	return err == nil
}
