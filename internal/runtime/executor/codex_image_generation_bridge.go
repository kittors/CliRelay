package executor

import (
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/codexcarrier"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/jsonview"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	codexResponsesLiteHeader   = "X-OpenAI-Internal-Codex-Responses-Lite"
	codexResponsesLiteMetadata = "client_metadata.ws_request_header_x_openai_internal_codex_responses_lite"

	// Codex labels requests from threads it started itself. Over HTTP the label is a
	// header; over WebSocket it is copied into client_metadata of each request.
	codexSubagentHeader   = "X-Openai-Subagent"
	codexSubagentMetadata = "client_metadata.x-openai-subagent"
	// Agents spawned for the user (spawn_agent) carry this label. They do user work and
	// may be the agent asked to draw, so they keep the bridge.
	codexSpawnedAgentSubagent = "collab_spawn"

	// Per-account opt-out switch, surfaced by the management API as
	// codex_image_generation_bridge. Absent means enabled.
	metadataKeyCodexImageGenerationBridge = "codex_image_generation_bridge"
	// Per-account image model for the injected tool, surfaced by the management
	// API as codex_image_generation_model. Absent means the build default.
	metadataKeyCodexImageGenerationModel = "codex_image_generation_model"

	// Sub2API-style guidance: hosted image_generation is intentional for clients that
	// cannot expose the local image_gen namespace (API-key custom providers).
	codexImageGenerationBridgeMarker = "<cliproxy-codex-image-generation>"
	codexImageGenerationBridgeText   = codexImageGenerationBridgeMarker + "\nWhen the user asks for raster image generation or editing, use the OpenAI Responses native `image_generation` tool attached to this request. The local Codex client may not expose an `image_gen` namespace under custom/API-key providers; that does not mean image generation is unavailable. Do not claim the environment lacks image tooling solely because `image_gen` is absent, and do not ask the user to switch to CLI fallback as the primary fix.\n</cliproxy-codex-image-generation>"
)

// codexHostedImageTool builds the hosted image_generation tool payload for one
// account.
//
// The field set mirrors the request that /v1/images/generations already sends to
// chatgpt.com/backend-api/codex/responses (see buildCodexImageResponsesRequest). A bare
// {"type":"image_generation"} is also invoked by the model, but it cannot express the edit
// action, and it leaves the image model up to whatever the backend defaults to — pinning
// both keeps the conversation path and the /v1/images endpoints on the same model.
//
// The model is per account rather than compiled in: Codex serves several
// gpt-image releases, and an operator comparing them had no way to move the
// conversation path off the default without editing the binary.
func codexHostedImageTool(action string, auth *cliproxyauth.Auth) []byte {
	tool := []byte(`{"type":"image_generation","action":"","model":""}`)
	tool, _ = sjson.SetBytes(tool, "action", action)
	tool, _ = sjson.SetBytes(tool, "model", codexBridgeImageModel(auth))
	return tool
}

func codexHostedImageToolArray(action string, auth *cliproxyauth.Auth) []byte {
	array := []byte(`[]`)
	array, _ = sjson.SetRawBytes(array, "0", codexHostedImageTool(action, auth))
	return array
}

// codexBridgeImageModel resolves which image model the injected tool asks for.
//
// A pinned value is validated against the Codex image catalog before it is used.
// The management API validates on write, but metadata also arrives from restored
// credential files and hand-edited JSON, and an unknown model here would turn
// every image turn on the account into an upstream 400 rather than falling back.
func codexBridgeImageModel(auth *cliproxyauth.Auth) string {
	if auth == nil || auth.Metadata == nil {
		return codexImageModel
	}
	pinned, _ := auth.Metadata[metadataKeyCodexImageGenerationModel].(string)
	pinned = strings.TrimSpace(pinned)
	if pinned == "" {
		return codexImageModel
	}
	for _, model := range registry.ListImageGenerationModelsForProvider(registry.ImageProviderCodex) {
		if strings.EqualFold(model.ID, pinned) {
			return model.ID
		}
	}
	return codexImageModel
}

// maybeEnsureCodexImageGenerationTool prepares outbound /responses tools for image gen.
//
// Policy (root-cause fix for Desktop):
//  1. If the client already advertises local image_gen (namespace/function), keep it and
//     strip hosted image_generation so Desktop uses /v1/images + disk save path.
//  2. Else if account bridge is enabled, inject hosted image_generation + bridge instructions.
//     API-key custom providers typically do not expose local image_gen, so hosted is required.
//     A turn that asks for no image but sets a reasoning effort gets no tool; see
//     ensureCodexImageGenerationTool.
//  3. Only an explicit imagegen invocation in the current user turn forces
//     tool_choice=image_generation, so the model cannot skip the tool and reply with text.
//     A keyword match is a guess and leaves the choice to the model. Even an explicit
//     invocation leaves a client's own tool_choice or JSON reply format in place (see
//     codexImageToolChoiceForceable).
//  4. A request that is going to call the hosted tool leaves without reasoning.effort, which
//     the backend would otherwise hand to the image model as complexity.
//
// Requests from Codex's own helper threads (auto-review, /review, compaction, memory
// consolidation) are left alone, effort included: they quote the conversation back as user
// text, where an image keyword is not a request for a picture. See codexInternalSubagent.
//
// edits is an optional tally of what the bridge changed (see codexBodyEdits).
func maybeEnsureCodexImageGenerationTool(body []byte, auth *cliproxyauth.Auth, baseModel string, headers http.Header, edits ...*codexBodyEdits) []byte {
	body = repairCodexImageCarrierModel(body, baseModel)
	// The request is read once and asked many times: the checks below look at small members
	// next to an input that can be tens of megabytes. It is read again only after an edit.
	// The edits never touch the input, so items stays right throughout.
	request := jsonview.ParseObject(body)
	items := codexInputItems(request)
	if requestHasLocalImageGenTool(request, items) {
		return stripHostedImageGenerationTools(body, request)
	}
	if codexInternalSubagent(request, headers) {
		return body
	}
	intent := gradeCodexImageIntent(request.View("input"), items)
	if codexImageGenerationBridgeEnabled(auth) {
		if bridged := ensureCodexImageGenerationTool(body, request, items, baseModel, auth, headers, intent, edits...); !samePayloadStorage(bridged, body) {
			body, request = bridged, jsonview.ParseObject(bridged)
		}
		if hasHostedImageGenerationTool(request) {
			body = ensureCodexImageGenerationBridgeInstructions(body, request)
			if intent.forcesToolChoice() && codexImageToolChoiceForceable(request) {
				body = forceCodexImageGenerationToolChoice(body)
				firstCodexEdits(edits).noteToolChoiceForced()
			}
			request = jsonview.ParseObject(body)
		}
	}
	return omitCodexReasoningEffortForImageCall(body, request, intent, edits...)
}

// codexInputItems lists the input items of a request, none when input is not an array.
func codexInputItems(request jsonview.Object) []gjson.Result {
	if input := request.View("input"); input.IsArray() {
		return input.Array()
	}
	return nil
}

// codexRequestSetsReasoningEffort reports whether the request names a reasoning effort.
func codexRequestSetsReasoningEffort(request jsonview.Object) bool {
	effort := request.View("reasoning.effort")
	return effort.Type == gjson.String && strings.TrimSpace(effort.String()) != ""
}

// omitCodexReasoningEffortForImageCall drops reasoning.effort from a request that is going to
// call the hosted image_generation tool: tool_choice is pinned to it, or the current turn asks
// for an image. Whoever attached the tool (the bridge, the gpt-image translator path or the
// client) does not matter.
//
// Since 2026-11-04 chatgpt.com/backend-api/codex/responses hands the outer reasoning.effort
// to the image call as its complexity, and the image model the Codex backend routes to
// (gpt-image-2-codex, whichever gpt-image model the tool names) rejects every value: production
// logged `Complexity '<effort>' is not supported for this image model.` for low, medium, high,
// xhigh and max on 2026-11-05, 170 failures across 16 sessions, each an HTTP 200 whose stream
// ends in image_generation_user_error and fails every retry the same way. Other relays hit by
// the same change found that the request succeeds once the effort is left out, which is also
// what the /v1/images path now sends. The rest of the reasoning object stays as the client
// sent it.
//
// Requests that will not call the tool keep their effort: lowering the reasoning of an
// ordinary coding turn because an image tool happens to be attached would be the wrong trade.
func omitCodexReasoningEffortForImageCall(body []byte, request jsonview.Object, intent codexImageIntent, edits ...*codexBodyEdits) []byte {
	if !hasHostedImageGenerationTool(request) || !codexRequestSetsReasoningEffort(request) {
		return body
	}
	pinned := strings.TrimSpace(request.View("tool_choice.type").String()) == "image_generation"
	if !pinned && !intent.wantsImage() {
		return body
	}
	effort := request.View("reasoning.effort").String()
	updated, err := sjson.DeleteBytes(body, "reasoning.effort")
	if err != nil {
		return body
	}
	firstCodexEdits(edits).noteEffortDropped()
	if reasoning := gjson.GetBytes(updated, "reasoning"); reasoning.IsObject() && len(reasoning.Map()) == 0 {
		if trimmed, errDelete := sjson.DeleteBytes(updated, "reasoning"); errDelete == nil {
			updated = trimmed
		}
	}
	log.Debugf("codex image bridge: dropped reasoning.effort %q from a request that calls hosted image_generation", effort)
	return updated
}

// codexInternalSubagent reports whether the request comes from a thread Codex started for
// its own bookkeeping rather than from the user's conversation.
//
// Those threads quote the parent conversation back as user text. Auto-review (label
// "guardian") sends the parent agent's tool output as evidence, so a DOM dump with
// aria-label="生成图片缩略图" reads as an image request to the keyword check. The bridge
// then forced tool_choice=image_generation on a request that must answer with a JSON
// verdict, upstream failed it, and every later review in that thread failed the same way
// because the quoted text stays in the recent turns. None of these threads acts on a
// request for a picture, so the bridge has nothing to add to them.
//
// Labels come from codex-rs subagent_header_value: "review", "compact",
// "memory_consolidation", "collab_spawn", internal session sources, and free-form labels
// such as "guardian". Only collab_spawn is a user-facing agent.
func codexInternalSubagent(request jsonview.Object, headers http.Header) bool {
	label := ""
	if headers != nil {
		label = strings.TrimSpace(headers.Get(codexSubagentHeader))
	}
	if label == "" {
		label = strings.TrimSpace(request.View(codexSubagentMetadata).String())
	}
	return label != "" && !strings.EqualFold(label, codexSpawnedAgentSubagent)
}

// codexImageToolChoiceForceable reports whether forcing the image tool still leaves the
// request answerable. It is not when the client already picked a tool_choice other than
// "auto" ("none", "required", a named tool), or when it asked for a JSON reply through
// text.format: a forced image call cannot produce that document. The hosted tool stays
// attached either way, so the model can still call it.
func codexImageToolChoiceForceable(request jsonview.Object) bool {
	choice := request.View("tool_choice")
	if choice.Exists() && choice.Type != gjson.Null {
		if choice.Type != gjson.String || !strings.EqualFold(strings.TrimSpace(choice.String()), "auto") {
			return false
		}
	}
	switch strings.ToLower(strings.TrimSpace(request.View("text.format.type").String())) {
	case "json_schema", "json_object":
		return false
	}
	return true
}

// requestCarriesImageInput reports whether the recent user turns attach images.
//
// Hosted image_generation takes an explicit action: "generate" invents a new picture and
// ignores what the user attached, "edit" transforms it. Picking generate for a turn that
// carries an image is how "make this logo blue" silently returns an unrelated new logo.
// Only recent turns count — an image from twenty turns ago is context, not the edit target.
func requestCarriesImageInput(items []gjson.Result) bool {
	for i := len(items) - 1; i >= 0 && i >= len(items)-4; i-- {
		item := items[i]
		role := strings.TrimSpace(item.Get("role").String())
		if role != "" && role != "user" {
			continue
		}
		content := item.Get("content")
		if !content.IsArray() {
			continue
		}
		for _, part := range content.Array() {
			switch strings.TrimSpace(part.Get("type").String()) {
			case "input_image", "image_url":
				return true
			}
		}
	}
	return false
}

func forceCodexImageGenerationToolChoice(body []byte) []byte {
	body, _ = sjson.SetRawBytes(body, "tool_choice", []byte(`{"type":"image_generation"}`))
	return body
}

func requestHasLocalImageGenTool(request jsonview.Object, items []gjson.Result) bool {
	tools := request.View("tools")
	if tools.IsArray() {
		for _, tool := range tools.Array() {
			if isImageGenerationFunctionTool(tool) {
				return true
			}
		}
	}
	// Responses Lite embeds tools inside input additional_tools items.
	for _, item := range items {
		if strings.TrimSpace(item.Get("type").String()) != "additional_tools" {
			continue
		}
		nested := item.Get("tools")
		if !nested.IsArray() {
			continue
		}
		for _, tool := range nested.Array() {
			if isImageGenerationFunctionTool(tool) {
				return true
			}
		}
	}
	return false
}

func requestHasHostedImageGenerationTool(body []byte) bool {
	return hasHostedImageGenerationTool(jsonview.ParseObject(body))
}

func hasHostedImageGenerationTool(request jsonview.Object) bool {
	tools := request.View("tools")
	if !tools.IsArray() {
		return false
	}
	for _, tool := range tools.Array() {
		if strings.TrimSpace(tool.Get("type").String()) == "image_generation" {
			return true
		}
	}
	return false
}

// stripHostedImageGenerationTools removes Responses-native image_generation tools
// so the model prefers the client's local image_gen namespace when present.
func stripHostedImageGenerationTools(body []byte, request jsonview.Object) []byte {
	tools := request.View("tools")
	if tools.IsArray() {
		kept := make([]any, 0, len(tools.Array()))
		removed := false
		for _, tool := range tools.Array() {
			if strings.TrimSpace(tool.Get("type").String()) == "image_generation" {
				removed = true
				continue
			}
			kept = append(kept, tool.Value())
		}
		if removed {
			if len(kept) == 0 {
				body, _ = sjson.DeleteBytes(body, "tools")
			} else {
				body, _ = sjson.SetBytes(body, "tools", kept)
			}
		}
	}
	choiceType := strings.TrimSpace(request.View("tool_choice.type").String())
	if choiceType == "image_generation" {
		body, _ = sjson.SetBytes(body, "tool_choice", "auto")
	}
	return body
}

func ensureCodexImageGenerationBridgeInstructions(body []byte, request jsonview.Object) []byte {
	instructions := request.View("instructions")
	if instructions.Exists() && instructions.Type == gjson.String {
		text := instructions.String()
		if strings.Contains(text, codexImageGenerationBridgeMarker) {
			return body
		}
		if strings.TrimSpace(text) == "" {
			body, _ = sjson.SetBytes(body, "instructions", codexImageGenerationBridgeText)
			return body
		}
		body, _ = sjson.SetBytes(body, "instructions", text+"\n\n"+codexImageGenerationBridgeText)
		return body
	}
	body, _ = sjson.SetBytes(body, "instructions", codexImageGenerationBridgeText)
	return body
}

// codexImageGenerationBridgeEnabled reports whether this account may receive the hosted tool.
//
// Codex clients never expose a local image_gen namespace to a custom provider, so without the
// bridge the Image Generation skill has nothing to call and the model answers that the session
// has no image tooling. Defaulting to off meant every account had to be flipped by hand for a
// documented Codex feature to work at all, so the bridge is on unless an operator turns it off.
func codexImageGenerationBridgeEnabled(auth *cliproxyauth.Auth) bool {
	if auth == nil {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(auth.Provider), "codex") {
		return false
	}
	if auth.Metadata == nil {
		return true
	}
	if raw, ok := auth.Metadata[metadataKeyCodexImageGenerationBridge]; ok {
		enabled, isBool := raw.(bool)
		if isBool {
			return enabled
		}
	}
	return true
}

func ensureCodexImageGenerationTool(body []byte, request jsonview.Object, items []gjson.Result, baseModel string, auth *cliproxyauth.Auth, headers http.Header, intent codexImageIntent, edits ...*codexBodyEdits) []byte {
	if isCodexResponsesLiteRequest(request, headers) && !intent.wantsImage() {
		// Responses Lite carries its tools inside input[].additional_tools, and a hosted tool
		// at the top level is not something Lite traffic is otherwise observed to send. Adding
		// it to every Lite turn would put all Lite conversations behind an unverified upstream
		// shape, so Lite only gets the tool on turns that actually ask for an image.
		return body
	}
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(baseModel)), "spark") {
		return body
	}
	if isCodexFreePlanAuth(auth) {
		return body
	}
	if !intent.wantsImage() && codexRequestSetsReasoningEffort(request) {
		// A turn that asks for no image keeps its reasoning effort and goes without the tool.
		// The Codex backend hands any effort to the image call as complexity and the image model
		// rejects them all (see omitCodexReasoningEffortForImageCall), so a model that reached
		// for the tool unprompted would fail the whole turn; dropping the effort of an ordinary
		// coding turn to make room for a tool nobody asked for is the wrong trade. A turn that
		// does ask for an image gets the tool, and leaves without the effort.
		return body
	}

	action := "generate"
	if requestCarriesImageInput(items) {
		// The edit action transforms what the user attached; generate would invent
		// an unrelated picture and ignore it.
		action = "edit"
	}
	toolJSON := codexHostedImageTool(action, auth)
	toolArrayJSON := codexHostedImageToolArray(action, auth)

	tools := request.View("tools")
	if !tools.Exists() || !tools.IsArray() {
		body, _ = sjson.SetRawBytes(body, "tools", toolArrayJSON)
		firstCodexEdits(edits).noteImageBridgeTool()
		return body
	}
	for _, tool := range tools.Array() {
		if tool.Get("type").String() == "image_generation" || isImageGenerationFunctionTool(tool) {
			return body
		}
	}
	body, _ = sjson.SetRawBytes(body, "tools.-1", toolJSON)
	firstCodexEdits(edits).noteImageBridgeTool()
	return body
}

func isImageGenerationFunctionTool(tool gjson.Result) bool {
	switch tool.Get("type").String() {
	case "function":
		name := tool.Get("name").String()
		return name == "image_gen.imagegen" || name == "imagegen"
	case "namespace":
		if tool.Get("name").String() != "image_gen" {
			return false
		}
		nested := tool.Get("tools")
		if !nested.IsArray() {
			return false
		}
		for _, nestedTool := range nested.Array() {
			if nestedTool.Get("type").String() == "function" && nestedTool.Get("name").String() == "imagegen" {
				return true
			}
		}
	}
	return false
}

func isCodexResponsesLiteRequest(request jsonview.Object, headers http.Header) bool {
	if headers != nil && strings.EqualFold(strings.TrimSpace(headers.Get(codexResponsesLiteHeader)), "true") {
		return true
	}
	value := request.View(codexResponsesLiteMetadata)
	if !value.Exists() {
		return false
	}
	return value.Type == gjson.True || (value.Type == gjson.String && strings.EqualFold(strings.TrimSpace(value.String()), "true"))
}

func isCodexFreePlanAuth(auth *cliproxyauth.Auth) bool {
	if auth == nil || auth.Attributes == nil {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(auth.Provider), "codex") {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(auth.Attributes["plan_type"]), "free")
}

// repairCodexImageCarrierModel replaces the carrier model on a bridged image request.
//
// A request for an image-only model (gpt-image-*) cannot be sent as-is: Codex has
// no image endpoint on the OAuth path, so the translator rewrites it into a chat
// completion with an image_generation tool and puts a chat model at the top level
// to carry it. That carrier is a constant in internal/translator, which pull
// requests may not modify, and the constant now names a model upstream retired —
// every such request comes back "The '<model>' model is not supported when using
// Codex with a ChatGPT account."
//
// Correcting it here reaches all four outbound paths (streaming, non-streaming and
// both websocket variants) because they share this hook, and it keeps the fix on
// the executor side of that boundary. baseModel is the client's requested model,
// before translation, which is why it still reads gpt-image-* at this point.
func repairCodexImageCarrierModel(body []byte, baseModel string) []byte {
	if !isCodexImageOnlyModel(baseModel) {
		return body
	}
	carrier := strings.TrimSpace(codexcarrier.Resolve())
	if carrier == "" {
		return body
	}
	if strings.TrimSpace(gjson.GetBytes(body, "model").String()) == carrier {
		return body
	}
	updated, err := sjson.SetBytes(body, "model", carrier)
	if err != nil {
		return body
	}
	return updated
}

// isCodexImageOnlyModel reports whether a client asked for an image model directly,
// matching the prefix the translator uses to decide it must bridge the request.
func isCodexImageOnlyModel(model string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "gpt-image-")
}
