package management

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	managementauthfiles "github.com/router-for-me/CLIProxyAPI/v6/internal/management/authfiles"
)

// Permission to see that something is configured is not permission to take the
// credential away. The reads in this file therefore answer a caller who lacks
// the second permission with the same list, minus the secrets.

// redactsFor reports whether secrets guarded by permission must be hidden from
// the caller. Every management route authenticates and stores a principal, so a
// request without one only occurs when a test calls a handler directly.
func redactsFor(c *gin.Context, permission string) bool {
	principal, ok := principalFromContext(c)
	return ok && !principal.Has(permission)
}

const maskedSecretMark = "****"

// rejectMaskedAPIKeys refuses to store a key that is really the masked form an
// earlier read returned: saving the list back whole would otherwise replace
// every working key with asterisks.
func rejectMaskedAPIKeys(c *gin.Context, keys ...string) bool {
	for _, key := range keys {
		if strings.Contains(key, maskedSecretMark) {
			writeError(c, http.StatusBadRequest, "masked_api_key", "提交的 API Key 是打码后的内容，不能保存。查看和修改 Key 原文需要「查看 Key 明文」（api_keys.reveal）权限")
			return true
		}
	}
	return false
}

func maskAPIKeys(keys []string) []string {
	masked := make([]string, len(keys))
	for i, key := range keys {
		masked[i] = maskKey(key)
	}
	return masked
}

// upstreamSecretFields are the JSON names of the secrets in the upstream
// provider configurations.
var upstreamSecretFields = map[string]bool{
	"api-key": true, "auth-cookie": true, "upstream-api-key": true,
	"access-key-id": true, "secret-access-key": true, "session-token": true,
}

// redactUpstreamSecrets returns value as JSON data with its credentials
// masked. It works on the encoded form so that a provider type added later is
// covered by its field names rather than by somebody remembering this file.
func redactUpstreamSecrets(value any) any {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil
	}
	return redactDecodedSecrets(decoded)
}

func redactDecodedSecrets(value any) any {
	switch typed := value.(type) {
	case []any:
		for i := range typed {
			typed[i] = redactDecodedSecrets(typed[i])
		}
	case map[string]any:
		for name, field := range typed {
			text, isText := field.(string)
			switch {
			case isText && upstreamSecretFields[name]:
				typed[name] = maskKey(text)
			case isText && name == "proxy-url":
				typed[name] = maskProxyPoolURL(text)
			case name == "headers", name == "api-keys":
				typed[name] = maskAll(field)
			default:
				typed[name] = redactDecodedSecrets(field)
			}
		}
	}
	return value
}

// maskAll hides every value of a map or list whose names or length are all a
// caller may learn: a custom header can carry a credential under any name.
func maskAll(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		for name := range typed {
			typed[name] = maskedSecretMark
		}
	case []any:
		for i := range typed {
			typed[i] = maskedSecretMark
		}
	}
	return value
}

func maskHeaders(headers map[string]string) {
	for name := range headers {
		headers[name] = maskedSecretMark
	}
}

// providerListFor is the configured list of one upstream provider as the
// caller may see it: without the keys unless they may change them.
func providerListFor(c *gin.Context, list any) any {
	if redactsFor(c, "providers.write") {
		return redactUpstreamSecrets(list)
	}
	return list
}

func proxyPoolEntryFor(c *gin.Context, entry config.ProxyPoolEntry) config.ProxyPoolEntry {
	if redactsFor(c, "proxies.write") {
		entry.URL = maskProxyPoolURL(entry.URL)
	}
	return entry
}

// GetAuthFileSettings returns the editable settings of one account without its
// credential. The panel used to download the whole credential file for this,
// which put every account's tokens in front of whoever may view the page.
func (h *Handler) GetAuthFileSettings(c *gin.Context) {
	name, errValidate := managementauthfiles.ValidateFileQueryName(c.Query("name"), true)
	if errValidate != nil {
		writeInvalidFieldError(c, "name", errValidate.Error())
		return
	}
	file, _, err := managementauthfiles.OpenTenantFile(h.cfg.AuthDir, effectiveTenantID(c), name)
	if err != nil {
		if os.IsNotExist(err) {
			writeNotFoundError(c, "凭据文件", name)
		} else {
			writeInternalError(c, "读取凭据文件", err)
		}
		return
	}
	defer func() { _ = file.Close() }()
	settings, err := managementauthfiles.ReadEditableSettings(file)
	if err != nil {
		writeInternalError(c, "读取凭据文件", err)
		return
	}
	if redactsFor(c, "auth_files.write") {
		for _, key := range []string{"proxy_url", "proxy-url", "proxyUrl"} {
			if proxyURL, ok := settings[key].(string); ok {
				settings[key] = maskProxyPoolURL(proxyURL)
			}
		}
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"name": name, "settings": settings})
}
