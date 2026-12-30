package quota

import (
	"slices"
	"strings"
)

// 倍率除了写模型名，也能写一整类模型：
//
//	series:claude   一家的全部模型，按名字认，新出的型号自动算进去
//	tag:image       有这种能力的模型，按模型库里登记的输入输出认
//
// 它们和模型名写在同一个列表里，旧版本读到只是匹配不上任何模型。
const (
	seriesPrefix = "series:"
	tagPrefix    = "tag:"
)

// modelSeries 按顺序认，取第一个认得的。和面板 features/model-tags 是同一张表，
// 面板上显示成哪一家的模型，这里就算哪一家。
var modelSeries = []struct {
	key                string
	prefixes, contains []string
}{
	{key: "claude", prefixes: []string{"claude", "anthropic"}},
	{key: "gpt", prefixes: []string{"gpt", "chatgpt", "o1", "o3", "o4", "o5", "codex", "openai"}},
	{key: "deepseek", contains: []string{"deepseek"}},
	{key: "gemini", prefixes: []string{"gemini", "google"}},
	{key: "qwen", prefixes: []string{"qwen"}, contains: []string{"/qwen"}},
	{key: "kimi", prefixes: []string{"kimi", "moonshot"}, contains: []string{"/kimi"}},
	{key: "llama", prefixes: []string{"llama", "meta"}, contains: []string{"/llama"}},
	{key: "mistral", prefixes: []string{"mistral", "mixtral"}},
	{key: "glm", prefixes: []string{"glm", "zhipu"}},
	{key: "minimax", prefixes: []string{"minimax"}},
	{key: "grok", prefixes: []string{"grok", "xai"}},
	{key: "hunyuan", prefixes: []string{"hunyuan", "hy3", "tencent-hunyuan"}, contains: []string{"/hunyuan", "/hy3"}},
	{key: "mimo", prefixes: []string{"mimo"}},
}

// 能力标签：能看图、出图、出视频、听或说。
const (
	TagVision = "vision"
	TagImage  = "image"
	TagVideo  = "video"
	TagAudio  = "audio"
)

var modelTags = []string{TagVision, TagImage, TagVideo, TagAudio}

// SeriesOf 返回模型属于哪一家，认不出是空串。套了通道前缀的（ollama/qwen3）按里面的
// 模型认。
func SeriesOf(model string) string {
	model = NormalizeModelName(model)
	for _, name := range []string{model, bareModelName(model)} {
		for _, series := range modelSeries {
			if slices.ContainsFunc(series.prefixes, func(prefix string) bool { return strings.HasPrefix(name, prefix) }) ||
				slices.ContainsFunc(series.contains, func(part string) bool { return strings.Contains(name, part) }) {
				return series.key
			}
		}
	}
	return ""
}

// TagsOf 从模型库登记的输入输出得出能力标签。
func TagsOf(input, output []string) []string {
	has := func(list []string, kind string) bool {
		return slices.ContainsFunc(list, func(item string) bool { return strings.EqualFold(strings.TrimSpace(item), kind) })
	}
	var out []string
	for _, tag := range []struct {
		name string
		on   bool
	}{
		{TagVision, has(input, "image")},
		{TagImage, has(output, "image")},
		{TagVideo, has(output, "video")},
		{TagAudio, has(input, "audio") || has(output, "audio")},
	} {
		if tag.on {
			out = append(out, tag.name)
		}
	}
	return out
}

// BilledModel 是要按哪个倍率算的那个模型。
type BilledModel struct {
	Name string
	Tags []string
}

// isModelGroup 报告这一项写的是一类模型，而不是模型名。
func isModelGroup(item string) bool {
	item = NormalizeModelPattern(item)
	return strings.HasPrefix(item, seriesPrefix) || strings.HasPrefix(item, tagPrefix)
}

// validateModelGroup 拦住认不得的系列和标签：存下来只会静静地不起作用。
func validateModelGroup(item string) bool {
	item = NormalizeModelPattern(item)
	if key, ok := strings.CutPrefix(item, seriesPrefix); ok {
		for _, series := range modelSeries {
			if series.key == key {
				return true
			}
		}
		return false
	}
	key, ok := strings.CutPrefix(item, tagPrefix)
	return ok && slices.Contains(modelTags, key)
}

func (m BilledModel) is(item string) bool {
	normalized := NormalizeModelPattern(item)
	if key, ok := strings.CutPrefix(normalized, seriesPrefix); ok {
		return key != "" && SeriesOf(m.Name) == key
	}
	if key, ok := strings.CutPrefix(normalized, tagPrefix); ok {
		return slices.Contains(m.Tags, key)
	}
	return ModelPatternMatches(item, m.Name)
}
