package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/clientident"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/contentmoderation"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/diagnostics"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/logging"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

func apiKeyFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if value := strings.TrimSpace(contextStringValue(ctx, util.ContextKeyAPIKey)); value != "" {
		return value
	}
	ginCtx, ok := ctx.Value(util.ContextKeyGin).(*gin.Context)
	if !ok || ginCtx == nil {
		return ""
	}
	if v, exists := ginCtx.Get("apiKey"); exists {
		switch value := v.(type) {
		case string:
			return value
		case fmt.Stringer:
			return value.String()
		default:
			return fmt.Sprintf("%v", value)
		}
	}
	return ""
}

// usageRequestClient names the caller of the inbound request ctx serves, for the
// request log's Agent column. Requests without a gateway request behind them
// (internal jobs) have no caller to name.
func usageRequestClient(ctx context.Context) clientident.Client {
	if ctx == nil {
		return clientident.Client{}
	}
	ginCtx, ok := ctx.Value(util.ContextKeyGin).(*gin.Context)
	if !ok || ginCtx == nil || ginCtx.Request == nil {
		return clientident.Client{}
	}
	return clientident.Identify(ginCtx.Request.Header)
}

func usageRequestMetadata(ctx context.Context) (identifier, requestID string, responseStatus int) {
	if ctx == nil {
		return "", "", 0
	}
	requestID = logging.GetRequestID(ctx)
	ginCtx, _ := ctx.Value(util.ContextKeyGin).(*gin.Context)
	if ginCtx == nil {
		return "", requestID, 0
	}
	if requestID == "" {
		requestID = logging.GetGinRequestID(ginCtx)
	}
	path := ginCtx.FullPath()
	method := ""
	if ginCtx.Request != nil {
		if path == "" && ginCtx.Request.URL != nil {
			path = ginCtx.Request.URL.Path
		}
		method = ginCtx.Request.Method
	}
	if path != "" {
		identifier = path
		if method != "" {
			identifier = method + " " + path
		}
	}
	if ginCtx.Writer != nil {
		responseStatus = ginCtx.Writer.Status()
	}
	return identifier, requestID, responseStatus
}

func buildRequestDetailContent(ctx context.Context, includeBodies ...bool) string {
	if ctx == nil {
		return ""
	}
	ginCtx, ok := ctx.Value(util.ContextKeyGin).(*gin.Context)
	if !ok || ginCtx == nil || ginCtx.Request == nil {
		return ""
	}

	req := ginCtx.Request
	includeExchangeBodies := len(includeBodies) == 0 || includeBodies[0]
	var apiRequest any
	var apiResponse any
	if includeExchangeBodies {
		apiRequest = logging.APIRequestSnapshot(ginCtx)
		apiResponse = logging.APIResponseSnapshot(ginCtx)
	}
	clientIP, clientIPSource := requestLogClientIP(ginCtx, req)
	requestURL := *req.URL
	requestURL.RawQuery = util.MaskSensitiveQuery(requestURL.RawQuery)

	client := map[string]any{
		"ip":             clientIP,
		"ip_source":      clientIPSource,
		"remote_addr":    req.RemoteAddr,
		"method":         req.Method,
		"url":            requestURL.String(),
		"path":           requestURL.Path,
		"query":          requestURL.Query(),
		"host":           req.Host,
		"content_length": req.ContentLength,
	}
	if headers := cloneHeaderValues(req.Header); len(headers) > 0 {
		client["headers"] = headers
	}
	if fingerprintHeaders := extractFingerprintHeaders(req.Header); len(fingerprintHeaders) > 0 {
		client["fingerprint_headers"] = fingerprintHeaders
	}

	// Empty exchange sections add a compressed content row cost without carrying
	// diagnostics, so only persist them when an upstream snapshot exists.
	detail := map[string]any{"client": client}
	if requestLog := bytesToString(apiRequest); requestLog != "" {
		detail["upstream"] = map[string]any{"request_log": requestLog}
	}
	if responseLog := bytesToString(apiResponse); responseLog != "" {
		detail["response"] = map[string]any{"upstream_log": responseLog}
	}
	if egress := requestLogEgressFromContext(ginCtx); len(egress) > 0 {
		detail["egress"] = egress
	}
	if timing := upstreamTimingFromContext(ginCtx); len(timing) > 0 {
		detail["upstream_timing"] = timing
	}
	// Whether the Codex turn went upstream as an increment, and why not.
	if incremental := codexIncrementalRecordFromContext(ginCtx); len(incremental) > 0 {
		detail["codex_incremental"] = incremental
	}
	// Inline image file_id substitution counts only, never file IDs.
	if imageFiles := codexImageFilesRecordFromContext(ginCtx); len(imageFiles) > 0 {
		detail["codex_image_files"] = imageFiles
	}
	if diagnostic := diagnostics.FromGin(ginCtx); diagnostic != nil {
		if snapshot := diagnostic.Snapshot(); !snapshot.IsZero() {
			detail["diagnostic"] = snapshot
		}
	}
	if moderation, ok := contentmoderation.RuntimeSnapshotFromGin(ginCtx); ok {
		detail["moderation"] = moderation
	}
	// Only a request the word guard acted on (or filtered the reply of) is kept;
	// the snapshot may still be counting reply hits, and marshals itself safely.
	if wordGuard, ok := contentmoderation.WordGuardSnapshotFromGin(ginCtx); ok {
		detail["word_guard"] = wordGuard
	}
	// What secret masking replaced or refused: counts and kinds, never a value.
	if masking, ok := contentmoderation.SecretMaskingSnapshotFromGin(ginCtx); ok {
		detail["secret_masking"] = masking
	}

	data, err := json.Marshal(detail)
	if err != nil {
		return ""
	}
	return string(data)
}

func requestLogClientIP(ginCtx *gin.Context, req *http.Request) (string, string) {
	if ip, source := util.ForwardedClientIP(req); ip != "" {
		return ip, source
	}
	if ginCtx != nil {
		if ip := strings.TrimSpace(ginCtx.ClientIP()); ip != "" {
			return ip, "client_ip"
		}
	}
	if req != nil {
		if ip := util.RemoteAddrIP(req.RemoteAddr); ip != "" {
			return ip, "remote_addr"
		}
	}
	return "", ""
}

func bytesToString(value any) string {
	data, ok := value.([]byte)
	if !ok || len(data) == 0 {
		return ""
	}
	return string(data)
}

func requestLogEgressFromContext(ginCtx *gin.Context) map[string]any {
	if ginCtx == nil {
		return nil
	}
	value, exists := ginCtx.Get(requestLogEgressRouteKey)
	if !exists {
		return nil
	}
	route, ok := value.(requestLogEgressRoute)
	if !ok {
		return nil
	}
	return requestLogEgressRouteMap(route)
}

const redactedRequestDetailHeaderValue = "<redacted>"

func cloneHeaderValues(headers http.Header) map[string][]string {
	if len(headers) == 0 {
		return map[string][]string{}
	}
	out := make(map[string][]string, len(headers))
	for key, values := range headers {
		out[key] = cloneRequestDetailHeaderValues(key, values)
	}
	return out
}

// Persisted request details use full redaction because even partially masked
// credentials should not remain reusable from the request log database.
func cloneRequestDetailHeaderValues(key string, values []string) []string {
	copied := make([]string, len(values))
	if isSensitiveRequestDetailHeader(key) {
		for index := range copied {
			copied[index] = redactedRequestDetailHeaderValue
		}
		return copied
	}
	copy(copied, values)
	return copied
}

func isSensitiveRequestDetailHeader(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	switch normalized {
	case "authorization", "proxy-authorization", "cookie", "set-cookie":
		return true
	}
	return strings.Contains(normalized, "api-key") ||
		strings.Contains(normalized, "apikey") ||
		strings.Contains(normalized, "token") ||
		strings.Contains(normalized, "secret") ||
		strings.Contains(normalized, "credential")
}

func extractFingerprintHeaders(headers http.Header) map[string][]string {
	out := make(map[string][]string)
	for key, values := range headers {
		normalized := strings.ToLower(strings.TrimSpace(key))
		if normalized == "" {
			continue
		}
		if normalized == "user-agent" ||
			strings.Contains(normalized, "session") ||
			strings.Contains(normalized, "version") ||
			strings.Contains(normalized, "originator") ||
			strings.Contains(normalized, "codex") ||
			strings.Contains(normalized, "claude") ||
			strings.Contains(normalized, "gemini") ||
			strings.HasPrefix(normalized, "x-") {
			out[key] = cloneRequestDetailHeaderValues(key, values)
		}
	}
	return out
}

func contextStringValue(ctx context.Context, key any) string {
	if ctx == nil {
		return ""
	}
	switch value := ctx.Value(key).(type) {
	case string:
		return value
	case fmt.Stringer:
		return value.String()
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", value)
	}
}

// firstTokenLatencyMsFromContext is how long the client waited for the first
// chunk of the answer, or 0 when there is no client response to time.
//
// answeredMs is the attempt's duration when it answered a streaming client, else
// 0. An answer that arrives in one piece is accounted for before its first chunk
// has reached the client; its first token then came with the whole answer.
func firstTokenLatencyMsFromContext(ctx context.Context, requestedAt time.Time, answeredMs int64) int64 {
	if ctx == nil || requestedAt.IsZero() {
		return 0
	}
	ginCtx, ok := ctx.Value(util.ContextKeyGin).(*gin.Context)
	if !ok || ginCtx == nil {
		return 0
	}
	value, _ := ginCtx.Get(util.GinKeyFirstResponseAt)
	firstResponseAt, ok := value.(time.Time)
	if !ok || firstResponseAt.IsZero() {
		return answeredMs
	}
	latencyMs := firstResponseAt.Sub(requestedAt).Milliseconds()
	if latencyMs < 0 {
		return 0
	}
	return latencyMs
}

func resolveUsageSource(auth *cliproxyauth.Auth, ctxAPIKey string) string {
	if auth != nil {
		provider := strings.TrimSpace(auth.Provider)
		if strings.EqualFold(provider, "gemini-cli") {
			if id := strings.TrimSpace(auth.ID); id != "" {
				return id
			}
		}
		if strings.EqualFold(provider, "vertex") {
			if auth.Metadata != nil {
				if projectID, ok := auth.Metadata["project_id"].(string); ok {
					if trimmed := strings.TrimSpace(projectID); trimmed != "" {
						return trimmed
					}
				}
				if project, ok := auth.Metadata["project"].(string); ok {
					if trimmed := strings.TrimSpace(project); trimmed != "" {
						return trimmed
					}
				}
			}
		}
		if _, value := auth.AccountInfo(); value != "" {
			return strings.TrimSpace(value)
		}
		if auth.Metadata != nil {
			if email, ok := auth.Metadata["email"].(string); ok {
				if trimmed := strings.TrimSpace(email); trimmed != "" {
					return trimmed
				}
			}
		}
		if auth.Attributes != nil {
			if key := strings.TrimSpace(auth.Attributes["api_key"]); key != "" {
				return key
			}
		}
	}
	if trimmed := strings.TrimSpace(ctxAPIKey); trimmed != "" {
		return trimmed
	}
	return ""
}
