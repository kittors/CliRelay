package aiaccountstatus

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/errclassify"
	managementapitools "github.com/router-for-me/CLIProxyAPI/v6/internal/management/apitools"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// classifyProbeError 将账号状态探测错误分类为精准的 error_code、脱敏 error_summary 与 error_detail，
// 附带账号命中的出站代理名称/ID/脱敏地址，彻底替代过去一律覆写为 "probe_failed" 的粗暴做法。
func classifyProbeError(svc *managementapitools.Service, cfg *config.Config, auth *coreauth.Auth, probeErr error) errclassify.ClassifiedError {
	var proxyCtx errclassify.Context
	if svc != nil {
		proxyCtx = svc.ResolveProxyContext(auth)
	} else if auth != nil {
		proxyCtx.Provider = strings.TrimSpace(auth.Provider)
		if id := config.NormalizeProxyID(auth.ProxyID); id != "" {
			proxyCtx.ProxyID = id
			proxyCtx.UsingProxy = true
			if cfg != nil {
				if entry := cfg.FindProxyPoolEntry(id); entry != nil {
					proxyCtx.ProxyName = strings.TrimSpace(entry.Name)
					proxyCtx.ProxyEndpoint = errclassify.MaskURL(entry.URL)
				}
			}
		} else if trimmed := strings.TrimSpace(auth.ProxyURL); trimmed != "" {
			proxyCtx.UsingProxy = true
			proxyCtx.ProxyEndpoint = errclassify.MaskURL(trimmed)
		} else if cfg != nil && strings.TrimSpace(cfg.ProxyURL) != "" {
			proxyCtx.UsingProxy = true
			proxyCtx.ProxyEndpoint = errclassify.MaskURL(cfg.ProxyURL)
		}
	}
	return errclassify.Classify(probeErr, proxyCtx)
}
