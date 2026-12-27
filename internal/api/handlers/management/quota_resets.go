package management

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/cluster"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/store"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalaccess"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quotareset"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	log "github.com/sirupsen/logrus"
)

// Codex quota handed out ahead of schedule (package quotareset):
//
//	POST /v0/management/public/quota-resets   what a portal user reads
//	GET  /quota-resets                        the same for an operator, with
//	                                          account counts and read errors
//
// The public side says {"enabled": false} to anyone whose permission profile
// does not include portalaccess.QuotaResets, which is everyone until the tenant
// decides otherwise.

// quotaResetProvider is the only upstream that hands out quota this way.
const quotaResetProvider = "codex"

// quotaResetLookback covers the readings that are kept (eight days) and leaves
// the first of them something to be compared with.
const quotaResetLookback = 8 * 24 * time.Hour

// quotaResetFacts is what one computation finds out, for both sides.
type quotaResetFacts struct {
	// Watched is how many of the tenant's Codex accounts report a weekly window.
	Watched int
	Waves   []quotareset.Wave
	// NextDueAt and LastDueAt are when the first and the last of them get their
	// allowance back in the ordinary way.
	NextDueAt, LastDueAt *time.Time
	Feed                 quotareset.Feed
	HasFeed              bool
}

type publicQuotaResets struct {
	Enabled bool             `json:"enabled"`
	Pool    *publicResetPool `json:"pool,omitempty"`
	News    *quotaResetNews  `json:"news,omitempty"`
}

// publicResetPool speaks in shares: how many accounts there are is the
// tenant's business.
type publicResetPool struct {
	Resets    []publicResetWave `json:"resets"`
	NextDueAt *time.Time        `json:"next_due_at,omitempty"`
	LastDueAt *time.Time        `json:"last_due_at,omitempty"`
}

type publicResetWave struct {
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	Share     float64   `json:"share"`
}

type quotaResetNews struct {
	quotareset.Page
	CheckedAt time.Time `json:"checked_at"`
	Stale     bool      `json:"stale"`
	SourceURL string    `json:"source_url"`
}

type adminQuotaResets struct {
	Provider  string            `json:"provider"`
	Accounts  int               `json:"accounts"`
	Waves     []quotareset.Wave `json:"waves"`
	NextDueAt *time.Time        `json:"next_due_at,omitempty"`
	LastDueAt *time.Time        `json:"last_due_at,omitempty"`
	News      *quotaResetNews   `json:"news,omitempty"`
	// Reading says whether the page is being read at all: it is not while no
	// tenant lets anyone see the news.
	Reading  bool       `json:"reading"`
	FailedAt *time.Time `json:"failed_at,omitempty"`
	Error    string     `json:"error,omitempty"`
}

// PostPublicQuotaResets tells a portal user, or the holder of an API key,
// whether Codex has reset its quota.
func (h *Handler) PostPublicQuotaResets(c *gin.Context) {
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
	allowed, err := h.publicSubjectAllowed(c, subject, portalaccess.QuotaResets)
	if err != nil {
		writeInternalError(c, "读取门户功能权限", err)
		return
	}
	if !allowed {
		c.JSON(http.StatusOK, publicQuotaResets{})
		return
	}
	facts, err := h.quotaResetFacts(c.Request.Context(), subject.TenantID)
	if err != nil {
		log.WithError(err).Warn("quota resets: could not be computed")
		writeError(c, http.StatusInternalServerError, "quota_resets_failed", "额度重置情况暂时无法计算，请稍后重试")
		return
	}
	c.JSON(http.StatusOK, facts.public(time.Now()))
}

// GetQuotaResets is the operator's view of the same.
func (h *Handler) GetQuotaResets(c *gin.Context) {
	facts, err := h.quotaResetFacts(c.Request.Context(), strings.TrimSpace(effectiveTenantID(c)))
	if err != nil {
		writeInternalError(c, "读取额度重置情况", err)
		return
	}
	reading, err := store.PortalAccessSettings{}.AnyTenantAllows(c.Request.Context(), portalaccess.QuotaResets)
	if err != nil {
		writeInternalError(c, "读取门户功能权限", err)
		return
	}
	waves := facts.Waves
	if waves == nil {
		waves = []quotareset.Wave{}
	}
	c.JSON(http.StatusOK, adminQuotaResets{
		Provider: quotaResetProvider, Accounts: facts.Watched, Waves: waves,
		NextDueAt: facts.NextDueAt, LastDueAt: facts.LastDueAt, News: facts.news(time.Now()),
		Reading: reading, FailedAt: facts.Feed.FailedAt, Error: facts.Feed.Error,
	})
}

func (f quotaResetFacts) public(now time.Time) publicQuotaResets {
	out := publicQuotaResets{Enabled: true, News: f.news(now)}
	if f.Watched == 0 {
		return out
	}
	pool := publicResetPool{Resets: []publicResetWave{}, NextDueAt: f.NextDueAt, LastDueAt: f.LastDueAt}
	for _, wave := range f.Waves {
		pool.Resets = append(pool.Resets, publicResetWave{StartedAt: wave.StartedAt, EndedAt: wave.EndedAt, Share: wave.Share()})
	}
	out.Pool = &pool
	return out
}

// news is nil until the page has been read once.
func (f quotaResetFacts) news(now time.Time) *quotaResetNews {
	if !f.HasFeed || f.Feed.CheckedAt.IsZero() {
		return nil
	}
	return &quotaResetNews{Page: f.Feed.Page, CheckedAt: f.Feed.CheckedAt, Stale: f.Feed.Stale(now), SourceURL: quotareset.SourceURL}
}

func (h *Handler) quotaResetFacts(ctx context.Context, tenantID string) (quotaResetFacts, error) {
	return h.resetCache.get(ctx, tenantID, usage.NowInUsageZone(), func(ctx context.Context, now time.Time) (quotaResetFacts, error) {
		return h.computeQuotaResetFacts(ctx, tenantID, now)
	})
}

func (h *Handler) computeQuotaResetFacts(ctx context.Context, tenantID string, now time.Time) (quotaResetFacts, error) {
	accounts, err := (alertSources{authManager: h.currentAuthManager}).Accounts(ctx, tenantID, now)
	if err != nil {
		return quotaResetFacts{}, err
	}
	keys := usage.PrimaryWeeklyQuotaKeys(quotaResetProvider)
	var facts quotaResetFacts
	var subjects []string
	seen := map[string]bool{}
	for _, account := range accounts {
		if account.Provider != quotaResetProvider || account.StaticKey || account.Subject == "" || seen[account.Subject] {
			continue
		}
		for _, window := range account.Windows {
			if len(keys) == 0 || window.Key != keys[0] {
				continue
			}
			seen[account.Subject] = true
			subjects = append(subjects, account.Subject)
			facts.due(window.ResetAt, now)
			break
		}
	}
	facts.Watched = len(subjects)
	refills, err := usage.QueryAIAccountQuotaRefills(subjects, keys, now.Add(-quotaResetLookback))
	if err != nil {
		return quotaResetFacts{}, err
	}
	seenRefills := make([]quotareset.Refill, 0, len(refills))
	for _, refill := range refills {
		seenRefills = append(seenRefills, quotareset.Refill{Subject: refill.AuthSubjectID, At: refill.At, DueAt: refill.DueAt})
	}
	facts.Waves = quotareset.Waves(seenRefills, facts.Watched)
	// What the accounts show stands on its own; the page is somebody else's.
	if facts.Feed, facts.HasFeed, err = quotaResetStore().Load(ctx); err != nil {
		log.WithError(err).Warn("quota resets: the stored news could not be read")
	}
	return facts, nil
}

func (f *quotaResetFacts) due(at, now time.Time) {
	if !at.After(now) {
		return
	}
	at = at.UTC()
	if f.NextDueAt == nil || at.Before(*f.NextDueAt) {
		f.NextDueAt = &at
	}
	if f.LastDueAt == nil || at.After(*f.LastDueAt) {
		f.LastDueAt = &at
	}
}

func quotaResetStore() quotareset.Store { return quotareset.Store{DB: usage.RuntimeDB} }

// StartQuotaResetWatcher starts (or restarts) the reading of the public page.
// Like the alert engine it runs on the cluster leader only, and it reads nothing
// while no tenant lets anyone see the news.
func (h *Handler) StartQuotaResetWatcher() {
	if h == nil {
		return
	}
	watcher := quotareset.NewWatcher(quotareset.WatcherOptions{
		Store: quotaResetStore(),
		Wanted: func(ctx context.Context) (bool, error) {
			return store.PortalAccessSettings{}.AnyTenantAllows(ctx, portalaccess.QuotaResets)
		},
		IsLeader: func() bool { return cluster.Default().IsLeader() },
		Client:   h.quotaResetClient,
	})
	h.mu.Lock()
	previous := h.resetWatcher
	h.resetWatcher = watcher
	h.mu.Unlock()
	previous.Stop()
	watcher.Start()
}

func (h *Handler) stopQuotaResetWatcher() {
	h.mu.Lock()
	watcher := h.resetWatcher
	h.resetWatcher = nil
	h.mu.Unlock()
	watcher.Stop()
}

// quotaResetClient goes out the way the server's other requests do.
func (h *Handler) quotaResetClient() *http.Client {
	h.mu.Lock()
	var sdk config.SDKConfig
	if h.cfg != nil {
		sdk = h.cfg.SDKConfig
	}
	h.mu.Unlock()
	return util.SetProxy(&sdk, util.NewHTTPClient(util.DefaultHTTPClientTimeout))
}
