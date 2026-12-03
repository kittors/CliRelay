package errclassify

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

const (
	URLReasonEmpty             = "empty"
	URLReasonWhitespace        = "contains_whitespace"
	URLReasonControlChars      = "contains_control_chars"
	URLReasonMissingScheme     = "missing_scheme"
	URLReasonUnsupportedScheme = "unsupported_scheme"
	URLReasonMalformed         = "malformed_url"
	URLReasonMissingHost       = "missing_host"
	URLReasonInvalidHost       = "invalid_host"
	URLReasonInvalidPort       = "invalid_port"
)

// URLValidationOptions 控制 URL 校验允许的协议与语义上下文。
type URLValidationOptions struct {
	Code           string
	Field          string
	FieldLabel     string
	AllowedSchemes []string
}

// URLValidationError 描述具体的 URL 格式问题，避免向前端或调用方返回笼统的 "bad url"。
type URLValidationError struct {
	Code           string
	Field          string
	Reason         string
	Scheme         string
	AllowedSchemes []string
	Port           string
	Message        string
	Detail         string
}

func (e *URLValidationError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// Details 返回结构化、不含敏感凭据的校验详情。
func (e *URLValidationError) Details() map[string]any {
	if e == nil {
		return nil
	}
	out := map[string]any{
		"reason": e.Reason,
	}
	if e.Field != "" {
		out["field"] = e.Field
	}
	if e.Scheme != "" {
		out["scheme"] = e.Scheme
	}
	if len(e.AllowedSchemes) > 0 {
		out["allowed_schemes"] = append([]string(nil), e.AllowedSchemes...)
	}
	if e.Port != "" {
		out["port"] = e.Port
	}
	if e.Detail != "" {
		out["detail"] = e.Detail
	}
	return out
}

// AsURLValidationError 从错误链中提取结构化 URL 校验错误。
func AsURLValidationError(err error) (*URLValidationError, bool) {
	var target *URLValidationError
	if errors.As(err, &target) && target != nil {
		return target, true
	}
	return nil, false
}

// ValidateProxyURL 校验出站代理地址，支持 http://、https://、socks5://、socks5h://。
func ValidateProxyURL(raw string) *URLValidationError {
	return ValidateURL(raw, URLValidationOptions{
		Code:           CodeProxyInvalidURL,
		Field:          "url",
		FieldLabel:     "代理地址",
		AllowedSchemes: []string{"http", "https", "socks5", "socks5h"},
	})
}

// ValidateHTTPURL 校验 HTTP/HTTPS 目标地址（如 test_url、base_url、redirect_url）。
func ValidateHTTPURL(raw, field, fieldLabel string) *URLValidationError {
	if strings.TrimSpace(fieldLabel) == "" {
		fieldLabel = "URL 地址"
	}
	return ValidateURL(raw, URLValidationOptions{
		Code:           "invalid_url",
		Field:          strings.TrimSpace(field),
		FieldLabel:     fieldLabel,
		AllowedSchemes: []string{"http", "https"},
	})
}

// ValidateURL 按步骤精确诊断 URL 问题（空值、控制字符、非法空白、缺协议、协议不支持、
// 语法错误、缺主机、非法主机、端口越界 1-65535）。
func ValidateURL(raw string, opts URLValidationOptions) *URLValidationError {
	code := strings.TrimSpace(opts.Code)
	if code == "" {
		code = "invalid_url"
	}
	field := strings.TrimSpace(opts.Field)
	label := strings.TrimSpace(opts.FieldLabel)
	if label == "" {
		label = "URL 地址"
	}
	allowed := normalizeAllowedSchemes(opts.AllowedSchemes)
	schemeList := formatSchemeExamples(allowed)

	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return &URLValidationError{
			Code:           code,
			Field:          field,
			Reason:         URLReasonEmpty,
			AllowedSchemes: allowed,
			Message:        fmt.Sprintf("%s不能为空，请填写以 %s 开头的完整地址", label, schemeList),
		}
	}

	// 检查去除首尾空白后的内部控制字符与空格。
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return &URLValidationError{
				Code:           code,
				Field:          field,
				Reason:         URLReasonControlChars,
				AllowedSchemes: allowed,
				Message:        fmt.Sprintf("%s包含换行符或不可见控制字符，请清理后重新粘贴", label),
			}
		}
		if unicode.IsSpace(r) {
			return &URLValidationError{
				Code:           code,
				Field:          field,
				Reason:         URLReasonWhitespace,
				AllowedSchemes: allowed,
				Message:        fmt.Sprintf("%s包含非法空格字符，请删除地址中的空格后重试", label),
			}
		}
	}

	// 先检查是否含 "://"，避免 Go 的 url.Parse 把 "127.0.0.1:7890" 或 "proxy.example:8080"
	// 误判为 unsupported scheme 或难以理解的冒号路径错误。
	schemeSep := strings.Index(trimmed, "://")
	if schemeSep < 0 {
		return &URLValidationError{
			Code:           code,
			Field:          field,
			Reason:         URLReasonMissingScheme,
			AllowedSchemes: allowed,
			Message:        fmt.Sprintf("%s缺少协议前缀，仅支持 %s", label, schemeList),
		}
	}
	rawScheme := strings.ToLower(strings.TrimSpace(trimmed[:schemeSep]))
	if rawScheme == "" {
		return &URLValidationError{
			Code:           code,
			Field:          field,
			Reason:         URLReasonMissingScheme,
			AllowedSchemes: allowed,
			Message:        fmt.Sprintf("%s缺少协议名称，仅支持 %s", label, schemeList),
		}
	}
	if !containsString(allowed, rawScheme) {
		return &URLValidationError{
			Code:           code,
			Field:          field,
			Reason:         URLReasonUnsupportedScheme,
			Scheme:         rawScheme,
			AllowedSchemes: allowed,
			Message:        fmt.Sprintf("%s协议 %q 不受支持，仅支持 %s", label, rawScheme+"://", schemeList),
		}
	}

	parsed, err := url.Parse(trimmed)
	if err != nil {
		// 单独识别端口解析失败（例如 :abc 或 :9999999999）给出更直接提示。
		if portVal, badPort := detectInvalidPortInAuthority(trimmed[schemeSep+3:]); badPort {
			return &URLValidationError{
				Code:           code,
				Field:          field,
				Reason:         URLReasonInvalidPort,
				Scheme:         rawScheme,
				AllowedSchemes: allowed,
				Port:           portVal,
				Message:        fmt.Sprintf("%s端口号 %q 无效，端口必须为 1–65535 之间的整数", label, portVal),
			}
		}
		detail := SanitizeText(err.Error())
		return &URLValidationError{
			Code:           code,
			Field:          field,
			Reason:         URLReasonMalformed,
			Scheme:         rawScheme,
			AllowedSchemes: allowed,
			Message:        fmt.Sprintf("%s格式语法无效（%s），请检查主机、端口或特殊字符编码", label, detail),
			Detail:         detail,
		}
	}

	// 单独检查空端口后缀（例如 http://127.0.0.1:）
	if hasTrailingEmptyPort(parsed.Host) {
		return &URLValidationError{
			Code:           code,
			Field:          field,
			Reason:         URLReasonInvalidPort,
			Scheme:         rawScheme,
			AllowedSchemes: allowed,
			Message:        fmt.Sprintf("%s末尾包含空冒号但缺少端口号，请补充 1–65535 的端口或移除多余冒号", label),
		}
	}

	host := strings.TrimSpace(parsed.Hostname())
	if host == "" {
		return &URLValidationError{
			Code:           code,
			Field:          field,
			Reason:         URLReasonMissingHost,
			Scheme:         rawScheme,
			AllowedSchemes: allowed,
			Message:        fmt.Sprintf("%s缺少主机名或 IP 地址，请补充完整（如 %s203.0.113.10:1080）", label, rawScheme+"://"),
		}
	}
	if !isValidURLHost(host) {
		return &URLValidationError{
			Code:           code,
			Field:          field,
			Reason:         URLReasonInvalidHost,
			Scheme:         rawScheme,
			AllowedSchemes: allowed,
			Message:        fmt.Sprintf("%s主机名 %q 格式无效，请输入合法的域名、IPv4 或 IPv6 地址", label, host),
		}
	}

	if rawPort := parsed.Port(); rawPort != "" {
		portNum, convErr := strconv.Atoi(rawPort)
		if convErr != nil || portNum < 1 || portNum > 65535 {
			return &URLValidationError{
				Code:           code,
				Field:          field,
				Reason:         URLReasonInvalidPort,
				Scheme:         rawScheme,
				AllowedSchemes: allowed,
				Port:           rawPort,
				Message:        fmt.Sprintf("%s端口号 %q 超出有效范围，端口必须为 1–65535 之间的整数", label, rawPort),
			}
		}
	}

	return nil
}

func normalizeAllowedSchemes(schemes []string) []string {
	if len(schemes) == 0 {
		return []string{"http", "https"}
	}
	out := make([]string, 0, len(schemes))
	for _, s := range schemes {
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "" && !containsString(out, s) {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return []string{"http", "https"}
	}
	return out
}

func formatSchemeExamples(schemes []string) string {
	parts := make([]string, 0, len(schemes))
	for _, s := range schemes {
		parts = append(parts, s+"://")
	}
	return strings.Join(parts, "、")
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func detectInvalidPortInAuthority(afterScheme string) (string, bool) {
	authority := afterScheme
	if cut := strings.IndexAny(authority, "/?#"); cut >= 0 {
		authority = authority[:cut]
	}
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		authority = authority[at+1:]
	}
	if strings.HasPrefix(authority, "[") {
		end := strings.IndexByte(authority, ']')
		if end < 0 {
			return "", false
		}
		rest := authority[end+1:]
		if strings.HasPrefix(rest, ":") {
			port := rest[1:]
			if !isValidPortString(port) {
				return port, true
			}
		}
		return "", false
	}
	colon := strings.LastIndexByte(authority, ':')
	if colon < 0 {
		return "", false
	}
	// IPv6 without brackets contains multiple colons.
	if strings.Count(authority, ":") > 1 {
		return "", false
	}
	port := authority[colon+1:]
	if !isValidPortString(port) {
		return port, true
	}
	return "", false
}

func hasTrailingEmptyPort(hostPort string) bool {
	if hostPort == "" {
		return false
	}
	if strings.HasPrefix(hostPort, "[") {
		end := strings.IndexByte(hostPort, ']')
		return end >= 0 && hostPort[end+1:] == ":"
	}
	return strings.HasSuffix(hostPort, ":")
}

func isValidPortString(raw string) bool {
	if raw == "" || len(raw) > 5 {
		return false
	}
	for _, r := range raw {
		if r < '0' || r > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(raw)
	return err == nil && n >= 1 && n <= 65535
}

func isValidURLHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return true
	}
	trimmed := strings.TrimSuffix(host, ".")
	if trimmed == "" || strings.HasPrefix(trimmed, ".") || strings.Contains(trimmed, "..") {
		return false
	}
	for _, label := range strings.Split(trimmed, ".") {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
				continue
			}
			return false
		}
	}
	return true
}
