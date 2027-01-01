package routes

import (
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/api/bodyutil"
	managementhandlers "github.com/router-for-me/CLIProxyAPI/v6/internal/api/handlers/management"
)

func registerIdentityAuthRoutes(engine *gin.Engine, h *managementhandlers.Handler, availability gin.HandlerFunc) {
	middlewares := []gin.HandlerFunc{managementSecurityHeaders()}
	if availability != nil {
		middlewares = append([]gin.HandlerFunc{availability}, middlewares...)
	}
	middlewares = append(middlewares, bodyutil.LimitBodyMiddleware(bodyutil.ManagementBodyLimit))
	auth := engine.Group("/v0/auth")
	auth.Use(middlewares...)
	auth.POST("/login", h.PostLogin)
	auth.POST("/refresh", h.PostRefresh)
	auth.POST("/logout", h.PostLogout)
	auth.GET("/me", h.GetMe)
	auth.PUT("/password", h.PutPassword)
	auth.PATCH("/profile", h.PatchOwnProfile)

	portal := engine.Group("/v0/portal")
	portal.Use(middlewares...)
	// Login and refresh throttle themselves inside the handler, mirroring the
	// admin /v0/auth routes. A middleware cannot do it correctly here: it only
	// sees the response status, and "401" conflates a wrong password with an
	// expired session, so it charged the password-guessing budget for sessions
	// the server itself had revoked.
	portal.POST("/auth/login", h.PostPortalLogin)
	portal.POST("/auth/refresh", h.PostPortalRefresh)
	portal.POST("/auth/logout", h.PostPortalLogout)
	portal.GET("/auth/me", h.GetPortalMe)
	portal.PUT("/auth/password", h.PutPortalPassword)
	portal.GET("/auth/attempts", h.GetPortalAuthAttempts)
	portal.GET("/api-keys", h.GetPortalAPIKeys)
	portal.POST("/api-keys", h.PostPortalAPIKey)
	portal.GET("/api-keys/:id/secret", h.GetPortalAPIKeySecret)
	portal.PATCH("/api-keys/:id", h.PatchPortalAPIKey)
	portal.POST("/api-keys/:id/rotate", h.PostPortalAPIKeyRotate)
	portal.POST("/api-keys/:id/period-spending/reset", h.PostPortalAPIKeyPeriodSpendingReset)
	portal.DELETE("/api-keys/:id", h.DeletePortalAPIKey)
	portal.GET("/key-templates", h.GetPortalKeyTemplates)
	portal.POST("/key-templates", h.PostPortalKeyTemplate)
	portal.PUT("/key-templates/:id", h.PutPortalKeyTemplate)
	portal.DELETE("/key-templates/:id", h.DeletePortalKeyTemplate)
	// The signed-in user's own sensitive words, while the tenant allows them.
	portal.GET("/word-policy", h.GetPortalWordPolicy)
	portal.PUT("/word-policy", h.PutPortalWordPolicy)
	portal.DELETE("/word-policy", h.DeletePortalWordPolicy)
	portal.POST("/word-policy/validate", h.PostPortalWordPolicyValidate)
	portal.POST("/word-policy/test", h.PostPortalWordPolicyTest)
	// Privacy masking, read only: the rules that apply to the user and the
	// records of the user's own requests.
	portal.GET("/privacy-masking/settings", h.GetPortalPrivacyMaskingSettings)
	portal.POST("/privacy-masking/preview", h.PostPortalPrivacyMaskingPreview)
	portal.GET("/privacy-masking/summary", h.GetPortalPrivacyMaskingSummary)
	portal.GET("/privacy-masking/records", h.GetPortalPrivacyMaskingRecords)
	portal.GET("/privacy-masking/records/:key", h.GetPortalPrivacyMaskingRecord)
	// The signed-in user's standing access freezes and the notice of each.
	portal.GET("/access-freezes", h.GetPortalAccessFreezes)
	// Self-service portal billing (checkout & order history).
	registerPortalBillingRoutes(portal, h)
	// Opening an account oneself, while the tenant allows it.
	registerPortalRegistrationRoutes(portal, h)
}

func registerManagementIdentityRoutes(group *gin.RouterGroup, h *managementhandlers.Handler) {
	group.GET("/tenants", h.GetTenants)
	group.POST("/tenants", h.PostTenant)
	group.PATCH("/tenants/:id", h.PatchTenant)
	group.DELETE("/tenants/:id", h.DeleteTenant)
	// The administrators of a tenant, from the platform's tenant list: who they
	// are signed in as and with what, without switching into the tenant.
	group.PATCH("/tenants/:id/admins/:user_id", h.PatchTenantAdmin)
	group.POST("/tenants/:id/admins/:user_id/password", h.PostTenantAdminPassword)

	group.GET("/users", h.GetUsers)
	group.POST("/users", h.PostUser)
	group.PATCH("/users/:id", h.PatchUser)
	group.DELETE("/users/:id", h.DeleteUser)
	group.PUT("/users/:id/roles", h.PutUserRoles)
	group.POST("/users/:id/reset-password", h.PostUserResetPassword)

	group.GET("/end-users", h.GetEndUsers)
	group.POST("/end-users", h.PostEndUser)
	// Per-provider freezes of requesters an upstream refused for their content.
	group.GET("/end-users/access-freezes", h.GetAccessFreezes)
	group.GET("/end-users/access-freezes/strikes", h.GetAccessFreezeStrikes)
	group.GET("/end-users/access-freezes/settings", h.GetAccessFreezeSettings)
	group.PUT("/end-users/access-freezes/settings", h.PutAccessFreezeSettings)
	group.POST("/end-users/access-freezes/:freeze_id/release", h.PostAccessFreezeRelease)
	group.POST("/end-users/batch/permission-profile", h.PostEndUsersBatchPermissionProfile)
	group.PATCH("/end-users/:id", h.PatchEndUser)
	group.DELETE("/end-users/:id", h.DeleteEndUser)
	group.GET("/end-users/:id/portal-access", h.GetEndUserPortalAccess)
	group.PUT("/end-users/:id/portal-access", h.PutEndUserPortalAccess)
	group.GET("/end-users/:id/quota-grants", h.GetEndUserQuotaGrant)
	group.POST("/end-users/:id/quota-grants", h.PostEndUserQuotaGrant)
	group.POST("/end-users/:id/reset-password", h.PostEndUserResetPassword)
	group.POST("/end-users/:id/daily-spending/reset", h.PostEndUserDailySpendingReset)
	group.POST("/end-users/:id/period-spending/reset", h.PostEndUserPeriodSpendingReset)
	group.GET("/end-users/:id/daily-spending/reset-history", h.GetEndUserDailySpendingResetHistory)
	group.GET("/end-users/:id/api-keys", h.GetEndUserAPIKeys)
	group.POST("/end-users/:id/api-keys", h.PostEndUserAPIKey)
	group.PATCH("/end-users/:id/api-keys/:key_id", h.PatchEndUserAPIKey)
	group.POST("/end-users/:id/api-keys/:key_id/rotate", h.PostEndUserAPIKeyRotate)
	group.POST("/end-users/:id/api-keys/:key_id/daily-spending/reset", h.PostEndUserAPIKeyDailySpendingReset)
	group.POST("/end-users/:id/api-keys/:key_id/period-spending/reset", h.PostEndUserAPIKeyPeriodSpendingReset)
	group.GET("/end-users/:id/api-keys/:key_id/daily-spending/reset-history", h.GetEndUserAPIKeyDailySpendingResetHistory)
	group.GET("/end-users/:id/api-keys/:key_id/secret", h.GetEndUserAPIKeySecret)
	group.DELETE("/end-users/:id/api-keys/:key_id", h.DeleteEndUserAPIKey)
	group.POST("/end-users/:id/api-keys/:key_id/default", h.PostEndUserAPIKeyDefault)

	group.GET("/menus", h.GetMenus)
	group.POST("/menus", h.PostMenu)
	group.PATCH("/menus/:code", h.PatchMenu)
	group.DELETE("/menus/:code", h.DeleteMenu)
	group.GET("/permissions", h.GetPermissions)
	group.GET("/roles", h.GetRoles)
	group.POST("/roles", h.PostRole)
	group.PUT("/roles/:id/permissions", h.PutRolePermissions)
	group.PUT("/roles/:id/users", h.PutRoleUsers)
	group.DELETE("/roles/:id", h.DeleteRole)
	group.GET("/audit-logs", h.GetAuditLogs)
	group.DELETE("/audit-logs", h.ClearAuditLogs)
	group.GET("/audit-logs/:id", h.GetAuditLog)
	group.DELETE("/audit-logs/:id", h.DeleteAuditLog)
	group.GET("/ip-access/rules", h.GetIPAccessRules)
	group.POST("/ip-access/rules", h.PostIPAccessRule)
	group.PATCH("/ip-access/rules/:id", h.PatchIPAccessRule)
	group.DELETE("/ip-access/rules/:id", h.DeleteIPAccessRule)
	group.GET("/ip-access/status", h.GetIPAccessStatus)
	group.GET("/ip-access/policy", h.GetIPAccessPolicy)
	group.PUT("/ip-access/policy", h.PutIPAccessPolicy)
	group.PATCH("/ip-access/rules", h.PatchIPAccessRulesBulk)
	group.GET("/auth-attempts", h.GetAuthAttempts)
	group.GET("/auth-attempts/summary", h.GetAuthAttemptSummary)
	group.GET("/auth-attempts/export", h.GetAuthAttemptsExport)
}
