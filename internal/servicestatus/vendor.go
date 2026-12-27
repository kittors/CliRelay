package servicestatus

import "strings"

// Vendor ids. The panel names them; an upstream the operator named never gets
// an id of its own, because that name is the channel's and a portal user must
// not learn it. It is counted under VendorOther.
const (
	VendorOpenAI   = "openai"
	VendorClaude   = "claude"
	VendorGemini   = "gemini"
	VendorGrok     = "grok"
	VendorDeepSeek = "deepseek"
	VendorQwen     = "qwen"
	VendorKimi     = "kimi"
	VendorGLM      = "glm"
	VendorMiniMax  = "minimax"
	VendorOther    = "other"
)

// modelMarks finds the family of a model by a fragment of its name. Fragments
// rather than prefixes: names carry routing prefixes ("team/claude-…") and
// vendor paths ("anthropic/claude-…").
var modelMarks = []struct{ mark, vendor string }{
	{"claude", VendorClaude},
	{"gemini", VendorGemini}, {"imagen", VendorGemini}, {"gemma", VendorGemini}, {"veo-", VendorGemini},
	{"grok", VendorGrok},
	{"deepseek", VendorDeepSeek},
	{"qwen", VendorQwen}, {"qwq", VendorQwen},
	{"kimi", VendorKimi}, {"moonshot", VendorKimi},
	{"glm", VendorGLM},
	{"minimax", VendorMiniMax},
	{"gpt", VendorOpenAI}, {"codex", VendorOpenAI}, {"dall-e", VendorOpenAI}, {"sora", VendorOpenAI},
}

// VendorOfModel names the family a model belongs to. Health is grouped by the
// model asked for, not by the account that answered: a request no account could
// take has no account to be grouped by, and it is the one that matters most.
func VendorOfModel(model string) string {
	name := strings.ToLower(strings.TrimSpace(model))
	for _, m := range modelMarks {
		if strings.Contains(name, m.mark) {
			return m.vendor
		}
	}
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	// OpenAI's reasoning models: o1, o3-mini, o4-mini…
	if len(name) >= 2 && name[0] == 'o' && name[1] >= '1' && name[1] <= '9' && (len(name) == 2 || name[2] == '-') {
		return VendorOpenAI
	}
	return VendorOther
}

// providerVendors maps the providers the gateway ships executors for to the
// family their accounts serve.
var providerVendors = map[string]string{
	"codex":       VendorOpenAI,
	"claude":      VendorClaude,
	"gemini":      VendorGemini,
	"gemini-cli":  VendorGemini,
	"antigravity": VendorGemini,
	"vertex":      VendorGemini,
	"aistudio":    VendorGemini,
	"xai":         VendorGrok,
	"qwen":        VendorQwen,
	"kimi":        VendorKimi,
	"minimax":     VendorMiniMax,
}

// vendorOfProvider names the family of an account's provider; ok is false for a
// provider that is not one of ours or serves many families.
func vendorOfProvider(provider string) (string, bool) {
	vendor, ok := providerVendors[strings.ToLower(strings.TrimSpace(provider))]
	return vendor, ok
}
