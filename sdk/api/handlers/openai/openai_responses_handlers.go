// Package openai provides HTTP handlers for OpenAIResponses API endpoints.
// This package implements the OpenAIResponses-compatible API interface, including model listing
// and chat completion functionality. It supports both streaming and non-streaming responses,
// and manages a pool of clients to interact with backend services.
// The handlers translate OpenAIResponses API requests to the appropriate backend format and
// convert responses back to OpenAIResponses-compatible format.
package openai

import (
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	. "github.com/router-for-me/CLIProxyAPI/v6/internal/constant"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/interfaces"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/api/handlers"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// OpenAIResponsesAPIHandler contains the handlers for OpenAIResponses API endpoints.
// It holds a pool of clients to interact with the backend service.
type OpenAIResponsesAPIHandler struct {
	*handlers.BaseAPIHandler
}

// NewOpenAIResponsesAPIHandler creates a new OpenAIResponses API handlers instance.
// It takes an BaseAPIHandler instance as input and returns an OpenAIResponsesAPIHandler.
//
// Parameters:
//   - apiHandlers: The base API handlers instance
//
// Returns:
//   - *OpenAIResponsesAPIHandler: A new OpenAIResponses API handlers instance
func NewOpenAIResponsesAPIHandler(apiHandlers *handlers.BaseAPIHandler) *OpenAIResponsesAPIHandler {
	return &OpenAIResponsesAPIHandler{
		BaseAPIHandler: apiHandlers,
	}
}

// HandlerType returns the identifier for this handler implementation.
func (h *OpenAIResponsesAPIHandler) HandlerType() string {
	return OpenaiResponse
}

// Models returns the OpenAIResponses-compatible model metadata supported by this handler.
func (h *OpenAIResponsesAPIHandler) Models() []map[string]any {
	// Get dynamic models from the global registry
	modelRegistry := registry.GetGlobalRegistry()
	return modelRegistry.GetAvailableModels("openai")
}

// OpenAIResponsesModels handles the /v1/models endpoint.
// It returns a list of available AI models with their capabilities
// and specifications in OpenAIResponses-compatible format.
func (h *OpenAIResponsesAPIHandler) OpenAIResponsesModels(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"object": "list",
		"data":   h.Models(),
	})
}

// Responses handles the /v1/responses endpoint.
// It determines whether the request is for a streaming or non-streaming response
// and calls the appropriate handler based on the model provider.
//
// Parameters:
//   - c: The Gin context containing the HTTP request and response
func (h *OpenAIResponsesAPIHandler) Responses(c *gin.Context) {
	rawJSON, ok := handlers.ReadJSONRequestBody(c)
	if !ok {
		return
	}
	rawJSON, _, _ = rewriteCcSwitchOpenAIRequestModel(rawJSON, c)

	// Check if the client requested a streaming response.
	streamResult := gjson.GetBytes(rawJSON, "stream")
	if streamResult.Type == gjson.True {
		h.handleStreamingResponse(c, rawJSON)
	} else {
		h.handleNonStreamingResponse(c, rawJSON)
	}
}

func (h *OpenAIResponsesAPIHandler) Compact(c *gin.Context) {
	rawJSON, ok := handlers.ReadJSONRequestBody(c)
	if !ok {
		return
	}
	rawJSON, _, _ = rewriteCcSwitchOpenAIRequestModel(rawJSON, c)

	streamResult := gjson.GetBytes(rawJSON, "stream")
	if streamResult.Type == gjson.True {
		c.JSON(http.StatusBadRequest, handlers.ErrorResponse{
			Error: handlers.ErrorDetail{
				Message: "Streaming not supported for compact responses",
				Type:    "invalid_request_error",
			},
		})
		return
	}
	if streamResult.Exists() {
		if updated, err := sjson.DeleteBytes(rawJSON, "stream"); err == nil {
			rawJSON = updated
		}
	}

	c.Header("Content-Type", "application/json")
	modelName := gjson.GetBytes(rawJSON, "model").String()
	cliCtx, cliCancel := h.GetContextWithCancel(h, c, c.Request.Context())
	stopKeepAlive := h.StartNonStreamingKeepAlive(c, cliCtx)
	resp, upstreamHeaders, errMsg := h.ExecuteWithAuthManager(cliCtx, h.HandlerType(), modelName, rawJSON, "responses/compact")
	stopKeepAlive()
	if errMsg != nil {
		h.WriteErrorResponseAs(c, errMsg, handlers.ErrorFormatOpenAI)
		cliCancel(errMsg.Error)
		return
	}
	handlers.WriteUpstreamHeaders(c.Writer.Header(), upstreamHeaders)
	_, _ = c.Writer.Write(resp)
	cliCancel()
}

// handleNonStreamingResponse handles non-streaming chat completion responses
// for Gemini models. It selects a client from the pool, sends the request, and
// aggregates the response before sending it back to the client in OpenAIResponses format.
//
// Parameters:
//   - c: The Gin context containing the HTTP request and response
//   - rawJSON: The raw JSON bytes of the OpenAIResponses-compatible request
func (h *OpenAIResponsesAPIHandler) handleNonStreamingResponse(c *gin.Context, rawJSON []byte) {
	c.Header("Content-Type", "application/json")

	modelName := gjson.GetBytes(rawJSON, "model").String()
	cliCtx, cliCancel := h.GetContextWithCancel(h, c, c.Request.Context())
	stopKeepAlive := h.StartNonStreamingKeepAlive(c, cliCtx)

	resp, upstreamHeaders, errMsg := h.ExecuteWithAuthManager(cliCtx, h.HandlerType(), modelName, rawJSON, "")
	stopKeepAlive()
	if errMsg != nil {
		h.WriteErrorResponseAs(c, errMsg, handlers.ErrorFormatOpenAI)
		cliCancel(errMsg.Error)
		return
	}
	handlers.WriteUpstreamHeaders(c.Writer.Header(), upstreamHeaders)
	_, _ = c.Writer.Write(resp)
	cliCancel()
}

// handleStreamingResponse handles streaming responses for Gemini models.
// It establishes a streaming connection with the backend service and forwards
// the response chunks to the client in real-time using Server-Sent Events.
//
// Parameters:
//   - c: The Gin context containing the HTTP request and response
//   - rawJSON: The raw JSON bytes of the OpenAIResponses-compatible request
func (h *OpenAIResponsesAPIHandler) handleStreamingResponse(c *gin.Context, rawJSON []byte) {
	// Get the http.Flusher interface to manually flush the response.
	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.JSON(http.StatusInternalServerError, handlers.ErrorResponse{
			Error: handlers.ErrorDetail{
				Message: "Streaming not supported",
				Type:    "server_error",
			},
		})
		return
	}

	// New core execution path
	modelName := gjson.GetBytes(rawJSON, "model").String()
	cliCtx, cliCancel := h.GetContextWithCancel(h, c, c.Request.Context())
	dataChan, upstreamHeaders, errChan, startErr := h.StartStreamWithAuthManager(cliCtx, h.HandlerType(), modelName, rawJSON, "")
	if startErr != nil {
		h.WriteErrorResponseAs(c, startErr, handlers.ErrorFormatOpenAI)
		cliCancel(startErr.Error)
		return
	}

	handlers.PrepareStreamingResponse(c)
	handlers.WriteUpstreamHeaders(c.Writer.Header(), upstreamHeaders)

	// Stream directly — SSE headers are already sent so the client knows the
	// connection is alive. ForwardStream handles keepalive pings and error
	// events within the stream.
	h.forwardResponsesStream(c, flusher, func(err error) { cliCancel(err) }, dataChan, errChan)
}

// responsesStreamReplyIdentity remembers which reply an event stream is
// producing, so a terminal failure event can name it.
type responsesStreamReplyIdentity struct {
	id        string
	model     string
	createdAt int64
	terminal  bool
}

func (r *responsesStreamReplyIdentity) observePayload(payload []byte) {
	if r == nil || len(payload) == 0 || !gjson.ValidBytes(payload) {
		return
	}
	switch gjson.GetBytes(payload, "type").String() {
	case "response.created", "response.in_progress":
		if id := gjson.GetBytes(payload, "response.id").String(); id != "" {
			r.id = id
		}
		if model := gjson.GetBytes(payload, "response.model").String(); model != "" {
			r.model = model
		}
		if createdAt := gjson.GetBytes(payload, "response.created_at").Int(); createdAt > 0 {
			r.createdAt = createdAt
		}
	case "response.completed", "response.incomplete", "response.failed":
		r.terminal = true
	}
}

func responsesSSEErrorFallbackStatus(payload []byte) int {
	errType := gjson.GetBytes(payload, "error.type").String()
	errCode := gjson.GetBytes(payload, "error.code").String()
	if errCode == "" {
		errCode = gjson.GetBytes(payload, "code").String()
	}
	switch errCode {
	case "server_is_overloaded", "service_unavailable":
		return http.StatusServiceUnavailable
	case "rate_limit_exceeded":
		return http.StatusTooManyRequests
	}
	switch errType {
	case "service_unavailable_error":
		return http.StatusServiceUnavailable
	case "rate_limit_error":
		return http.StatusTooManyRequests
	case "invalid_request_error":
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}

func (h *OpenAIResponsesAPIHandler) forwardResponsesStream(c *gin.Context, flusher http.Flusher, cancel func(error), data <-chan []byte, errs <-chan *interfaces.ErrorMessage) {
	terminalErrorForwarded := false
	identity := &responsesStreamReplyIdentity{}
	h.ForwardStream(c, flusher, cancel, data, errs, handlers.StreamForwardOptions{
		WriteChunk: func(chunk []byte) {
			for _, frame := range splitResponsesSSEFrames(chunk) {
				eventType := ""
				if len(frame.payload) > 0 && gjson.ValidBytes(frame.payload) {
					eventType = gjson.GetBytes(frame.payload, "type").String()
				}
				switch eventType {
				case "error":
					if identity.terminal {
						continue
					}
					status := responsesSSEErrorFallbackStatus(frame.payload)
					if failed := handlers.BuildOpenAIResponsesStreamFailedChunk(status, string(frame.payload), identity.id, identity.model, identity.createdAt, 0); len(failed) > 0 {
						_, _ = fmt.Fprintf(c.Writer, "event: response.failed\ndata: %s\n\n", string(failed))
					}
					identity.terminal = true
					terminalErrorForwarded = true
					writeResponsesSSEChunk(c.Writer, frame.raw)
				case "response.failed":
					if identity.terminal {
						continue
					}
					identity.terminal = true
					terminalErrorForwarded = true
					writeResponsesSSEChunk(c.Writer, frame.raw)
				default:
					identity.observePayload(frame.payload)
					writeResponsesSSEChunk(c.Writer, frame.raw)
				}
			}
		},
		WriteTerminalError: func(errMsg *interfaces.ErrorMessage) {
			if errMsg == nil || terminalErrorForwarded || identity.terminal {
				return
			}
			status := http.StatusInternalServerError
			if errMsg.StatusCode > 0 {
				status = errMsg.StatusCode
			}
			errText := http.StatusText(status)
			if errMsg.Error != nil && errMsg.Error.Error() != "" {
				errText = errMsg.Error.Error()
			}
			// A Responses client only finishes a turn on a response.* terminal
			// event. Without it Codex reports "stream closed before
			// response.completed" and hides the real reason (for example an
			// overloaded upstream), so send the failure as a terminal event too.
			if failed := handlers.BuildOpenAIResponsesStreamFailedChunk(status, errText, identity.id, identity.model, identity.createdAt, 0); len(failed) > 0 {
				_, _ = fmt.Fprintf(c.Writer, "event: response.failed\ndata: %s\n\n", string(failed))
			}
			chunk := handlers.BuildOpenAIResponsesStreamErrorChunk(status, errText, 0)
			_, _ = fmt.Fprintf(c.Writer, "event: error\ndata: %s\n\n", string(chunk))
		},
	})
}
