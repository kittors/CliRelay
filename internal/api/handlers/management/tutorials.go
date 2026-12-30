package management

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/store"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalaccess"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/tutorial"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	log "github.com/sirupsen/logrus"
)

// How a tenant's users learn to use the gateway (package tutorial):
//
//	GET    /tutorials             what the tenant wrote, and which ones each page shows
//	POST   /tutorials             a new one
//	PUT    /tutorials/:id         change one
//	DELETE /tutorials/:id         remove one
//	PUT    /tutorials/selection   choose for the portal, the key lookup or both
//	POST   /tutorials/images      a picture for one, as the raw body
//	POST   /v0/management/public/tutorials            what a user reads
//	GET    /v0/management/public/tutorial-images/:id  a picture
//
// Whether a page has tutorials at all is the setup-guide feature of
// /portal-access.

func tutorials() tutorial.Store { return tutorial.Store{DB: usage.RuntimeDB} }

func writeTutorialError(c *gin.Context, action string, err error) {
	for _, known := range []struct {
		err     error
		status  int
		code    string
		message string
	}{
		{tutorial.ErrNotFound, http.StatusNotFound, "tutorial_not_found", "tutorial not found：教程不存在，可能已被删除"},
		{tutorial.ErrChanged, http.StatusConflict, "tutorial_changed", "这篇教程刚被别人改过，先看看现在的内容再改"},
		{tutorial.ErrNoTitle, http.StatusBadRequest, "tutorial_title_required", "请填写教程标题"},
		{tutorial.ErrTitleTooLong, http.StatusBadRequest, "tutorial_title_too_long", "教程标题不能超过 60 个字"},
		{tutorial.ErrSummaryTooLong, http.StatusBadRequest, "tutorial_summary_too_long", "教程简介不能超过 200 个字"},
		{tutorial.ErrNoBody, http.StatusBadRequest, "tutorial_empty", "请填写教程内容"},
		{tutorial.ErrBodyTooLong, http.StatusBadRequest, "tutorial_too_long", "教程内容不能超过 60000 个字"},
		{tutorial.ErrTooMany, http.StatusConflict, "tutorial_too_many", "最多保存 50 篇教程，先删掉不用的"},
		{tutorial.ErrNotAnImage, http.StatusBadRequest, "tutorial_image_type", "只能上传 PNG、JPEG、GIF 或 WebP 图片"},
		{tutorial.ErrImageTooLarge, http.StatusRequestEntityTooLarge, "tutorial_image_too_large", "一张图片不能超过 3 MB"},
		{tutorial.ErrTooManyImages, http.StatusConflict, "tutorial_too_many_images", "图片太多了，先删掉不用的教程"},
		{tutorial.ErrUnknownTutorial, http.StatusBadRequest, "tutorial_unknown", "选中的教程不存在，可能已被删除"},
		{tutorial.ErrTooManySelected, http.StatusBadRequest, "tutorial_too_many_selected", "一个页面最多显示 10 篇教程"},
		{tutorial.ErrNoDatabase, http.StatusServiceUnavailable, "tutorials_not_persistent", "没有可用的数据库，教程无法保存"},
	} {
		if errors.Is(err, known.err) {
			writeError(c, known.status, known.code, known.message)
			return
		}
	}
	writeInternalError(c, action, err)
}

// GetTutorials returns what the tenant wrote and what it shows.
func (h *Handler) GetTutorials(c *gin.Context) {
	ctx, tenantID := c.Request.Context(), effectiveTenantID(c)
	items, err := tutorials().List(ctx, tenantID)
	if err != nil {
		writeTutorialError(c, "读取教程", err)
		return
	}
	selection, _, err := store.PortalTutorialSettings{}.Load(ctx, tenantID)
	if err != nil {
		writeInternalError(c, "读取教程的选用情况", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"items": items, "selection": selection,
		"limits": gin.H{
			"title": tutorial.MaxTitleRunes, "summary": tutorial.MaxSummaryRunes, "body": tutorial.MaxBodyRunes,
			"tutorials": tutorial.MaxPerTenant, "selected": tutorial.MaxSelected, "image_bytes": tutorial.MaxImageBytes,
		},
	})
}

func (h *Handler) PostTutorial(c *gin.Context) {
	var draft tutorial.Draft
	if err := c.ShouldBindJSON(&draft); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	item, err := tutorials().Create(c.Request.Context(), effectiveTenantID(c), announcementAuthor(c), draft, time.Now())
	if err != nil {
		writeTutorialError(c, "保存教程", err)
		return
	}
	c.JSON(http.StatusCreated, item)
}

func (h *Handler) PutTutorial(c *gin.Context) {
	var draft tutorial.Draft
	if err := c.ShouldBindJSON(&draft); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	item, err := tutorials().Update(c.Request.Context(), effectiveTenantID(c), c.Param("id"), announcementAuthor(c), draft, time.Now())
	if err != nil {
		writeTutorialError(c, "保存教程", err)
		return
	}
	c.JSON(http.StatusOK, item)
}

// DeleteTutorial removes one, and from the pages that show it.
func (h *Handler) DeleteTutorial(c *gin.Context) {
	ctx, tenantID := c.Request.Context(), effectiveTenantID(c)
	if err := tutorials().Delete(ctx, tenantID, c.Param("id"), time.Now()); err != nil {
		writeTutorialError(c, "删除教程", err)
		return
	}
	// The pages skip one that is gone, so not tidying up now is no harm.
	if _, err := h.selectTutorials(c, tutorial.SelectionChange{}); err != nil {
		log.WithError(err).Warn("portal tutorials: could not take a deleted one off the pages")
	}
	c.Status(http.StatusNoContent)
}

func (h *Handler) selectTutorials(c *gin.Context, change tutorial.SelectionChange) (tutorial.Selection, error) {
	ctx, tenantID := c.Request.Context(), effectiveTenantID(c)
	items, err := tutorials().List(ctx, tenantID)
	if err != nil {
		return tutorial.Selection{}, err
	}
	written := make(map[string]bool, len(items))
	for _, item := range items {
		written[item.ID] = true
	}
	return store.PortalTutorialSettings{}.Update(ctx, tenantID, change, func(id string) bool { return written[id] })
}

// PutTutorialSelection chooses which tutorials the pages it mentions show.
func (h *Handler) PutTutorialSelection(c *gin.Context) {
	var change tutorial.SelectionChange
	if err := c.ShouldBindJSON(&change); err != nil {
		writeInvalidBodyError(c, err)
		return
	}
	selection, err := h.selectTutorials(c, change)
	if err != nil {
		writeTutorialError(c, "保存教程的选用情况", err)
		return
	}
	c.JSON(http.StatusOK, selection)
}

// PostTutorialImage stores the picture in the body.
func (h *Handler) PostTutorialImage(c *gin.Context) {
	data, err := io.ReadAll(io.LimitReader(c.Request.Body, tutorial.MaxImageBytes+1))
	if err != nil {
		writeReadBodyError(c, err, 0)
		return
	}
	image, err := tutorials().AddImage(c.Request.Context(), effectiveTenantID(c), announcementAuthor(c), data, time.Now())
	if err != nil {
		writeTutorialError(c, "保存图片", err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"id": image.ID})
}

// GetPublicTutorialImage serves a picture. An <img> sends no session, so its id is
// what keeps it to the people who were shown the tutorial.
func (h *Handler) GetPublicTutorialImage(c *gin.Context) {
	image, err := tutorials().ReadImage(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeTutorialError(c, "读取图片", err)
		return
	}
	// It never changes under its id.
	c.Header("Cache-Control", "public, max-age=31536000, immutable")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Data(http.StatusOK, image.Type, image.Bytes)
}

// publicTutorial is what a user gets of one. A built-in one has only its id: the
// page brings the rest along.
type publicTutorial struct {
	ID      string `json:"id"`
	Title   string `json:"title,omitempty"`
	Summary string `json:"summary,omitempty"`
	Body    string `json:"body,omitempty"`
}

type publicTutorials struct {
	Enabled bool             `json:"enabled"`
	Items   []publicTutorial `json:"items"`
}

// PostPublicTutorials answers a portal session or an API key with the tutorials
// chosen for that page.
func (h *Handler) PostPublicTutorials(c *gin.Context) {
	req, status, message := readPublicLookupRequest(c)
	if message != "" {
		writePublicLookupError(c, status, message)
		return
	}
	subject, ok := h.resolvePublicUsageSubject(c, req.APIKey)
	if !ok {
		return
	}
	if !subject.known() {
		writeError(c, http.StatusUnauthorized, "invalid_api_key", "Invalid API key：该密钥不存在或已停用")
		return
	}
	allowed, err := h.publicSubjectAllowed(c, subject, portalaccess.SetupGuide)
	if err != nil {
		writeInternalError(c, "读取门户功能权限", err)
		return
	}
	out := publicTutorials{Enabled: allowed, Items: []publicTutorial{}}
	if !allowed {
		c.JSON(http.StatusOK, out)
		return
	}
	ctx := c.Request.Context()
	selection, _, err := store.PortalTutorialSettings{}.Load(ctx, subject.TenantID)
	if err != nil {
		writeInternalError(c, "读取教程的选用情况", err)
		return
	}
	chosen := selection.Account
	if subject.EndUserID == "" {
		chosen = selection.Key
	}
	for _, id := range chosen {
		if tutorial.Builtin(id) {
			out.Items = append(out.Items, publicTutorial{ID: id})
			continue
		}
		item, err := tutorials().Get(ctx, strings.TrimSpace(subject.TenantID), id)
		if errors.Is(err, tutorial.ErrNotFound) {
			continue
		}
		if err != nil {
			writeInternalError(c, "读取教程", err)
			return
		}
		out.Items = append(out.Items, publicTutorial{ID: item.ID, Title: item.Title, Summary: item.Summary, Body: item.Body})
	}
	c.JSON(http.StatusOK, out)
}
