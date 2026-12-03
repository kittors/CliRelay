package errclassify

import (
	"net/url"
	"regexp"
	"strings"
)

const DefaultMaxSummaryRunes = 280

var (
	// 匹配任意 URL 中的 userinfo（含 http/https/socks5/socks5h/postgres/redis/mysql/amqp 等），
	// 捕获至最后一个位于 host 之前的 '@'，避免密码中带非空格字符时漏脱敏。
	urlUserInfoPattern = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^\s/"']+)@`)

	// 匹配 Authorization / Proxy-Authorization HTTP 头值（支持 "Bearer <token>"、"Basic <b64>" 或单段凭据）。
	authHeaderPattern = regexp.MustCompile(`(?i)\b((?:proxy-)?authorization\s*[:=]\s*)(?:(?:bearer|basic|digest|token)\s+[^\s,;'"}\]]+|[^\s,;'"}\]]+)`)

	// 匹配裸 Bearer / Basic 凭据。
	bearerTokenPattern = regexp.MustCompile(`(?i)\b(bearer\s+)[A-Za-z0-9._~+/=-]{6,}`)
	basicTokenPattern  = regexp.MustCompile(`(?i)\b(basic\s+)[A-Za-z0-9+/=]{6,}`)

	// 匹配 Cookie / Set-Cookie 头值：支持多个分号分隔的 cookie 键值与属性（如 HttpOnly/Secure），
	// 但不吞掉后续独立的 URL 或日志字段。
	cookieHeaderPattern = regexp.MustCompile(`(?i)\b((?:set-)?cookie\s*[:=]\s*)(?:[^\r\n;"'}\]]*=[^\r\n;"'}\]]*(?:;\s*(?:[^\r\n;"'}\]]+=[^\r\n;"'}\]]+|httponly|secure))*|[^\s,;'"}\]]+)`)

	// 匹配 JSON 键值对中的敏感字段："password": "..." / "api_key": "..." 等。
	jsonSecretFieldPattern = regexp.MustCompile(`(?i)("(?:password|passwd|pwd|secret|client_secret|api[_-]?key|access[_-]?token|refresh[_-]?token|id[_-]?token|session[_-]?key|session[_-]?id|private[_-]?key|cookie|auth[_-]?token|db[_-]?password|token)"\s*:\s*")[^"]*(")`)

	// 匹配 query / 表单 / 日志键值中的敏感参数：token=xxx, password=xxx, api_key=xxx, cookie=xxx 等。
	kvSecretPattern = regexp.MustCompile(`(?i)(\b(?:password|passwd|pwd|secret|client_secret|api[_-]?key|apikey|access[_-]?token|refresh[_-]?token|id[_-]?token|session[_-]?key|session[_-]?id|private[_-]?key|auth[_-]?token|db[_-]?password|token|key)\s*[:=]\s*)([^\s&;,)'"}\]]+)`)

	// 匹配常见明文 API Key / Token / JWT 模式。
	jwtPattern       = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	skKeyPattern     = regexp.MustCompile(`\bsk-[A-Za-z0-9._-]{8,}\b`)
	googleKeyPattern = regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{16,}\b`)
	githubKeyPattern = regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{16,}\b|\bgithub_pat_[A-Za-z0-9_]{20,}\b`)
	slackKeyPattern  = regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`)

	whitespaceCollapsePattern = regexp.MustCompile(`\s+`)
)

// SanitizeText 对用户可见的错误文本执行严格脱敏：
// 1. 清除 URL 内嵌账号密码（含代理 URL 与数据库 DSN）
// 2. 清除 Authorization / Proxy-Authorization / Cookie / Set-Cookie 头
// 3. 清除 Bearer / Basic / JWT / API Key / query 与 JSON 敏感字段
// 4. 折叠空白并按 rune 长度安全截断
func SanitizeText(raw string) string {
	return SanitizeTextWithLimit(raw, DefaultMaxSummaryRunes)
}

// SanitizeTextWithLimit 按指定 rune 上限执行脱敏与截断；maxRunes <= 0 时不截断。
func SanitizeTextWithLimit(raw string, maxRunes int) string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return ""
	}
	cleaned = redactURLUserInfo(cleaned)
	cleaned = authHeaderPattern.ReplaceAllString(cleaned, "${1}***")
	cleaned = cookieHeaderPattern.ReplaceAllString(cleaned, "${1}***")
	cleaned = bearerTokenPattern.ReplaceAllString(cleaned, "${1}***")
	cleaned = basicTokenPattern.ReplaceAllString(cleaned, "${1}***")
	cleaned = jsonSecretFieldPattern.ReplaceAllString(cleaned, "${1}***${2}")
	cleaned = kvSecretPattern.ReplaceAllString(cleaned, "${1}***")
	cleaned = jwtPattern.ReplaceAllString(cleaned, "jwt-***")
	cleaned = skKeyPattern.ReplaceAllString(cleaned, "sk-***")
	cleaned = googleKeyPattern.ReplaceAllString(cleaned, "AIza***")
	cleaned = githubKeyPattern.ReplaceAllString(cleaned, "gh-***")
	cleaned = slackKeyPattern.ReplaceAllString(cleaned, "xox-***")
	cleaned = whitespaceCollapsePattern.ReplaceAllString(cleaned, " ")
	cleaned = strings.TrimSpace(cleaned)
	if maxRunes > 0 {
		runes := []rune(cleaned)
		if len(runes) > maxRunes {
			cleaned = strings.TrimSpace(string(runes[:maxRunes])) + "..."
		}
	}
	return cleaned
}

// redactURLUserInfo 剥离每个 scheme://... 片段中 host 之前的 userinfo，
// 避免密码包含 '@' 或 ':' 时因贪婪/非贪婪边界导致半截泄露。
func redactURLUserInfo(input string) string {
	return urlUserInfoPattern.ReplaceAllStringFunc(input, func(match string) string {
		schemeIdx := strings.Index(match, "://")
		if schemeIdx < 0 {
			return match
		}
		prefix := match[:schemeIdx+3]
		rest := match[schemeIdx+3:]
		atIdx := strings.LastIndexByte(rest, '@')
		if atIdx < 0 {
			return match
		}
		return prefix + "***@"
	})
}

// MaskURL 返回仅包含 scheme://host[:port] 的脱敏地址，绝不暴露凭据、路径或查询参数。
func MaskURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || strings.TrimSpace(parsed.Scheme) == "" || strings.TrimSpace(parsed.Host) == "" {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(parsed.Scheme)) + "://" + parsed.Host
}
