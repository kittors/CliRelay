package openai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	internalrouting "github.com/router-for-me/CLIProxyAPI/v6/internal/routing"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	openAIImageGenerationAlt = "images/generations"
	openAIImageEditsAlt      = "images/edits"
	openAIImageMaxUploadSize = 20 << 20
	openAIImageMaxN          = 4
)

type OpenAIImagesAPIHandler struct {
	*handlers.BaseAPIHandler
}

func NewOpenAIImagesAPIHandler(apiHandlers *handlers.BaseAPIHandler) *OpenAIImagesAPIHandler {
	return &OpenAIImagesAPIHandler{BaseAPIHandler: apiHandlers}
}

func (h *OpenAIImagesAPIHandler) Generations(c *gin.Context) {
	rawJSON, ok := readOpenAIImageRequest(c, false)
	if !ok {
		return
	}
	h.executeImages(c, rawJSON, openAIImageGenerationAlt)
}

func (h *OpenAIImagesAPIHandler) Edits(c *gin.Context) {
	rawJSON, ok := readOpenAIImageRequest(c, true)
	if !ok {
		return
	}
	h.executeImages(c, rawJSON, openAIImageEditsAlt)
}

func (h *OpenAIImagesAPIHandler) executeImages(c *gin.Context, rawJSON []byte, alt string) {
	modelName := strings.TrimSpace(gjson.GetBytes(rawJSON, "model").String())
	if modelName == "" {
		modelName = openAIImageModelID
		if updated, err := sjson.SetBytes(rawJSON, "model", modelName); err == nil {
			rawJSON = updated
		}
	}
	provider := openAIImageGenerationProvider(modelName)
	if provider == "" {
		writeOpenAIImagesError(c, http.StatusBadRequest, "invalid_request_error", fmt.Sprintf("model %q is not a supported image generation model", modelName))
		return
	}
	imageCount, countErr := openAIImageRequestCount(rawJSON)
	if countErr != nil {
		writeOpenAIImagesError(c, http.StatusBadRequest, "invalid_request_error", countErr.Error())
		return
	}

	cliCtx := context.WithValue(c.Request.Context(), util.ContextKeyGin, c)
	meta := requestImageExecutionMetadata(c)
	if h.AuthManager == nil {
		writeOpenAIImagesError(c, http.StatusInternalServerError, "server_error", "authentication manager not initialized")
		return
	}

	stopKeepAlive := h.StartNonStreamingKeepAlive(c, cliCtx)
	defer stopKeepAlive()

	payloads := make([][]byte, 0, imageCount)
	var responseHeaders http.Header
	// The client sent one request; n > 1 only means it is run as n executions of
	// one image each. The request guard looks at the prompt once, not n times: the
	// first execution's metadata holds what it decided, and the others are given
	// that.
	var firstMeta map[string]any
	for i := 0; i < imageCount; i++ {
		execPayload := rawJSON
		if imageCount > 1 {
			var setErr error
			execPayload, setErr = sjson.SetBytes(rawJSON, "n", 1)
			if setErr != nil {
				writeOpenAIImagesError(c, http.StatusBadRequest, "invalid_request_error", "invalid image generation request")
				return
			}
		}
		execMeta := cloneImageExecutionMetadata(meta)
		coreauth.ShareRequestGuardOutcome(execMeta, firstMeta)
		if firstMeta == nil {
			firstMeta = execMeta
		}
		resp, err := h.AuthManager.Execute(cliCtx, []string{provider}, coreexecutor.Request{
			Model:   modelName,
			Payload: execPayload,
			Format:  sdktranslator.FromString("openai"),
		}, coreexecutor.Options{
			Alt:             alt,
			OriginalRequest: rawJSON,
			SourceFormat:    sdktranslator.FromString("openai"),
			Metadata:        execMeta,
		})
		if err != nil {
			status := http.StatusBadGateway
			if statusErr, ok := err.(coreexecutor.StatusError); ok && statusErr.StatusCode() > 0 {
				status = statusErr.StatusCode()
			}
			writeOpenAIImagesError(c, status, errorTypeForStatus(status), err.Error())
			return
		}
		if responseHeaders == nil {
			responseHeaders = resp.Headers
		}
		payloads = append(payloads, resp.Payload)
	}
	payload, err := mergeOpenAIImageResponses(payloads)
	if err != nil {
		writeOpenAIImagesError(c, http.StatusBadGateway, "server_error", err.Error())
		return
	}

	handlers.WriteUpstreamHeaders(c.Writer.Header(), responseHeaders)
	c.Data(http.StatusOK, "application/json; charset=utf-8", payload)
}

func openAIImageRequestCount(rawJSON []byte) (int, error) {
	nResult := gjson.GetBytes(rawJSON, "n")
	if !nResult.Exists() || nResult.Type == gjson.Null {
		return 1, nil
	}
	if nResult.Type != gjson.Number {
		return 0, fmt.Errorf("n must be a number")
	}
	n := int(nResult.Int())
	if n < 1 || n > openAIImageMaxN {
		return 0, fmt.Errorf("n must be between 1 and %d", openAIImageMaxN)
	}
	return n, nil
}

func cloneImageExecutionMetadata(meta map[string]any) map[string]any {
	if len(meta) == 0 {
		return nil
	}
	out := make(map[string]any, len(meta))
	for key, value := range meta {
		out[key] = value
	}
	return out
}

func mergeOpenAIImageResponses(payloads [][]byte) ([]byte, error) {
	if len(payloads) == 0 {
		return nil, fmt.Errorf("image generation returned no responses")
	}
	if len(payloads) == 1 {
		return payloads[0], nil
	}
	var merged map[string]json.RawMessage
	if err := json.Unmarshal(payloads[0], &merged); err != nil {
		return nil, fmt.Errorf("parse image generation response: %w", err)
	}
	data := make([]json.RawMessage, 0, len(payloads))
	for _, payload := range payloads {
		var item struct {
			Data []json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(payload, &item); err != nil {
			return nil, fmt.Errorf("parse image generation response: %w", err)
		}
		data = append(data, item.Data...)
	}
	encodedData, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("encode image generation response: %w", err)
	}
	merged["data"] = encodedData
	return json.Marshal(merged)
}

func readOpenAIImageRequest(c *gin.Context, requireImageFile bool) ([]byte, bool) {
	contentType := strings.TrimSpace(c.GetHeader("Content-Type"))
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err == nil && strings.EqualFold(mediaType, "multipart/form-data") {
		payload, parseErr := buildOpenAIImagePayloadFromMultipart(c, requireImageFile)
		if parseErr != nil {
			writeOpenAIImagesError(c, http.StatusBadRequest, "invalid_request_error", parseErr.Error())
			return nil, false
		}
		return payload, true
	}
	rawJSON, ok := handlers.ReadJSONRequestBody(c)
	if !ok {
		return nil, false
	}
	return rawJSON, true
}

func buildOpenAIImagePayloadFromMultipart(c *gin.Context, requireImageFile bool) ([]byte, error) {
	if err := c.Request.ParseMultipartForm(openAIImageMaxUploadSize); err != nil {
		return nil, fmt.Errorf("invalid multipart body")
	}
	form := c.Request.MultipartForm
	if form == nil {
		return nil, fmt.Errorf("invalid multipart body")
	}
	defer func() {
		_ = form.RemoveAll()
	}()
	payload := map[string]any{
		"model":  firstOpenAIImagesFormValue(form.Value, "model", "gpt-image-2"),
		"prompt": firstOpenAIImagesFormValue(form.Value, "prompt", ""),
	}
	// aspect_ratio and image_size shape Gemini image models, which take no
	// WIDTHxHEIGHT size of their own.
	for _, field := range []string{"size", "quality", "complexity", "response_format", "background", "output_format", "moderation", "input_fidelity", "style", "aspect_ratio", "image_size"} {
		if value := firstOpenAIImagesFormValue(form.Value, field, ""); value != "" {
			payload[field] = value
		}
	}
	for _, field := range []string{"output_compression", "partial_images", "frame_count", "frame_duration_ms"} {
		if value := firstOpenAIImagesFormValue(form.Value, field, ""); value != "" {
			parsed, err := strconv.Atoi(value)
			if err != nil {
				return nil, fmt.Errorf("%s must be a positive integer", field)
			}
			payload[field] = parsed
		}
	}
	if svgValue := firstOpenAIImagesFormValue(form.Value, "svg", ""); svgValue != "" {
		if !gjson.Valid(svgValue) || !gjson.Parse(svgValue).IsObject() {
			return nil, fmt.Errorf("svg must be a JSON object")
		}
		payload["svg"] = json.RawMessage(svgValue)
	}
	if value := firstOpenAIImagesFormValue(form.Value, "n", ""); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil {
			return nil, fmt.Errorf("n must be a positive integer")
		}
		payload["n"] = n
	}
	files := append([]*multipart.FileHeader(nil), form.File["image"]...)
	files = append(files, form.File["images"]...)
	for key, value := range form.File {
		if strings.HasPrefix(key, "image[") || strings.HasPrefix(key, "images[") {
			files = append(files, value...)
		}
	}
	if len(files) == 0 && requireImageFile {
		return nil, fmt.Errorf("image file is required")
	}
	uploads := make([]map[string]any, 0, len(files))
	for _, fileHeader := range files {
		if fileHeader == nil {
			continue
		}
		if fileHeader.Size > openAIImageMaxUploadSize {
			return nil, fmt.Errorf("image file is too large")
		}
		file, err := fileHeader.Open()
		if err != nil {
			return nil, fmt.Errorf("read image file: %w", err)
		}
		data, err := io.ReadAll(io.LimitReader(file, openAIImageMaxUploadSize+1))
		_ = file.Close()
		if err != nil {
			return nil, fmt.Errorf("read image file: %w", err)
		}
		if len(data) == 0 {
			return nil, fmt.Errorf("image file is empty")
		}
		if len(data) > openAIImageMaxUploadSize {
			return nil, fmt.Errorf("image file is too large")
		}
		contentType := strings.TrimSpace(fileHeader.Header.Get("Content-Type"))
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		uploads = append(uploads, map[string]any{
			"file_name":    fileHeader.Filename,
			"content_type": contentType,
			"data_base64":  base64.StdEncoding.EncodeToString(data),
		})
	}
	if len(uploads) > 0 {
		payload["image_files"] = uploads
	}
	if maskFiles := form.File["mask"]; len(maskFiles) > 0 && maskFiles[0] != nil {
		maskFile, err := buildOpenAIImageUploadPayload(maskFiles[0])
		if err != nil {
			return nil, err
		}
		payload["mask_file"] = maskFile
	}
	if markupFiles := form.File["markup"]; len(markupFiles) > 0 && markupFiles[0] != nil {
		markupFile, err := buildOpenAIImageUploadPayload(markupFiles[0])
		if err != nil {
			return nil, err
		}
		payload["markup_file"] = markupFile
	}
	return json.Marshal(payload)
}

func buildOpenAIImageUploadPayload(fileHeader *multipart.FileHeader) (map[string]any, error) {
	if fileHeader == nil {
		return nil, fmt.Errorf("image file is required")
	}
	if fileHeader.Size > openAIImageMaxUploadSize {
		return nil, fmt.Errorf("image file is too large")
	}
	file, err := fileHeader.Open()
	if err != nil {
		return nil, fmt.Errorf("read image file: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(file, openAIImageMaxUploadSize+1))
	_ = file.Close()
	if err != nil {
		return nil, fmt.Errorf("read image file: %w", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("image file is empty")
	}
	if len(data) > openAIImageMaxUploadSize {
		return nil, fmt.Errorf("image file is too large")
	}
	contentType := strings.TrimSpace(fileHeader.Header.Get("Content-Type"))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	return map[string]any{
		"file_name":    fileHeader.Filename,
		"content_type": contentType,
		"data_base64":  base64.StdEncoding.EncodeToString(data),
	}, nil
}

func firstOpenAIImagesFormValue(values map[string][]string, key, fallback string) string {
	for _, value := range values[key] {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return fallback
}

// ginRequestContext carries the gin context down to the executor layer, which needs
// it for request-scoped logging and routing metadata. It lives beside the image
// handler because that file already carries the internal util import the SDK
// boundary check pins per file.
func ginRequestContext(c *gin.Context) context.Context {
	return context.WithValue(c.Request.Context(), util.ContextKeyGin, c)
}

func requestImageExecutionMetadata(c *gin.Context) map[string]any {
	meta := map[string]any{
		coreexecutor.SinglePickMetadataKey: true,
	}
	if tenantValue, exists := c.Get("tenantID"); exists {
		if tenantID, ok := tenantValue.(string); ok && strings.TrimSpace(tenantID) != "" {
			meta[coreexecutor.TenantMetadataKey] = strings.TrimSpace(tenantID)
		}
	}
	if metadataVal, exists := c.Get("accessMetadata"); exists {
		metadata, _ := metadataVal.(map[string]string)
		coreexecutor.CopyAccessSelectionScope(metadata, meta)
	}
	if routeVal, exists := c.Get(internalrouting.GinPathRouteContextKey); exists {
		if route, ok := routeVal.(*internalrouting.PathRouteContext); ok && route != nil {
			if group := strings.TrimSpace(route.Group); group != "" {
				meta[coreexecutor.RouteGroupMetadataKey] = group
			}
			if fallback := strings.TrimSpace(route.Fallback); fallback != "" {
				meta[coreexecutor.RouteFallbackMetadataKey] = fallback
			}
		}
	}
	return meta
}

func errorTypeForStatus(status int) string {
	switch {
	case status == http.StatusUnauthorized:
		return "authentication_error"
	case status >= http.StatusBadRequest && status < http.StatusInternalServerError:
		return "invalid_request_error"
	default:
		return "server_error"
	}
}

func writeOpenAIImagesError(c *gin.Context, status int, errorType string, message string) {
	c.JSON(status, handlers.ErrorResponse{
		Error: handlers.ErrorDetail{
			Message: strings.TrimSpace(message),
			Type:    errorType,
		},
	})
}
