package management

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
)

// The accounts people sign in to the panel with: their names and passwords.
//
//	PATCH /v0/auth/profile                        one's own names
//	PATCH /users/:id                              the status, or the names, of a user of the tenant
//	POST  /users/:id/reset-password               a new password for them
//	PATCH /tenants/:id/admins/:user_id            the same for the administrator of a tenant,
//	POST  /tenants/:id/admins/:user_id/password   for the platform

// tenantAdminView is an administrator in the tenant list.
type tenantAdminView struct {
	ID                 string     `json:"id"`
	Username           string     `json:"username"`
	DisplayName        string     `json:"display_name"`
	Status             string     `json:"status"`
	MustChangePassword bool       `json:"must_change_password"`
	LastLoginAt        *time.Time `json:"last_login_at"`
	Version            int64      `json:"version"`
}

type tenantView struct {
	identity.Tenant
	Admins []tenantAdminView `json:"admins"`
}

func (h *Handler) GetTenants(c *gin.Context) {
	tenants, err := h.identity().ListTenants(c.Request.Context())
	if err != nil {
		writeInternalError(c, "获取租户列表", err)
		return
	}
	admins, err := h.identity().TenantAdmins(c.Request.Context())
	if err != nil {
		writeInternalError(c, "获取租户管理员", err)
		return
	}
	items := make([]tenantView, 0, len(tenants))
	for _, tenant := range tenants {
		item := tenantView{Tenant: tenant, Admins: []tenantAdminView{}}
		for _, admin := range admins[tenant.ID] {
			item.Admins = append(item.Admins, tenantAdminView{
				ID: admin.ID, Username: admin.Username, DisplayName: admin.DisplayName, Status: admin.Status,
				MustChangePassword: admin.MustChangePassword, LastLoginAt: admin.LastLoginAt, Version: admin.Version,
			})
		}
		items = append(items, item)
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// userProfileBody is the part of a request that renames an account.
type userProfileBody struct {
	Username    *string `json:"username"`
	DisplayName *string `json:"display_name"`
	Version     int64   `json:"version"`
}

func (b userProfileBody) named() bool { return b.Username != nil || b.DisplayName != nil }

func (b userProfileBody) input() identity.UserProfileInput {
	return identity.UserProfileInput{Username: b.Username, DisplayName: b.DisplayName, Version: b.Version}
}

// PatchOwnProfile renames the signed-in account. A new username takes the
// current password.
func (h *Handler) PatchOwnProfile(c *gin.Context) {
	principal, ok := h.authenticateUserRequest(c)
	if !ok {
		return
	}
	var body struct {
		userProfileBody
		CurrentPassword string `json:"current_password"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	user, err := h.identity().UpdateOwnProfile(c.Request.Context(), principal, body.CurrentPassword, body.input())
	if err != nil {
		identityError(c, err)
		return
	}
	c.JSON(http.StatusOK, user)
}

// PatchUser changes the status of a user or their names, one of the two: each
// raises the version the other would be checked against.
func (h *Handler) PatchUser(c *gin.Context) {
	principal, _ := principalFromContext(c)
	var body struct {
		userProfileBody
		Status string `json:"status"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	if body.named() && body.Status != "" {
		writeError(c, http.StatusBadRequest, "validation_failed", "状态和名称要分开修改")
		return
	}
	var user identity.User
	var err error
	if body.named() {
		user, err = h.identity().UpdateUserProfile(c.Request.Context(), principal, principal.EffectiveTenant.ID, c.Param("id"), body.input())
	} else {
		user, err = h.identity().UpdateUserStatus(c.Request.Context(), principal, principal.EffectiveTenant.ID, c.Param("id"), body.Status, body.Version)
	}
	if err != nil {
		identityError(c, err)
		return
	}
	c.JSON(http.StatusOK, user)
}

func (h *Handler) PostUserResetPassword(c *gin.Context) {
	principal, _ := principalFromContext(c)
	var body struct {
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	if err := h.identity().ResetPassword(c.Request.Context(), principal, principal.EffectiveTenant.ID, c.Param("id"), body.Password); err != nil {
		identityError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// PatchTenantAdmin renames an administrator of a tenant.
func (h *Handler) PatchTenantAdmin(c *gin.Context) {
	principal, _ := principalFromContext(c)
	var body userProfileBody
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	user, err := h.identity().UpdateUserProfile(c.Request.Context(), principal, c.Param("id"), c.Param("user_id"), body.input())
	if err != nil {
		identityError(c, err)
		return
	}
	c.JSON(http.StatusOK, user)
}

// PostTenantAdminPassword sets the password of an administrator of a tenant. An
// empty one is generated and returned, this once.
func (h *Handler) PostTenantAdminPassword(c *gin.Context) {
	principal, _ := principalFromContext(c)
	var body struct {
		Password           string `json:"password"`
		MustChangePassword *bool  `json:"must_change_password"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	mustChange := body.MustChangePassword == nil || *body.MustChangePassword
	generated, err := h.identity().SetPassword(c.Request.Context(), principal, c.Param("id"), c.Param("user_id"), body.Password, mustChange)
	if err != nil {
		identityError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"generated_password": generated})
}
