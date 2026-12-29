package management

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/announcement"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// What a tenant tells the people who use it (package announcement):
//
//	GET    /announcements                  every announcement, over ones included
//	GET    /announcements/audience         who one can be addressed to, by name
//	POST   /announcements                  publish, now or later
//	PUT    /announcements/:id              change one that is not over
//	POST   /announcements/:id/withdraw     end it now, keeping it on record
//	DELETE /announcements/:id              remove it from the record
//	POST   /v0/management/public/announcements   what a user reads
//
// The public side answers a portal session or the key itself, and never says who
// else an announcement is for.

func announcements() announcement.Store { return announcement.Store{DB: usage.RuntimeDB} }

// announcementView is an announcement with where it stands, which only the
// server's clock can tell.
type announcementView struct {
	announcement.Announcement
	Status announcement.Status `json:"status"`
}

func viewAnnouncement(item announcement.Announcement) announcementView {
	return announcementView{Announcement: item, Status: item.StatusAt(time.Now())}
}

// publicAnnouncement is what a user gets of one.
type publicAnnouncement struct {
	ID          string             `json:"id"`
	Title       string             `json:"title,omitempty"`
	Body        string             `json:"body"`
	Level       announcement.Level `json:"level"`
	PublishedAt time.Time          `json:"published_at"`
	EndsAt      *time.Time         `json:"ends_at,omitempty"`
	// Revision changes when a user who has put the announcement away should see
	// it again.
	Revision time.Time `json:"revision"`
}

func writeAnnouncementError(c *gin.Context, action string, err error) {
	for _, known := range []struct {
		err     error
		status  int
		code    string
		message string
	}{
		{announcement.ErrNotFound, http.StatusNotFound, "announcement_not_found", "announcement not found：公告不存在，可能已被删除"},
		{announcement.ErrChanged, http.StatusConflict, "announcement_changed", "公告刚被别人改过，先看看现在的内容再改"},
		{announcement.ErrOver, http.StatusConflict, "announcement_over", "公告已经结束，不能再改；要再发一次请新建"},
		{announcement.ErrNoBody, http.StatusBadRequest, "announcement_empty", "请填写公告内容"},
		{announcement.ErrTitleTooLong, http.StatusBadRequest, "announcement_title_too_long", "公告标题不能超过 60 个字"},
		{announcement.ErrBodyTooLong, http.StatusBadRequest, "announcement_too_long", "公告内容不能超过 2000 个字"},
		{announcement.ErrUnknownLevel, http.StatusBadRequest, "announcement_level_invalid", "invalid level：公告级别只能是 normal 或 important"},
		{announcement.ErrUnknownAudience, http.StatusBadRequest, "announcement_audience_invalid", "invalid audience：公告对象只能是 everyone、accounts、keys 或 selected"},
		{announcement.ErrNobodySelected, http.StatusBadRequest, "announcement_nobody_selected", "请至少选一个门户用户或 Key"},
		{announcement.ErrTooManySelected, http.StatusBadRequest, "announcement_too_many_selected", "一条公告最多选 500 个门户用户和 500 个 Key"},
		{announcement.ErrEndsTooEarly, http.StatusBadRequest, "announcement_ends_too_early", "结束时间要晚于发布时间，也要晚于现在"},
		{announcement.ErrNoDatabase, http.StatusServiceUnavailable, "announcements_not_persistent", "没有可用的数据库，公告无法保存"},
	} {
		if errors.Is(err, known.err) {
			writeError(c, known.status, known.code, known.message)
			return
		}
	}
	writeInternalError(c, action, err)
}

// GetAnnouncements lists the tenant's announcements, the latest first.
func (h *Handler) GetAnnouncements(c *gin.Context) {
	items, err := announcements().List(c.Request.Context(), effectiveTenantID(c))
	if err != nil {
		writeAnnouncementError(c, "读取公告", err)
		return
	}
	views := make([]announcementView, 0, len(items))
	for _, item := range items {
		views = append(views, viewAnnouncement(item))
	}
	c.JSON(http.StatusOK, gin.H{
		"items":     views,
		"title_max": announcement.MaxTitleRunes, "body_max": announcement.MaxBodyRunes, "selected_max": announcement.MaxSelected,
	})
}

type announcementAccount struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name,omitempty"`
}

type announcementKey struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// AccountID is the portal account the key belongs to, if it does.
	AccountID string `json:"account_id,omitempty"`
}

// GetAnnouncementAudience names the accounts and the keys an announcement can be
// addressed to. It is a list of its own because writing announcements does not
// take the permission to manage either, and it carries no key.
func (h *Handler) GetAnnouncementAudience(c *gin.Context) {
	tenantID := effectiveTenantID(c)
	users, err := h.endUserService().ListUserBriefs(c.Request.Context(), tenantID)
	if err != nil {
		writeInternalError(c, "读取门户用户", err)
		return
	}
	accounts := make([]announcementAccount, 0, len(users))
	for _, user := range users {
		accounts = append(accounts, announcementAccount{ID: user.ID, Username: user.Username, DisplayName: user.DisplayName})
	}
	rows := usage.ListAPIKeysForTenant(tenantID)
	keys := make([]announcementKey, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, announcementKey{ID: row.ID, Name: row.Name, AccountID: row.EndUserID})
	}
	c.JSON(http.StatusOK, gin.H{"accounts": accounts, "keys": keys})
}

// bindAnnouncement reads the draft, without the accounts and keys the tenant
// does not have: the form may have been open while one was deleted.
func (h *Handler) bindAnnouncement(c *gin.Context) (announcement.Draft, bool) {
	var draft announcement.Draft
	if err := c.ShouldBindJSON(&draft); err != nil {
		writeInvalidBodyError(c, err)
		return draft, false
	}
	if draft.Audience == announcement.Selected {
		known, err := h.portalSubjects(c.Request.Context(), effectiveTenantID(c))
		if err != nil {
			writeInternalError(c, "读取公告对象", err)
			return draft, false
		}
		draft.AccountIDs = slices.DeleteFunc(draft.AccountIDs, func(id string) bool { return !known.Account(strings.TrimSpace(id)) })
		draft.KeyIDs = slices.DeleteFunc(draft.KeyIDs, func(id string) bool { return !known.Key(strings.TrimSpace(id)) })
	}
	return draft, true
}

func announcementAuthor(c *gin.Context) string {
	principal, _ := principalFromContext(c)
	return principal.User.Username
}

// PostAnnouncement publishes an announcement, now or at the time it names.
func (h *Handler) PostAnnouncement(c *gin.Context) {
	draft, ok := h.bindAnnouncement(c)
	if !ok {
		return
	}
	item, err := announcements().Create(c.Request.Context(), effectiveTenantID(c), announcementAuthor(c), draft, time.Now())
	if err != nil {
		writeAnnouncementError(c, "发布公告", err)
		return
	}
	c.JSON(http.StatusCreated, viewAnnouncement(item))
}

// PutAnnouncement changes one that is not over.
func (h *Handler) PutAnnouncement(c *gin.Context) {
	draft, ok := h.bindAnnouncement(c)
	if !ok {
		return
	}
	item, err := announcements().Update(c.Request.Context(), effectiveTenantID(c), c.Param("id"), announcementAuthor(c), draft, time.Now())
	if err != nil {
		writeAnnouncementError(c, "保存公告", err)
		return
	}
	c.JSON(http.StatusOK, viewAnnouncement(item))
}

// PostAnnouncementWithdraw takes one down, or calls off one that has not started.
func (h *Handler) PostAnnouncementWithdraw(c *gin.Context) {
	item, err := announcements().TakeDown(c.Request.Context(), effectiveTenantID(c), c.Param("id"), announcementAuthor(c), time.Now())
	if err != nil {
		writeAnnouncementError(c, "撤下公告", err)
		return
	}
	c.JSON(http.StatusOK, viewAnnouncement(item))
}

// DeleteAnnouncement removes one from the record.
func (h *Handler) DeleteAnnouncement(c *gin.Context) {
	if err := announcements().Delete(c.Request.Context(), effectiveTenantID(c), c.Param("id")); err != nil {
		writeAnnouncementError(c, "删除公告", err)
		return
	}
	c.Status(http.StatusNoContent)
}

// PostPublicAnnouncements tells a portal user, or the holder of an API key, what
// their tenant has to say to them right now.
func (h *Handler) PostPublicAnnouncements(c *gin.Context) {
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
	items, err := h.liveAnnouncements(c.Request.Context(), subject)
	if err != nil {
		writeAnnouncementError(c, "读取公告", err)
		return
	}
	out := make([]publicAnnouncement, 0, len(items))
	for _, item := range items {
		out = append(out, publicAnnouncement{
			ID: item.ID, Title: item.Title, Body: item.Body, Level: item.Level,
			PublishedAt: item.StartsAt, EndsAt: item.EndsAt, Revision: item.RevisedAt,
		})
	}
	c.JSON(http.StatusOK, gin.H{"items": out})
}

// liveAnnouncements is what the subject is told now, in the order to show it.
func (h *Handler) liveAnnouncements(ctx context.Context, subject publicUsageSubject) ([]announcement.Announcement, error) {
	reader := announcement.Reader{AccountID: subject.EndUserID}
	if subject.APIKeyRow != nil {
		reader = announcement.Reader{KeyID: subject.APIKeyRow.ID}
	} else {
		keys, err := h.endUserService().ListKeyIDs(ctx, subject.TenantID, subject.EndUserID)
		if err != nil {
			return nil, err
		}
		reader.OwnKeyIDs = keys
	}
	return announcements().LiveFor(ctx, subject.TenantID, reader, time.Now())
}
