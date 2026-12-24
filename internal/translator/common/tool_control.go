package common

import (
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// ToolChoiceKind represents a normalized tool selection directive across
// Claude, OpenAI Chat, OpenAI Responses, Codex, and Gemini request formats.
type ToolChoiceKind uint8

const (
	ToolChoiceAbsent ToolChoiceKind = iota
	ToolChoiceAuto
	ToolChoiceNone
	ToolChoiceAny
	ToolChoiceNamed
	ToolChoiceAllowed
	ToolChoiceUnknown
)

// ToolChoiceSpec holds normalized tool_choice semantics parsed once from a
// source request so translators can map or filter without rescanning the body.
type ToolChoiceSpec struct {
	Kind            ToolChoiceKind
	Name            string
	AllowedMode     string              // "auto", "required", or "none"
	AllowedNames    map[string]struct{} // populated when Kind == ToolChoiceAllowed
	AllowedOrder    []string
	DisableParallel bool
}

// AllowsTool reports whether a declared function tool named name should remain
// after applying an allowed_tools subset constraint.
func (s ToolChoiceSpec) AllowsTool(name string) bool {
	if s.Kind != ToolChoiceAllowed {
		return true
	}
	_, ok := s.AllowedNames[name]
	return ok
}

// CopyBoolField copies src into dst at key only when src is a JSON boolean.
func CopyBoolField(dst, key string, src gjson.Result) string {
	if src.Type == gjson.True || src.Type == gjson.False {
		dst, _ = sjson.Set(dst, key, src.Bool())
	}
	return dst
}

// StripAnthropicToolFieldsForGemini removes Claude-only and unsupported tool
// metadata keys from a single Gemini functionDeclaration fragment.
func StripAnthropicToolFieldsForGemini(tool string) string {
	for _, key := range [...]string{
		"strict",
		"input_examples",
		"type",
		"cache_control",
		"allowed_callers",
		"defer_loading",
		"eager_input_streaming",
	} {
		tool, _ = sjson.Delete(tool, key)
	}
	return tool
}

// ParseClaudeToolChoice parses an Anthropic tool_choice object once.
func ParseClaudeToolChoice(tc gjson.Result) ToolChoiceSpec {
	if !tc.Exists() {
		return ToolChoiceSpec{Kind: ToolChoiceAbsent}
	}
	spec := ToolChoiceSpec{
		Kind:            ToolChoiceUnknown,
		DisableParallel: tc.Get("disable_parallel_tool_use").Type == gjson.True,
	}
	switch tc.Get("type").String() {
	case "auto":
		spec.Kind = ToolChoiceAuto
	case "none":
		spec.Kind = ToolChoiceNone
	case "any":
		spec.Kind = ToolChoiceAny
	case "tool":
		spec.Kind = ToolChoiceNamed
		spec.Name = strings.TrimSpace(tc.Get("name").String())
	}
	return spec
}

// ParseOpenAIToolChoice parses an OpenAI Chat Completions or Responses API
// tool_choice value (string, function object, or allowed_tools object).
func ParseOpenAIToolChoice(tc gjson.Result) ToolChoiceSpec {
	if !tc.Exists() {
		return ToolChoiceSpec{Kind: ToolChoiceAbsent}
	}
	switch tc.Type {
	case gjson.String:
		switch tc.String() {
		case "auto":
			return ToolChoiceSpec{Kind: ToolChoiceAuto}
		case "none":
			return ToolChoiceSpec{Kind: ToolChoiceNone}
		case "required":
			return ToolChoiceSpec{Kind: ToolChoiceAny}
		default:
			return ToolChoiceSpec{Kind: ToolChoiceUnknown}
		}
	case gjson.JSON:
		switch tc.Get("type").String() {
		case "function":
			// Responses puts name at top level; Chat Completions nests it under function.
			name := tc.Get("name").String()
			if name == "" {
				name = tc.Get("function.name").String()
			}
			return ToolChoiceSpec{Kind: ToolChoiceNamed, Name: name}
		case "allowed_tools":
			return parseAllowedToolsObject(tc)
		default:
			return ToolChoiceSpec{Kind: ToolChoiceUnknown}
		}
	default:
		return ToolChoiceSpec{Kind: ToolChoiceUnknown}
	}
}

func parseAllowedToolsObject(tc gjson.Result) ToolChoiceSpec {
	// Chat nests under tool_choice.allowed_tools; Responses uses top-level fields.
	cfg := tc.Get("allowed_tools")
	if !cfg.Exists() || !cfg.IsObject() {
		cfg = tc
	}
	mode := cfg.Get("mode").String()
	switch mode {
	case "required", "none":
	default:
		mode = "auto"
	}
	names := make(map[string]struct{})
	var order []string
	if tools := cfg.Get("tools"); tools.IsArray() {
		tools.ForEach(func(_, item gjson.Result) bool {
			itemType := item.Get("type").String()
			if itemType != "" && itemType != "function" {
				return true
			}
			name := item.Get("name").String()
			if name == "" {
				name = item.Get("function.name").String()
			}
			if name == "" {
				return true
			}
			if _, seen := names[name]; !seen {
				names[name] = struct{}{}
				order = append(order, name)
			}
			return true
		})
	}
	return ToolChoiceSpec{
		Kind:         ToolChoiceAllowed,
		AllowedMode:  mode,
		AllowedNames: names,
		AllowedOrder: order,
	}
}

// ParseGeminiToolConfig parses toolConfig.functionCallingConfig (camelCase) or
// tool_config.function_calling_config (snake_case).
func ParseGeminiToolConfig(root gjson.Result) (ToolChoiceSpec, bool) {
	fc := root.Get("toolConfig.functionCallingConfig")
	namesKey := "allowedFunctionNames"
	if !fc.Exists() {
		fc = root.Get("tool_config.function_calling_config")
		namesKey = "allowed_function_names"
	}
	if !fc.Exists() {
		return ToolChoiceSpec{Kind: ToolChoiceAbsent}, false
	}
	switch fc.Get("mode").String() {
	case "NONE":
		return ToolChoiceSpec{Kind: ToolChoiceNone}, true
	case "AUTO", "VALIDATED":
		return ToolChoiceSpec{Kind: ToolChoiceAuto}, true
	case "ANY":
		allowed := fc.Get(namesKey)
		if !allowed.Exists() {
			// Accept mixed casing inside either wrapper.
			if namesKey == "allowedFunctionNames" {
				allowed = fc.Get("allowed_function_names")
			} else {
				allowed = fc.Get("allowedFunctionNames")
			}
		}
		if allowed.IsArray() {
			var order []string
			names := make(map[string]struct{})
			allowed.ForEach(func(_, item gjson.Result) bool {
				if n := item.String(); n != "" {
					if _, seen := names[n]; !seen {
						names[n] = struct{}{}
						order = append(order, n)
					}
				}
				return true
			})
			if len(order) == 1 {
				return ToolChoiceSpec{Kind: ToolChoiceNamed, Name: order[0]}, true
			}
			if len(order) > 1 {
				return ToolChoiceSpec{
					Kind:         ToolChoiceAllowed,
					AllowedMode:  "required",
					AllowedNames: names,
					AllowedOrder: order,
				}, true
			}
		}
		return ToolChoiceSpec{Kind: ToolChoiceAny}, true
	default:
		return ToolChoiceSpec{Kind: ToolChoiceUnknown}, true
	}
}

// GeminiFunctionCallingConfigJSON returns the JSON object for
// toolConfig.functionCallingConfig, or "" when no directive should be emitted.
func GeminiFunctionCallingConfigJSON(spec ToolChoiceSpec) string {
	switch spec.Kind {
	case ToolChoiceNone:
		return `{"mode":"NONE"}`
	case ToolChoiceAuto:
		return `{"mode":"AUTO"}`
	case ToolChoiceAny:
		return `{"mode":"ANY"}`
	case ToolChoiceNamed:
		if spec.Name == "" {
			return `{"mode":"ANY"}`
		}
		out := `{"mode":"ANY","allowedFunctionNames":[]}`
		out, _ = sjson.Set(out, "allowedFunctionNames.0", spec.Name)
		return out
	case ToolChoiceAllowed:
		switch spec.AllowedMode {
		case "none":
			return `{"mode":"NONE"}`
		case "required":
			return `{"mode":"ANY"}`
		default:
			return `{"mode":"AUTO"}`
		}
	default:
		return ""
	}
}

// ClaudeToolChoiceJSON returns the JSON object for Anthropic tool_choice, or ""
// when it should be omitted. disableParallel is omitted for "none".
func ClaudeToolChoiceJSON(spec ToolChoiceSpec, disableParallel, hasTools bool) string {
	if !hasTools {
		return ""
	}
	var out string
	switch spec.Kind {
	case ToolChoiceNone:
		return `{"type":"none"}`
	case ToolChoiceAuto:
		out = `{"type":"auto"}`
	case ToolChoiceAny:
		out = `{"type":"any"}`
	case ToolChoiceNamed:
		if spec.Name == "" {
			out = `{"type":"auto"}`
		} else {
			out = `{"type":"tool","name":""}`
			out, _ = sjson.Set(out, "name", spec.Name)
		}
	case ToolChoiceAllowed:
		switch spec.AllowedMode {
		case "none":
			return `{"type":"none"}`
		case "required":
			out = `{"type":"any"}`
		default:
			out = `{"type":"auto"}`
		}
	default:
		if !disableParallel {
			return ""
		}
		out = `{"type":"auto"}`
	}
	if disableParallel {
		out, _ = sjson.Set(out, "disable_parallel_tool_use", true)
	}
	return out
}

// OpenAIChatToolChoice returns the Chat Completions tool_choice value. When
// isRaw is true, value is a JSON object suitable for sjson.SetRaw; otherwise it
// is a plain string suitable for sjson.Set.
func OpenAIChatToolChoice(spec ToolChoiceSpec, hasTools bool) (value string, isRaw, ok bool) {
	if !hasTools {
		return "", false, false
	}
	switch spec.Kind {
	case ToolChoiceNone:
		return "none", false, true
	case ToolChoiceAuto:
		return "auto", false, true
	case ToolChoiceAny:
		return "required", false, true
	case ToolChoiceNamed:
		if spec.Name == "" {
			return "auto", false, true
		}
		obj := `{"type":"function","function":{"name":""}}`
		obj, _ = sjson.Set(obj, "function.name", spec.Name)
		return obj, true, true
	case ToolChoiceAllowed:
		switch spec.AllowedMode {
		case "none":
			return "none", false, true
		case "required":
			return "required", false, true
		default:
			return "auto", false, true
		}
	default:
		return "", false, false
	}
}

// CodexAllowedToolsJSON renders a Responses-API flat allowed_tools object.
func CodexAllowedToolsJSON(spec ToolChoiceSpec, shorten func(string) string) string {
	var tools JSONArrayBuilder
	for _, name := range spec.AllowedOrder {
		if shorten != nil {
			name = shorten(name)
		}
		item := `{"type":"function","name":""}`
		item, _ = sjson.Set(item, "name", name)
		tools.Append(item)
	}
	out := `{"type":"allowed_tools","mode":"auto","tools":[]}`
	if spec.AllowedMode == "required" || spec.AllowedMode == "none" {
		out, _ = sjson.Set(out, "mode", spec.AllowedMode)
	}
	out, _ = sjson.SetRaw(out, "tools", tools.String())
	return out
}

// CodexToolChoice returns a Responses-API tool_choice value for Codex targets.
// When isRaw is true, value is a JSON object suitable for raw insertion.
func CodexToolChoice(spec ToolChoiceSpec, shorten func(string) string) (value string, isRaw, ok bool) {
	switch spec.Kind {
	case ToolChoiceNone:
		return "none", false, true
	case ToolChoiceAuto:
		return "auto", false, true
	case ToolChoiceAny:
		return "required", false, true
	case ToolChoiceNamed:
		if spec.Name == "" {
			return "auto", false, true
		}
		name := spec.Name
		if shorten != nil {
			name = shorten(name)
		}
		obj := `{"type":"function","name":""}`
		obj, _ = sjson.Set(obj, "name", name)
		return obj, true, true
	case ToolChoiceAllowed:
		return CodexAllowedToolsJSON(spec, shorten), true, true
	default:
		return "", false, false
	}
}
