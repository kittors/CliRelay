package routes

import (
	"github.com/gin-gonic/gin"
	managementhandlers "github.com/router-for-me/CLIProxyAPI/v6/internal/api/handlers/management"
)

func registerPublicManagementRoutes(engine *gin.Engine, h *managementhandlers.Handler, opts ManagementOptions) {
	publicMiddlewares := make([]gin.HandlerFunc, 0, 3)
	if opts.Availability != nil {
		publicMiddlewares = append(publicMiddlewares, opts.Availability)
	}
	if opts.PublicNoStore != nil {
		publicMiddlewares = append(publicMiddlewares, opts.PublicNoStore)
	}
	if opts.PublicRateLimit != nil {
		publicMiddlewares = append(publicMiddlewares, opts.PublicRateLimit)
	}

	pub := engine.Group("/v0/management/public")
	pub.Use(publicMiddlewares...)
	usageLogs := h.UsageLogs()
	{
		pub.GET("/ping", h.GetPublicPing)
		pub.GET("/usage", h.GetPublicUsageByAPIKey)
		pub.POST("/usage", h.GetPublicUsageByAPIKey)
		pub.GET("/usage/logs", usageLogs.GetPublicUsageLogs)
		pub.POST("/usage/logs", usageLogs.GetPublicUsageLogs)
		pub.GET("/usage/logs/:id/content", usageLogs.GetPublicLogContent)
		pub.POST("/usage/logs/:id/content", usageLogs.GetPublicLogContent)
		pub.GET("/usage/chart-data", usageLogs.GetPublicUsageChartData)
		pub.POST("/usage/chart-data", usageLogs.GetPublicUsageChartData)
		pub.POST("/usage/summary", h.GetPublicUsageSummary)
		// How the service is doing, for the tenants that publish it.
		pub.POST("/service-status", h.PostPublicServiceStatus)
		// What the tenant has to say to its users.
		pub.POST("/announcements", h.PostPublicAnnouncements)
		// How to use the gateway from one's own computer, and the pictures in it.
		pub.POST("/tutorials", h.PostPublicTutorials)
		pub.GET("/tutorial-images/:id", h.GetPublicTutorialImage)
		// Codex quota handed out ahead of schedule, for the users allowed to know.
		pub.POST("/quota-resets", h.PostPublicQuotaResets)
		// How the account pools renew, for the users allowed to know.
		pub.POST("/reset-periods", h.PostPublicResetPeriods)
		registerPublicBillingRoutes(pub, h)
	}
}
