package routes

import (
	"github.com/gin-gonic/gin"
	managementhandlers "github.com/router-for-me/CLIProxyAPI/v6/internal/api/handlers/management"
)

func registerManagementRegistrationRoutes(group *gin.RouterGroup, h *managementhandlers.Handler) {
	group.GET("/registration", h.GetRegistration)
	group.PUT("/registration/settings", h.PutRegistrationSettings)
	group.PUT("/registration/mail", h.PutRegistrationMail)
	group.POST("/registration/mail/test", h.PostRegistrationMailTest)
	group.GET("/registration/invite-codes", h.GetRegistrationInviteCodes)
	group.POST("/registration/invite-codes", h.PostRegistrationInviteCodes)
	group.POST("/registration/invite-codes/batch", h.PostRegistrationInviteCodesBatch)
	group.PATCH("/registration/invite-codes/:id", h.PatchRegistrationInviteCode)
	group.DELETE("/registration/invite-codes/:id", h.DeleteRegistrationInviteCode)
	group.GET("/registration/invite-rules", h.GetRegistrationInviteRules)
	group.POST("/registration/invite-rules", h.PostRegistrationInviteRules)
	group.PUT("/registration/invite-rules/:id", h.PutRegistrationInviteRules)
	group.DELETE("/registration/invite-rules/:id", h.DeleteRegistrationInviteRules)
	group.GET("/registration/records", h.GetRegistrationRecords)
}

// registerPortalRegistrationRoutes serves people who have no account yet. Each
// handler throttles itself, for the reason the login route does.
func registerPortalRegistrationRoutes(portal *gin.RouterGroup, h *managementhandlers.Handler) {
	portal.GET("/registration", h.GetPortalRegistration)
	portal.POST("/registration", h.PostPortalRegistration)
	portal.POST("/registration/code", h.PostPortalRegistrationCode)
	portal.POST("/registration/code/verify", h.PostPortalRegistrationCodeVerify)
	portal.POST("/registration/invite", h.PostPortalRegistrationInvite)
	// For a signed-in user: their own invite code and what it brought.
	portal.GET("/invites", h.GetPortalInvites)
}
