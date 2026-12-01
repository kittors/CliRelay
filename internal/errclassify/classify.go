package errclassify

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/egressbreaker"
)

// 统一结构化错误码：出站代理层（8 类）+ 上游与账号探测层（6+ 类）。
const (
	// 出站代理层（8 类）
	CodeProxyAuthFailed        = "proxy_auth_failed"
	CodeProxyBreakerOpen       = "proxy_breaker_open"
	CodeProxyTimeout           = "proxy_timeout"
	CodeProxyConnectionRefused = "proxy_connection_refused"
	CodeProxyDNSFailed         = "proxy_dns_failed"
	CodeProxyTLSFailed         = "proxy_tls_failed"
	CodeProxyUnreachable       = "proxy_unreachable"
	CodeProxyInvalidURL        = "proxy_invalid_url"

	// 上游与账号探测层（6+ 类）
	CodeUpstreamUnauthorized     = "upstream_unauthorized"
	CodeUpstreamForbidden        = "upstream_forbidden"
	CodeUpstreamRateLimited      = "upstream_rate_limited"
	CodeUpstreamServerError      = "upstream_server_error"
	CodeUpstreamTimeout          = "upstream_timeout"
	CodeUpstreamConnectionFailed = "upstream_connection_failed"
	CodeUpstreamBadRequest       = "upstream_bad_request"

	CodeRequestCanceled = "request_canceled"
)

// Context 为分类器补充可排查但零泄密的上下文（代理 ID/名称、脱敏终点、HTTP 状态码等）。
type Context struct {
	ProxyID       string
	ProxyName     string
	ProxyEndpoint string
	UsingProxy    bool
	HTTPStatus    int
	Provider      string
}

// ClassifiedError 是全站统一的结构化脱敏错误结果。
type ClassifiedError struct {
	Code       string
	Summary    string
	Detail     string
	Suggestion string
	HTTPStatus int
	ProxyID    string
	ProxyName  string
	Details    map[string]any
}

// HTTPStatusError 用于携带上游 HTTP 状态码及脱敏后的响应摘要，避免被拍扁成裸数字或笼统文案。
type HTTPStatusError struct {
	StatusCode int
	Summary    string
	Err        error
}

func (e *HTTPStatusError) Error() string {
	if e == nil {
		return ""
	}
	summary := SanitizeText(e.Summary)
	if summary != "" {
		return fmt.Sprintf("upstream http %d: %s", e.StatusCode, summary)
	}
	return fmt.Sprintf("upstream http %d", e.StatusCode)
}

func (e *HTTPStatusError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// AsHTTPStatusError 从错误链中提取结构化 HTTP 状态错误。
func AsHTTPStatusError(err error) (*HTTPStatusError, bool) {
	var target *HTTPStatusError
	if errors.As(err, &target) && target != nil && target.StatusCode > 0 {
		return target, true
	}
	return nil, false
}

var (
	httpStatusTextPattern = regexp.MustCompile(`(?i)\b(?:upstream\s+http|http(?:\s+status)?|status(?:\s+code)?)\s*[:=]?\s*([45]\d{2})\b`)
	retryInSecondsPattern = regexp.MustCompile(`(?i)retry\s+in\s+(\d+)\s*s`)
)

// Classify 将底层 Go error（网络、代理、熔断、URL 校验、上游 HTTP 状态等）归类为
// 稳定机器码 + 脱敏精准摘要 + 下一步排查建议。
func Classify(err error, ctx Context) ClassifiedError {
	ctx.ProxyID = strings.TrimSpace(ctx.ProxyID)
	ctx.ProxyName = strings.TrimSpace(ctx.ProxyName)
	ctx.ProxyEndpoint = MaskURL(ctx.ProxyEndpoint)
	if ctx.ProxyID != "" || ctx.ProxyName != "" || ctx.ProxyEndpoint != "" {
		ctx.UsingProxy = true
	}

	if err == nil {
		if ctx.HTTPStatus >= 400 {
			return classifyHTTPStatus(ctx.HTTPStatus, "", ctx)
		}
		return buildClassified(CodeUpstreamConnectionFailed, "上游请求失败，请检查网络连接与代理配置后重试", "", "请检查服务网络状态或代理配置后重试", ctx, nil)
	}

	if errors.Is(err, context.Canceled) {
		return buildClassified(CodeRequestCanceled, "请求已被取消", SanitizeText(err.Error()), "请重新发起操作", ctx, nil)
	}

	if urlErr, ok := AsURLValidationError(err); ok {
		code := urlErr.Code
		if code == "" {
			if ctx.UsingProxy {
				code = CodeProxyInvalidURL
			} else {
				code = "invalid_url"
			}
		}
		details := urlErr.Details()
		return buildClassified(code, urlErr.Message, urlErr.Detail, "请修正地址格式后重试", ctx, details)
	}

	sanitized := SanitizeText(err.Error())
	lower := strings.ToLower(sanitized)

	// 1. 优先识别出口熔断器错误（含熔断拒绝与已标记的代理故障）
	if breakerErr, ok := egressbreaker.AsError(err); ok {
		return classifyBreakerError(breakerErr, sanitized, ctx)
	}
	if fault := egressbreaker.FaultOf(err); fault != egressbreaker.FaultNone {
		return classifyProxyFault(fault, err, sanitized, lower, ctx)
	}

	// 2. 识别结构化或文本携带的 HTTP 状态码（优先处理 407 代理认证与 401/403/429/5xx 上游状态）
	if httpErr, ok := AsHTTPStatusError(err); ok {
		return classifyHTTPStatus(httpErr.StatusCode, SanitizeText(httpErr.Summary), ctx)
	}
	if ctx.HTTPStatus >= 400 {
		return classifyHTTPStatus(ctx.HTTPStatus, sanitized, ctx)
	}

	// 3. 识别代理层配置错误、熔断文本、认证拒绝及传输层故障
	if isProxyErrorText(lower) {
		return classifyProxyError(err, sanitized, lower, ctx)
	}

	// 4. 识别文本中明确的 HTTP 状态码（例如 "upstream http 401" / "http 429" / "status 503"）
	if status := extractHTTPStatusFromText(sanitized); status >= 400 {
		if status == http.StatusProxyAuthRequired {
			return classifyProxyAuthFailure(sanitized, ctx)
		}
		return classifyHTTPStatus(status, sanitized, ctx)
	}

	// 5. 若显式经代理发送且属于传输层错误（超时、连接被拒、DNS、TLS、连接中断），优先归入代理层
	if ctx.UsingProxy && isNetworkLayerError(err, lower) {
		return classifyProxyError(err, sanitized, lower, ctx)
	}

	// 6. 上游业务语义与直连网络错误
	return classifyUpstreamError(err, sanitized, lower, ctx)
}

// ClassifyText 在仅有旧错误码/文本字符串（如数据库持久化层或旧状态文本）时执行统一分类与脱敏。
func ClassifyText(codeHint, rawText string, ctx Context) ClassifiedError {
	hint := strings.ToLower(strings.TrimSpace(codeHint))
	trimmed := strings.TrimSpace(rawText)
	if trimmed == "" && hint == "" {
		return ClassifiedError{}
	}

	// 若调用方已给出明确的非笼统分类码，保留分类码但严格脱敏摘要文本。
	if isSpecificKnownCode(hint) {
		sanitized := SanitizeText(trimmed)
		if sanitized == "" {
			sanitized = defaultSummaryForCode(hint, ctx)
		}
		return buildClassified(hint, sanitized, sanitized, defaultSuggestionForCode(hint), ctx, nil)
	}

	if trimmed == "" {
		trimmed = hint
	}
	return Classify(errors.New(trimmed), ctx)
}

func classifyBreakerError(breakerErr *egressbreaker.Error, sanitized string, ctx Context) ClassifiedError {
	proxyTag := formatProxyTag(ctx)
	extra := map[string]any{
		"fault": breakerErr.Fault.Code(),
	}
	retrySec := breakerErr.RetryAfterSeconds()
	if retrySec > 0 {
		extra["retry_after_seconds"] = retrySec
	}

	if breakerErr.Refused {
		reasonText := "连接异常"
		if breakerErr.Fault == egressbreaker.FaultAuthRejected {
			reasonText = "认证被拒"
		} else if breakerErr.Fault == egressbreaker.FaultUnreachable {
			reasonText = "无法连接"
		}
		summary := fmt.Sprintf("出站代理%s已触发熔断（%s），本次请求未发出", proxyTag, reasonText)
		if retrySec > 0 {
			summary += fmt.Sprintf("，约 %d 秒后将自动试探恢复", retrySec)
		}
		return buildClassified(
			CodeProxyBreakerOpen,
			summary,
			sanitized,
			"请检查该出站代理账号密码或节点状态，或切换为其他可用代理",
			ctx,
			extra,
		)
	}
	return classifyProxyFault(breakerErr.Fault, breakerErr.Unwrap(), sanitized, strings.ToLower(sanitized), ctx)
}

func classifyProxyFault(fault egressbreaker.Fault, cause error, sanitized, lower string, ctx Context) ClassifiedError {
	if fault == egressbreaker.FaultAuthRejected {
		return classifyProxyAuthFailure(sanitized, ctx)
	}
	return classifyProxyTransportFailure(cause, sanitized, lower, ctx)
}

func classifyProxyError(err error, sanitized, lower string, ctx Context) ClassifiedError {
	switch {
	case isProxyBreakerText(lower):
		extra := map[string]any{}
		retrySec := extractRetrySeconds(sanitized)
		if retrySec > 0 {
			extra["retry_after_seconds"] = retrySec
		}
		proxyTag := formatProxyTag(ctx)
		summary := fmt.Sprintf("出站代理%s已触发熔断，当前暂停通过该代理转发", proxyTag)
		if retrySec > 0 {
			summary += fmt.Sprintf("（预计 %d 秒后重新探测）", retrySec)
		}
		return buildClassified(CodeProxyBreakerOpen, summary, sanitized, "请检查该代理凭据或节点连通性，或切换至其他健康代理", ctx, extra)

	case isProxyAuthText(lower):
		return classifyProxyAuthFailure(sanitized, ctx)

	case isProxyConfigErrorText(lower):
		proxyTag := formatProxyTag(ctx)
		summary := fmt.Sprintf("出站代理%s配置无效或不可用：%s", proxyTag, describeProxyConfigCause(sanitized, lower))
		return buildClassified(CodeProxyInvalidURL, summary, sanitized, "请检查代理地址协议（http/https/socks5/socks5h）、主机端口或确认绑定的代理条目已启用", ctx, nil)

	default:
		return classifyProxyTransportFailure(err, sanitized, lower, ctx)
	}
}

func classifyProxyAuthFailure(sanitized string, ctx Context) ClassifiedError {
	proxyTag := formatProxyTag(ctx)
	summary := fmt.Sprintf("出站代理%s认证失败（账号密码被拒绝或需要 407 代理认证）", proxyTag)
	return buildClassified(
		CodeProxyAuthFailed,
		summary,
		sanitized,
		"请检查出站代理的用户名密码是否正确、代理套餐是否过期，或更换其他可用代理",
		ctx,
		nil,
	)
}

func classifyProxyTransportFailure(err error, sanitized, lower string, ctx Context) ClassifiedError {
	proxyTag := formatProxyTag(ctx)

	if isTimeoutError(err, lower) {
		return buildClassified(
			CodeProxyTimeout,
			fmt.Sprintf("连接出站代理%s或经代理握手超时", proxyTag),
			sanitized,
			"请检查代理节点是否在线、延迟是否过高或尝试更换低延迟代理",
			ctx,
			nil,
		)
	}
	if isConnRefusedError(err, lower) {
		return buildClassified(
			CodeProxyConnectionRefused,
			fmt.Sprintf("出站代理%s端口拒绝连接（connection refused）", proxyTag),
			sanitized,
			"请核对代理主机端口是否正确，并确认代理服务已启动且未被防火墙拦截",
			ctx,
			nil,
		)
	}
	if host, reason, ok := extractDNSError(err, lower); ok {
		summary := fmt.Sprintf("出站代理%s主机域名无法解析", proxyTag)
		if host != "" {
			summary = fmt.Sprintf("出站代理%s主机域名 %q 无法解析", proxyTag, host)
		}
		extra := map[string]any{}
		if host != "" {
			extra["host"] = host
		}
		if reason != "" {
			extra["dns_reason"] = reason
		}
		return buildClassified(
			CodeProxyDNSFailed,
			summary,
			sanitized,
			"请检查代理主机域名拼写及服务器 DNS 解析配置",
			ctx,
			extra,
		)
	}
	if isTLSError(err, lower) {
		return buildClassified(
			CodeProxyTLSFailed,
			fmt.Sprintf("与出站代理%s建立 TLS 握手失败或证书校验不通过", proxyTag),
			sanitized,
			"请检查代理协议（http/https）是否匹配、代理 TLS 证书是否有效及服务器系统时间",
			ctx,
			nil,
		)
	}
	return buildClassified(
		CodeProxyUnreachable,
		fmt.Sprintf("出站代理%s网络不可达或连接被重置", proxyTag),
		sanitized,
		"请检查代理节点在线状态、网络出口路由及防火墙策略，或切换其他代理",
		ctx,
		nil,
	)
}

func classifyHTTPStatus(status int, upstreamSummary string, ctx Context) ClassifiedError {
	detail := SanitizeText(upstreamSummary)
	ctx.HTTPStatus = status
	extra := map[string]any{"http_status": status}

	switch {
	case status == http.StatusProxyAuthRequired:
		return classifyProxyAuthFailure(detail, ctx)

	case status == http.StatusUnauthorized:
		summary := "上游认证失败（HTTP 401）：账号授权已失效或访问令牌被拒绝"
		if detail != "" && !isBareHTTPStatusText(detail, status) {
			summary = fmt.Sprintf("上游认证失败（HTTP 401）：%s", detail)
		}
		return buildClassified(CodeUpstreamUnauthorized, summary, detail, "请重新登录授权该账号或检查凭据是否已失效/被撤销", ctx, extra)

	case status == http.StatusForbidden:
		summary := "上游拒绝访问（HTTP 403）：账号可能受限、被封禁或无该接口访问权限"
		if detail != "" && !isBareHTTPStatusText(detail, status) {
			summary = fmt.Sprintf("上游拒绝访问（HTTP 403）：%s", detail)
		}
		return buildClassified(CodeUpstreamForbidden, summary, detail, "请检查账号权限、组织状态、地区限制或切换合规出口代理", ctx, extra)

	case status == http.StatusTooManyRequests:
		summary := "上游触发限流或额度耗尽（HTTP 429）"
		if detail != "" && !isBareHTTPStatusText(detail, status) {
			summary = fmt.Sprintf("上游限流或额度耗尽（HTTP 429）：%s", detail)
		}
		return buildClassified(CodeUpstreamRateLimited, summary, detail, "请等待限流窗口恢复、降低并发频率或切换其他可用账号", ctx, extra)

	case status >= 500 && status <= 599:
		summary := fmt.Sprintf("上游服务异常（HTTP %d）", status)
		if detail != "" && !isBareHTTPStatusText(detail, status) {
			summary = fmt.Sprintf("上游服务异常（HTTP %d）：%s", status, detail)
		}
		return buildClassified(CodeUpstreamServerError, summary, detail, "上游平台服务端暂时故障，请稍后重试或切换其他渠道", ctx, extra)

	default:
		summary := fmt.Sprintf("上游返回异常状态（HTTP %d）", status)
		if detail != "" && !isBareHTTPStatusText(detail, status) {
			summary = fmt.Sprintf("上游返回异常状态（HTTP %d）：%s", status, detail)
		}
		return buildClassified(CodeUpstreamBadRequest, summary, detail, "请检查请求参数、模型配置或接口路径是否正确", ctx, extra)
	}
}

func classifyUpstreamError(err error, sanitized, lower string, ctx Context) ClassifiedError {
	switch {
	case strings.Contains(lower, "token unavailable") ||
		strings.Contains(lower, "unauthorized") ||
		strings.Contains(lower, "invalid_grant") ||
		strings.Contains(lower, "token expired") ||
		strings.Contains(lower, "reauth_required"):
		summary := "账号访问令牌不可用或授权已失效，需要重新登录授权"
		if sanitized != "" && lower != "token unavailable" {
			summary = fmt.Sprintf("账号授权已失效（%s）", sanitized)
		}
		return buildClassified(CodeUpstreamUnauthorized, summary, sanitized, "请重新登录授权该账号并确认令牌刷新通道正常", ctx, nil)

	case strings.Contains(lower, "forbidden") ||
		strings.Contains(lower, "access denied") ||
		strings.Contains(lower, "account suspended") ||
		strings.Contains(lower, "account_deactivated"):
		return buildClassified(CodeUpstreamForbidden, fmt.Sprintf("上游拒绝访问（%s）", sanitized), sanitized, "请检查账号权限或地区/风控限制", ctx, nil)

	case strings.Contains(lower, "rate limit") ||
		strings.Contains(lower, "too many requests") ||
		strings.Contains(lower, "quota exceeded"):
		return buildClassified(CodeUpstreamRateLimited, fmt.Sprintf("上游限流或额度耗尽（%s）", sanitized), sanitized, "请等待限流恢复后重试", ctx, nil)

	case isTimeoutError(err, lower):
		return buildClassified(CodeUpstreamTimeout, "请求上游服务超时，未在限定时间内收到响应", sanitized, "请检查网络延迟、上游服务状态或为账号配置稳定代理后重试", ctx, nil)

	case isConnRefusedError(err, lower):
		return buildClassified(CodeUpstreamConnectionFailed, "直连上游服务失败：目标服务器拒绝连接（connection refused）", sanitized, "请检查目标地址端口是否可达或配置可用出站代理", ctx, map[string]any{"network_reason": "connection_refused"})

	case isTLSError(err, lower):
		return buildClassified(CodeUpstreamConnectionFailed, fmt.Sprintf("直连上游服务失败：TLS 证书或安全握手失败（%s）", sanitized), sanitized, "请检查服务器系统时间、CA 证书配置或中间网络是否劫持 HTTPS", ctx, map[string]any{"network_reason": "tls_failed"})
	}

	if host, reason, ok := extractDNSError(err, lower); ok {
		summary := "直连上游服务失败：域名 DNS 解析失败"
		if host != "" {
			summary = fmt.Sprintf("直连上游服务失败：无法解析域名 %q 的 DNS 记录", host)
		}
		extra := map[string]any{"network_reason": "dns_failed"}
		if host != "" {
			extra["host"] = host
		}
		if reason != "" {
			extra["dns_reason"] = reason
		}
		return buildClassified(CodeUpstreamConnectionFailed, summary, sanitized, "请检查服务器 DNS 配置或为该账号绑定可用出站代理", ctx, extra)
	}

	if isConnectionDropOrUnreachable(err, lower) {
		return buildClassified(
			CodeUpstreamConnectionFailed,
			fmt.Sprintf("直连上游服务失败：网络连接中断或目标不可达（%s）", sanitized),
			sanitized,
			"请检查服务器网络出口或为该账号配置稳定出站代理后重试",
			ctx,
			map[string]any{"network_reason": "connection_reset_or_unreachable"},
		)
	}

	summary := "上游请求或探测失败"
	if sanitized != "" {
		summary = fmt.Sprintf("上游请求失败：%s", sanitized)
	}
	return buildClassified(CodeUpstreamConnectionFailed, summary, sanitized, "请检查网络连接、上游状态或代理配置后重试", ctx, nil)
}

func buildClassified(code, summary, detail, suggestion string, ctx Context, extra map[string]any) ClassifiedError {
	details := make(map[string]any, len(extra)+4)
	for k, v := range extra {
		if v != nil {
			details[k] = v
		}
	}
	if ctx.ProxyID != "" {
		details["proxy_id"] = ctx.ProxyID
	}
	if ctx.ProxyName != "" {
		details["proxy_name"] = ctx.ProxyName
	}
	if ctx.ProxyEndpoint != "" {
		details["proxy_endpoint"] = ctx.ProxyEndpoint
	}
	if ctx.HTTPStatus > 0 {
		details["http_status"] = ctx.HTTPStatus
	}
	if detail != "" {
		details["detail"] = detail
	}
	if suggestion != "" {
		details["suggestion"] = suggestion
	}
	if len(details) == 0 {
		details = nil
	}
	return ClassifiedError{
		Code:       code,
		Summary:    SanitizeText(summary),
		Detail:     SanitizeText(detail),
		Suggestion: suggestion,
		HTTPStatus: ctx.HTTPStatus,
		ProxyID:    ctx.ProxyID,
		ProxyName:  ctx.ProxyName,
		Details:    details,
	}
}

func formatProxyTag(ctx Context) string {
	switch {
	case ctx.ProxyName != "" && ctx.ProxyID != "" && !strings.EqualFold(ctx.ProxyName, ctx.ProxyID):
		return fmt.Sprintf("（%s / %s）", ctx.ProxyName, ctx.ProxyID)
	case ctx.ProxyName != "":
		return fmt.Sprintf("（%s）", ctx.ProxyName)
	case ctx.ProxyID != "":
		return fmt.Sprintf("（%s）", ctx.ProxyID)
	case ctx.ProxyEndpoint != "":
		return fmt.Sprintf("（%s）", ctx.ProxyEndpoint)
	default:
		return ""
	}
}

func describeProxyConfigCause(sanitized, lower string) string {
	switch {
	case strings.Contains(lower, "bound proxy is unavailable"):
		if strings.Contains(lower, "disabled") {
			return "账号绑定的代理池条目已停用"
		}
		if strings.Contains(lower, "not found") {
			return "账号绑定的代理池条目不存在或已被删除"
		}
		return "账号绑定的出站代理不可用"
	case strings.Contains(lower, "unsupported proxy scheme"):
		return "代理协议不受支持（仅支持 http://、https://、socks5://、socks5h://）"
	case strings.Contains(lower, "failed to build proxy transport"):
		return "代理地址格式错误或协议不受支持，无法创建代理连接通道"
	default:
		if sanitized != "" {
			return sanitized
		}
		return "代理地址格式无效"
	}
}

func isProxyBreakerText(lower string) bool {
	return (strings.Contains(lower, "egress proxy unavailable") && strings.Contains(lower, "request not sent")) ||
		strings.Contains(lower, "proxy_breaker_open") ||
		strings.Contains(lower, "breaker open")
}

func isProxyAuthText(lower string) bool {
	return strings.Contains(lower, "proxy authentication required") ||
		strings.Contains(lower, "proxy authentication rejected") ||
		strings.Contains(lower, "username/password authentication failed") ||
		strings.Contains(lower, "no acceptable authentication methods") ||
		strings.Contains(lower, "status 407") ||
		strings.Contains(lower, "http 407") ||
		strings.Contains(lower, "407 proxy")
}

func isProxyConfigErrorText(lower string) bool {
	return strings.Contains(lower, "bound proxy is unavailable") ||
		strings.Contains(lower, "invalid proxy") ||
		strings.Contains(lower, "bad proxy") ||
		strings.Contains(lower, "failed to build proxy transport") ||
		strings.Contains(lower, "unsupported proxy scheme") ||
		strings.Contains(lower, "parse proxy url") ||
		strings.Contains(lower, "proxy url must include") ||
		strings.Contains(lower, "proxy url is required")
}

func isProxyErrorText(lower string) bool {
	return isProxyBreakerText(lower) ||
		isProxyAuthText(lower) ||
		isProxyConfigErrorText(lower) ||
		strings.Contains(lower, "proxyconnect") ||
		strings.Contains(lower, "socks connect") ||
		strings.Contains(lower, "socks5") ||
		strings.Contains(lower, "socks4") ||
		strings.Contains(lower, "egress proxy unavailable")
}

func isTimeoutError(err error, lower string) bool {
	if errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return strings.Contains(lower, "i/o timeout") ||
		strings.Contains(lower, "client.timeout") ||
		strings.Contains(lower, "context deadline exceeded") ||
		strings.Contains(lower, "timed out") ||
		strings.Contains(lower, "timeout")
}

func isConnRefusedError(err error, lower string) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || strings.Contains(lower, "connection refused")
}

func isTLSError(err error, lower string) bool {
	var (
		unknownAuth x509.UnknownAuthorityError
		certInvalid x509.CertificateInvalidError
		hostErr     x509.HostnameError
		recordErr   tls.RecordHeaderError
	)
	if errors.As(err, &unknownAuth) || errors.As(err, &certInvalid) ||
		errors.As(err, &hostErr) || errors.As(err, &recordErr) {
		return true
	}
	return strings.Contains(lower, "tls:") ||
		strings.Contains(lower, "x509:") ||
		strings.Contains(lower, "certificate") ||
		strings.Contains(lower, "handshake failure")
}

func extractDNSError(err error, lower string) (host, reason string, ok bool) {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr != nil {
		return strings.TrimSpace(dnsErr.Name), SanitizeText(dnsErr.Err), true
	}
	if strings.Contains(lower, "no such host") ||
		strings.Contains(lower, "name resolution failed") ||
		strings.Contains(lower, "lookup ") && strings.Contains(lower, "dns") {
		return "", "", true
	}
	return "", "", false
}

func isConnectionDropOrUnreachable(err error, lower string) bool {
	if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	return strings.Contains(lower, "connection reset") ||
		strings.Contains(lower, "broken pipe") ||
		strings.Contains(lower, "unexpected eof") ||
		strings.Contains(lower, " eof") ||
		strings.HasSuffix(lower, ": eof") ||
		strings.Contains(lower, "network is unreachable") ||
		strings.Contains(lower, "no route to host") ||
		strings.Contains(lower, "host is down") ||
		strings.Contains(lower, "cannot connect to the proxy")
}

func isNetworkLayerError(err error, lower string) bool {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr != nil {
		return true
	}
	if isTimeoutError(err, lower) || isConnRefusedError(err, lower) || isTLSError(err, lower) || isConnectionDropOrUnreachable(err, lower) {
		return true
	}
	_, _, dns := extractDNSError(err, lower)
	return dns
}

func extractHTTPStatusFromText(text string) int {
	match := httpStatusTextPattern.FindStringSubmatch(text)
	if len(match) < 2 {
		return 0
	}
	n, err := strconv.Atoi(match[1])
	if err != nil {
		return 0
	}
	return n
}

func extractRetrySeconds(text string) int {
	match := retryInSecondsPattern.FindStringSubmatch(text)
	if len(match) < 2 {
		return 0
	}
	n, err := strconv.Atoi(match[1])
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func isBareHTTPStatusText(text string, status int) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	s := strconv.Itoa(status)
	return lower == "upstream http "+s || lower == "http "+s || lower == "status "+s || lower == s
}

func isSpecificKnownCode(code string) bool {
	switch code {
	case CodeProxyAuthFailed,
		CodeProxyBreakerOpen,
		CodeProxyTimeout,
		CodeProxyConnectionRefused,
		CodeProxyDNSFailed,
		CodeProxyTLSFailed,
		CodeProxyUnreachable,
		CodeProxyInvalidURL,
		CodeUpstreamUnauthorized,
		CodeUpstreamForbidden,
		CodeUpstreamRateLimited,
		CodeUpstreamServerError,
		CodeUpstreamTimeout,
		CodeUpstreamConnectionFailed,
		CodeUpstreamBadRequest,
		CodeRequestCanceled,
		"unsupported_probe",
		"persist_failed",
		"persist_reload_failed",
		"disabled",
		"deduplicated",
		"fresh",
		"stale_refresh",
		"owner_lost":
		return true
	default:
		return false
	}
}

func defaultSummaryForCode(code string, ctx Context) string {
	tag := formatProxyTag(ctx)
	switch code {
	case CodeProxyAuthFailed:
		return fmt.Sprintf("出站代理%s认证失败，请检查代理账号密码或更换代理", tag)
	case CodeProxyBreakerOpen:
		return fmt.Sprintf("出站代理%s已触发熔断，当前暂停通过该代理转发", tag)
	case CodeProxyTimeout:
		return fmt.Sprintf("连接出站代理%s或经代理握手超时", tag)
	case CodeProxyConnectionRefused:
		return fmt.Sprintf("出站代理%s端口拒绝连接", tag)
	case CodeProxyDNSFailed:
		return fmt.Sprintf("出站代理%s主机域名无法解析", tag)
	case CodeProxyTLSFailed:
		return fmt.Sprintf("与出站代理%s建立 TLS 握手失败", tag)
	case CodeProxyUnreachable:
		return fmt.Sprintf("出站代理%s网络不可达或连接被重置", tag)
	case CodeProxyInvalidURL:
		return fmt.Sprintf("出站代理%s地址格式无效或不可用", tag)
	case CodeUpstreamUnauthorized:
		return "账号授权已失效（HTTP 401），请重新登录授权"
	case CodeUpstreamForbidden:
		return "上游拒绝访问（HTTP 403），账号可能受限或无权限"
	case CodeUpstreamRateLimited:
		return "上游限流或额度耗尽（HTTP 429）"
	case CodeUpstreamServerError:
		return "上游服务异常（HTTP 5xx），请稍后重试"
	case CodeUpstreamTimeout:
		return "请求上游服务超时，请检查网络或代理延迟"
	case CodeUpstreamConnectionFailed:
		return "直连上游服务失败，请检查网络连接或配置可用代理"
	default:
		return "请求处理失败，请查看详情或重试"
	}
}

func defaultSuggestionForCode(code string) string {
	switch code {
	case CodeProxyAuthFailed:
		return "请检查出站代理账号密码或更换代理"
	case CodeProxyBreakerOpen:
		return "请等待熔断自动探测恢复或切换其他健康代理"
	case CodeProxyTimeout, CodeProxyConnectionRefused, CodeProxyDNSFailed, CodeProxyTLSFailed, CodeProxyUnreachable:
		return "请检查代理地址、端口与节点运行状态，或更换代理"
	case CodeProxyInvalidURL:
		return "请检查代理地址协议（http/https/socks5/socks5h）、主机和端口"
	case CodeUpstreamUnauthorized:
		return "请重新登录授权该账号"
	case CodeUpstreamForbidden:
		return "请检查账号权限或地区限制"
	case CodeUpstreamRateLimited:
		return "请等待限流窗口恢复或切换其他账号"
	case CodeUpstreamServerError:
		return "上游平台暂时异常，请稍后重试"
	case CodeUpstreamTimeout, CodeUpstreamConnectionFailed:
		return "请检查服务器网络或为账号配置稳定代理"
	default:
		return ""
	}
}
