package executor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	codexDirectImagesGenerationsPath = "/images/generations"
	codexDirectImagesEditsPath       = "/images/edits"
)

func isGPTImage26Model(model string) bool {
	normalized := strings.ToLower(strings.TrimSpace(model))
	return normalized == "gpt-image-2.6" || strings.HasPrefix(normalized, "gpt-image-2.6-")
}

// usesCodexDirectImages selects the native Codex Images endpoint for GPT Image
// 2.6 models and for requests that carry native-only controls (markup, SVG, or
// GIF frame options) which the /responses tool bridge cannot represent.
//
// Existing gpt-image-2 and 2.5 models stay on the production-verified /responses
// bridge so zstd compression, oversized custom size hints (e.g. 2560x1440,
// 2160x3840, 4096x2304), and SSE rate-limit retries remain intact.
func usesCodexDirectImages(parsed *codexImageRequest) bool {
	if parsed == nil {
		return false
	}
	return isGPTImage26Model(parsed.Model) || hasDirectOnlyCodexImageOptions(parsed)
}

// requiresCodexDirectImages reports models that must not silently fall back to
// the /responses image_generation tool bridge because that bridge binds to an
// internal model and cannot preserve GPT Image 2.6 semantics.
func requiresCodexDirectImages(model string) bool {
	return isGPTImage26Model(model)
}

func hasDirectOnlyCodexImageOptions(parsed *codexImageRequest) bool {
	if parsed == nil {
		return false
	}
	return strings.TrimSpace(parsed.MarkupImageURL) != "" ||
		parsed.MarkupUpload != nil ||
		len(parsed.SVG) > 0 ||
		parsed.FrameCount != nil ||
		parsed.FrameDurationMS != nil
}

func buildCodexDirectImagePayload(parsed *codexImageRequest, model string) ([]byte, error) {
	if parsed == nil {
		return nil, fmt.Errorf("parsed images request is required")
	}
	prompt := strings.TrimSpace(parsed.Prompt)
	if prompt == "" {
		return nil, fmt.Errorf("prompt is required")
	}

	payload := map[string]any{
		"model":  strings.TrimSpace(model),
		"prompt": prompt,
	}
	for _, field := range []struct {
		key   string
		value string
	}{
		{key: "size", value: parsed.Size},
		{key: "quality", value: parsed.Quality},
		{key: "complexity", value: parsed.Complexity},
		{key: "background", value: parsed.Background},
		{key: "output_format", value: parsed.OutputFormat},
		{key: "moderation", value: parsed.Moderation},
		{key: "input_fidelity", value: parsed.InputFidelity},
		{key: "style", value: parsed.Style},
	} {
		if value := strings.TrimSpace(field.value); value != "" {
			payload[field.key] = value
		}
	}
	if parsed.N > 1 {
		payload["n"] = parsed.N
	}
	if parsed.OutputCompression != nil {
		payload["output_compression"] = *parsed.OutputCompression
	}
	if parsed.PartialImages != nil {
		payload["partial_images"] = *parsed.PartialImages
	}
	if parsed.FrameCount != nil {
		payload["frame_count"] = *parsed.FrameCount
	}
	if parsed.FrameDurationMS != nil {
		payload["frame_duration_ms"] = *parsed.FrameDurationMS
	}
	if len(parsed.SVG) > 0 {
		payload["svg"] = parsed.SVG
	}

	if parsed.hasEditInputs() {
		images := make([]map[string]string, 0, len(parsed.InputImageURLs)+len(parsed.Uploads))
		for _, imageURL := range parsed.InputImageURLs {
			if trimmed := strings.TrimSpace(imageURL); trimmed != "" {
				images = append(images, map[string]string{"image_url": trimmed})
			}
		}
		for _, upload := range parsed.Uploads {
			dataURL, err := codexImageUploadToDataURL(upload)
			if err != nil {
				return nil, err
			}
			images = append(images, map[string]string{"image_url": dataURL})
		}
		if len(images) == 0 {
			return nil, fmt.Errorf("image input is required")
		}
		payload["images"] = images

		maskURL := strings.TrimSpace(parsed.MaskImageURL)
		if parsed.MaskUpload != nil {
			var err error
			maskURL, err = codexImageUploadToDataURL(*parsed.MaskUpload)
			if err != nil {
				return nil, err
			}
		}
		if maskURL != "" {
			payload["mask"] = map[string]string{"image_url": maskURL}
		}

		markupURL := strings.TrimSpace(parsed.MarkupImageURL)
		if parsed.MarkupUpload != nil {
			var err error
			markupURL, err = codexImageUploadToDataURL(*parsed.MarkupUpload)
			if err != nil {
				return nil, err
			}
		}
		if markupURL != "" {
			payload["markup"] = map[string]string{"image_url": markupURL}
		}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal Codex Images request: %w", err)
	}
	return body, nil
}

func (e *CodexExecutor) executeCodexImageDirect(
	execCtx *ExecutionContext,
	parsed *codexImageRequest,
	alt string,
) ([]byte, http.Header, bool, error) {
	apiKey, baseURL := codexCreds(execCtx.Auth)
	if baseURL == "" {
		baseURL = "https://chatgpt.com/backend-api/codex"
	}
	model := codexImageToolModel(parsed)
	body, err := buildCodexDirectImagePayload(parsed, model)
	if err != nil {
		return nil, nil, false, newInvalidRequestErr(err.Error())
	}

	endpoint := codexDirectImagesGenerationsPath
	if alt == codexImageEditsAlt {
		endpoint = codexDirectImagesEditsPath
	}
	triedUnifiedGenerations := endpoint == codexDirectImagesGenerationsPath

	recorder := execCtx.Recorder()
	httpClient := execCtx.HTTPClient(0)

	for {
		targetURL := strings.TrimSuffix(baseURL, "/") + endpoint
		httpReq, reqErr := http.NewRequestWithContext(execCtx.Context, http.MethodPost, targetURL, bytes.NewReader(body))
		if reqErr != nil {
			return nil, nil, false, reqErr
		}
		httpReq = httpReq.WithContext(withCodexRequestModel(httpReq.Context(), model))
		applyCodexHeaders(httpReq, e.cfg, execCtx.Auth, apiKey, false)
		httpReq.Header.Del("OpenAI-Beta")
		httpReq.Header.Set("Accept", "application/json")
		recorder.RecordRequest(targetURL, http.MethodPost, httpReq.Header.Clone(), body)

		httpResp, doErr := httpClient.Do(httpReq) //nolint:bodyclose // closed below on every path.
		if doErr != nil {
			recorder.RecordResponseError(doErr)
			return nil, nil, false, doErr
		}
		observeCodexRateLimits(execCtx.Context, execCtx.Auth, httpReq.URL, httpResp)
		recorder.RecordResponseMetadata(httpResp.StatusCode, httpResp.Header.Clone())

		if httpResp.StatusCode < http.StatusOK || httpResp.StatusCode >= http.StatusMultipleChoices {
			upstreamBody := readUpstreamErrorBody(e.Identifier(), httpResp.Body)
			headers := httpResp.Header.Clone()
			_ = httpResp.Body.Close()
			recorder.AppendResponseChunk(upstreamBody)

			endpointUnavailable := isCodexDirectImagesEndpointUnavailable(httpResp.StatusCode, upstreamBody)
			if endpointUnavailable && !triedUnifiedGenerations {
				// Newer Codex image protocols unify edits under /images/generations.
				// Fall forward once before considering a /responses downgrade.
				endpoint = codexDirectImagesGenerationsPath
				triedUnifiedGenerations = true
				continue
			}
			if endpointUnavailable && !requiresCodexDirectImages(model) && !hasDirectOnlyCodexImageOptions(parsed) {
				return nil, nil, true, nil
			}
			return nil, nil, false, newCodexStatusErr(httpResp.StatusCode, upstreamBody, headers)
		}

		rawBody, readErr := readUpstreamResponseBody(e.Identifier(), httpResp.Body)
		responseHeaders := httpResp.Header.Clone()
		_ = httpResp.Body.Close()
		if readErr != nil {
			recorder.RecordResponseError(readErr)
			return nil, nil, false, readErr
		}
		recorder.AppendResponseChunk(rawBody)

		normalized, parseErr := normalizeCodexDirectImagesResponse(rawBody, parsed)
		if parseErr != nil {
			return nil, nil, false, parseErr
		}
		return normalized, responseHeaders, false, nil
	}
}

// isCodexDirectImagesEndpointUnavailable detects HTTP 404/405 responses that mean
// the direct Images route does not exist on this upstream, excluding explicit
// model_not_found 404s so account/model errors are surfaced without extra hops.
func isCodexDirectImagesEndpointUnavailable(status int, body []byte) bool {
	if status == http.StatusMethodNotAllowed {
		return true
	}
	if status != http.StatusNotFound {
		return false
	}
	return !isCodexModelNotFoundErrorBody(body)
}

func isCodexModelNotFoundErrorBody(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	if gjson.ValidBytes(body) {
		root := gjson.ParseBytes(body)
		for _, path := range []string{"error.code", "code"} {
			if strings.EqualFold(strings.TrimSpace(root.Get(path).String()), "model_not_found") {
				return true
			}
		}
	}
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "model_not_found") ||
		(strings.Contains(lower, "model") && strings.Contains(lower, "does not exist"))
}

func normalizeCodexDirectImagesResponse(body []byte, parsed *codexImageRequest) ([]byte, error) {
	if !gjson.ValidBytes(body) {
		return nil, statusErr{code: http.StatusBadGateway, msg: "invalid Codex Images API JSON response"}
	}
	root := gjson.ParseBytes(body)
	if errObj := root.Get("error"); errObj.Exists() && errObj.IsObject() {
		return nil, codexResponsesFailedStatusErr(body)
	}
	data := root.Get("data")
	if !data.IsArray() {
		return nil, statusErr{code: http.StatusBadGateway, msg: "Codex Images API returned no image output"}
	}
	hasImage := false
	for _, item := range data.Array() {
		if strings.TrimSpace(item.Get("b64_json").String()) != "" || strings.TrimSpace(item.Get("url").String()) != "" {
			hasImage = true
			break
		}
	}
	if !hasImage {
		return nil, statusErr{code: http.StatusBadGateway, msg: "Codex Images API returned no image output"}
	}

	out := append([]byte(nil), body...)
	if parsed != nil && strings.EqualFold(strings.TrimSpace(parsed.ResponseFormat), "url") {
		defaultFormat := strings.TrimSpace(root.Get("output_format").String())
		if defaultFormat == "" {
			defaultFormat = parsed.OutputFormat
		}
		for i, item := range data.Array() {
			b64 := strings.TrimSpace(item.Get("b64_json").String())
			if b64 == "" {
				continue
			}
			format := strings.TrimSpace(item.Get("output_format").String())
			if format == "" {
				format = defaultFormat
			}
			prefix := fmt.Sprintf("data.%d.", i)
			out, _ = sjson.SetBytes(out, prefix+"url", "data:"+codexImageOutputMIMEType(format)+";base64,"+b64)
			out, _ = sjson.DeleteBytes(out, prefix+"b64_json")
		}
	}
	return out, nil
}

func codexImageOutputMIMEType(outputFormat string) string {
	trimmed := strings.TrimSpace(outputFormat)
	if trimmed == "" {
		return "image/png"
	}
	if strings.Contains(trimmed, "/") {
		return trimmed
	}
	switch strings.ToLower(trimmed) {
	case "png":
		return "image/png"
	case "jpg", "jpeg":
		return "image/jpeg"
	case "webp":
		return "image/webp"
	case "gif":
		return "image/gif"
	case "svg":
		return "image/svg+xml"
	default:
		return "image/png"
	}
}
