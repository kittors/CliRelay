package management

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/enduser"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalaccess"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
)

// The templates a portal user keeps for their own API keys (enduser.KeyTemplate),
// where the administrator lets them (portalaccess.KeyTemplates).

type keyTemplateBody struct {
	Name        string             `json:"name"`
	QuotaLimits *quota.MatrixPatch `json:"quota-limits"`
	ModelRules  []quota.ModelRule  `json:"model-rules"`
	Pricing     *quota.Pricing     `json:"pricing"`
	// Version is the one the change was made from; a new template has none.
	Version int64 `json:"version"`
}

func (b keyTemplateBody) input() enduser.KeyTemplateInput {
	return enduser.KeyTemplateInput{Name: b.Name, QuotaLimits: b.QuotaLimits, ModelRules: b.ModelRules, Pricing: b.Pricing}
}

func keyTemplateError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, enduser.ErrDuplicateTemplateName):
		writeError(c, http.StatusConflict, "duplicate_key_template_name", "已有同名的模板")
	case errors.Is(err, enduser.ErrTooManyTemplates):
		writeError(c, http.StatusConflict, "too_many_key_templates", "模板数量已达上限")
	case errors.Is(err, enduser.ErrTemplateChanged):
		writeError(c, http.StatusConflict, "key_template_version_conflict", "模板已在别处修改，请查看最新内容后再保存")
	default:
		endUserError(c, err)
	}
}

func (h *Handler) GetPortalKeyTemplates(c *gin.Context) {
	user, ok := h.portalFeatureAccess(c, portalaccess.KeyTemplates)
	if !ok {
		return
	}
	items, err := h.endUserService().ListKeyTemplates(c.Request.Context(), user.TenantID, user.ID)
	if err != nil {
		keyTemplateError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "limit": enduser.MaxKeyTemplates})
}

func (h *Handler) PostPortalKeyTemplate(c *gin.Context) {
	h.savePortalKeyTemplate(c, http.StatusCreated, func(user enduser.User, body keyTemplateBody) (enduser.KeyTemplate, error) {
		return h.endUserService().CreateKeyTemplate(c.Request.Context(), user.TenantID, user.ID, body.input())
	})
}

// PutPortalKeyTemplate also changes every key that follows the template.
func (h *Handler) PutPortalKeyTemplate(c *gin.Context) {
	h.savePortalKeyTemplate(c, http.StatusOK, func(user enduser.User, body keyTemplateBody) (enduser.KeyTemplate, error) {
		saved, err := h.endUserService().UpdateKeyTemplate(c.Request.Context(), user.TenantID, user.ID, c.Param("id"), body.Version, body.input())
		if err != nil || len(saved.KeyIDs) == 0 {
			return saved, err
		}
		return saved, h.refreshAPIKeyCache()
	})
}

func (h *Handler) savePortalKeyTemplate(c *gin.Context, status int, save func(enduser.User, keyTemplateBody) (enduser.KeyTemplate, error)) {
	user, ok := h.portalFeatureAccess(c, portalaccess.KeyTemplates)
	if !ok {
		return
	}
	var body keyTemplateBody
	if err := c.ShouldBindJSON(&body); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	saved, err := save(user, body)
	if err != nil {
		keyTemplateError(c, err)
		return
	}
	c.JSON(status, saved)
}

// DeletePortalKeyTemplate leaves the keys that followed it as they are.
func (h *Handler) DeletePortalKeyTemplate(c *gin.Context) {
	user, ok := h.portalFeatureAccess(c, portalaccess.KeyTemplates)
	if !ok {
		return
	}
	if err := h.endUserService().DeleteKeyTemplate(c.Request.Context(), user.TenantID, user.ID, c.Param("id")); err != nil {
		keyTemplateError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
