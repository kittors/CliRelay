package management

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	apikeysettings "github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/apikey"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalaccess"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalappearance"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

type usageSummaryResponse struct {
	Found bool   `json:"found"`
	Range string `json:"range"`
	// Stats is what was used today, absent for a caller who may not see it.
	Stats       *usageStatsBody  `json:"stats,omitempty"`
	Limits      *usageLimitsBody `json:"limits,omitempty"`
	QuotaScopes []quotaScopeBody `json:"quota-scopes,omitempty"`
	// QuotaLeft is how much of every limit that applies is left, for a caller that
	// may see it.
	QuotaLeft []quotaLeftBody `json:"quota-left,omitempty"`
	// Display says which figures the caller may see; the ones it withholds are
	// missing here, or 0 in a quota scope.
	Display portalDisplay `json:"display"`
	// Features says which pages the holder of a key gets besides these figures,
	// absent for a portal account: GET /v0/portal/auth/me tells that one.
	Features map[portalaccess.Feature]bool `json:"features,omitempty"`
	// Appearance is how the tenant wants the page to look, absent for a key nobody
	// has.
	Appearance *portalappearance.Settings `json:"appearance,omitempty"`
}

type usageStatsBody struct {
	TotalCalls  int64   `json:"total_calls"`
	TotalTokens int64   `json:"total_tokens"`
	QuotaCost   float64 `json:"quota_cost"`
}

// quotaLeftBody is what is left of one limit. A request has to pass the limits of
// the key and of the account the key belongs to, so it is the smaller remainder
// of the two. Shared marks the account's: the account's other keys draw on it as
// well. The holder of a key is told that remainder and nothing else about the
// account.
type quotaLeftBody struct {
	Metric quota.Metric `json:"metric"`
	Window quota.Period `json:"window"`
	Left   float64      `json:"left"`
	Shared bool         `json:"shared,omitempty"`
	// ResetsAt is given for the 5 hour window, the only one the server anchors.
	ResetsAt *time.Time `json:"resets-at,omitempty"`
}

type quotaScopeBody struct {
	Scope                string                 `json:"scope"`
	PeriodSpending       []quota.PeriodSpending `json:"period-spending"`
	DailySpendingUsed    float64                `json:"daily-spending-used"`
	LifetimeSpendingUsed float64                `json:"lifetime-spending-used"`
	// Every configured cap, not only the dollar periods above: a subject limited
	// by requests or tokens has an empty PeriodSpending, and a client that reads
	// just that would call it unlimited.
	QuotaLimits quota.Matrix    `json:"quota-limits"`
	QuotaUsage  quota.UsageView `json:"quota-usage"`
}

func newQuotaScopeBody(scope string, period quota.PeriodSpendingLimits, limits quota.Matrix, snapshot usage.QuotaUsageSnapshot, display portalDisplay) quotaScopeBody {
	snapshot.Total = display.used(snapshot.Total, limits)
	if !display.Balance {
		period = quota.PeriodSpendingLimits{}
	}
	used := snapshot.PeriodSpending()
	return quotaScopeBody{
		Scope:                scope,
		PeriodSpending:       quota.BuildPeriodSpending(period, used),
		DailySpendingUsed:    used.Day,
		LifetimeSpendingUsed: used.Lifetime,
		QuotaLimits:          display.limits(limits),
		QuotaUsage:           snapshot.UsageView(nil),
	}
}

// usageLimitsBody exposes only limits that are configured (>0) plus live usage.
type usageLimitsBody struct {
	DailyLimit         *int     `json:"daily-limit,omitempty"`
	DailyUsed          *int64   `json:"daily-used,omitempty"`
	TotalQuota         *int     `json:"total-quota,omitempty"`
	TotalUsed          *int64   `json:"total-used,omitempty"`
	SpendingLimit      *float64 `json:"spending-limit,omitempty"`
	SpendingUsed       *float64 `json:"spending-used,omitempty"`
	DailySpendingLimit *float64 `json:"daily-spending-limit,omitempty"`
	DailySpendingUsed  *float64 `json:"daily-spending-used,omitempty"`
}

// shown drops what display withholds, and is nil once nothing is left.
func (b *usageLimitsBody) shown(display portalDisplay) *usageLimitsBody {
	if b == nil {
		return nil
	}
	out := *b
	if !display.RequestsLeft {
		out.DailyLimit, out.DailyUsed, out.TotalQuota, out.TotalUsed = nil, nil, nil, nil
	}
	if !display.Balance {
		out.SpendingLimit, out.SpendingUsed, out.DailySpendingLimit, out.DailySpendingUsed = nil, nil, nil, nil
	}
	if out == (usageLimitsBody{}) {
		return nil
	}
	return &out
}

// GetPublicUsageSummary returns today's call count and quota cost for an API key.
// It is lightweight enough to be polled.
// `found` reflects API Key existence (not disabled), not whether it was used today.
// When the key has daily/total/spending limits, `limits` includes only those fields.
// What the tenant does not show the caller is left out (portalDisplay).
func (h *Handler) GetPublicUsageSummary(c *gin.Context) {
	req, status, message := readPublicLookupRequest(c)
	if message != "" {
		writePublicLookupError(c, status, message)
		return
	}
	subject, ok := h.resolvePublicUsageSubject(c, req.APIKey)
	if !ok {
		return
	}

	display, features, err := h.publicSubjectShown(c, subject)
	if err != nil {
		writeInternalError(c, "读取门户功能权限", err)
		return
	}
	stats, err := usage.QueryStats(subject.logQueryParams(1))
	if err != nil {
		writeInternalError(c, "查询公开用量汇总", err)
		return
	}

	row := subject.APIKeyRow
	if row == nil && subject.APIKey != "" {
		row = apikeysettings.NewService(nil, apikeysettings.WithTenantID(subject.TenantID)).GetRow(subject.APIKey)
	}
	found := subject.EndUserID != "" && subject.APIKey == ""
	if subject.APIKey != "" {
		found = row != nil && !row.Disabled
	}
	limits := buildPublicUsageLimits(subject.APIKey, row)
	if subject.EndUserID != "" {
		limits = buildEndUserUsageLimits(subject.EndUserID)
	}
	quotas, err := loadPublicQuotas(subject, row)
	if err != nil {
		writeInternalError(c, "查询公开配额使用情况", err)
		return
	}

	resp := usageSummaryResponse{
		Found:       found,
		Range:       "today",
		Limits:      limits.shown(display),
		QuotaScopes: quotas.scopes(subject, display),
		QuotaLeft:   quotas.left(display),
		Display:     display,
		Features:    features,
	}
	if subject.known() {
		resp.Appearance = portalAppearance(c.Request.Context(), subject.TenantID, subject.EndUserID == "")
	}
	if display.TodayUsage {
		resp.Stats = &usageStatsBody{TotalCalls: stats.Total, TotalTokens: stats.TotalTokens, QuotaCost: stats.TotalCost}
	}
	c.JSON(http.StatusOK, resp)
}

func buildEndUserUsageLimits(endUserID string) *usageLimitsBody {
	quota := usage.GetEndUserQuota(endUserID)
	if quota == nil {
		return nil
	}
	effective := usage.EffectiveEndUserQuota(*quota)
	out := &usageLimitsBody{}
	has := false
	if effective.DailyLimit > 0 {
		has = true
		limit := effective.DailyLimit
		out.DailyLimit = &limit
		if n, err := usage.CountTodayByEndUser(endUserID); err == nil {
			out.DailyUsed = &n
		}
	}
	if effective.TotalQuota > 0 {
		has = true
		limit := effective.TotalQuota
		out.TotalQuota = &limit
		if n, err := usage.CountTotalByEndUser(endUserID); err == nil {
			out.TotalUsed = &n
		}
	}
	if limit := effective.TotalSpendingLimit(); limit > 0 {
		has = true
		out.SpendingLimit = &limit
		if n, err := usage.QueryTotalCostByEndUser(endUserID); err == nil {
			out.SpendingUsed = &n
		}
	}
	if effective.DailySpendingLimit > 0 {
		has = true
		limit := effective.DailySpendingLimit
		out.DailySpendingLimit = &limit
		if n, err := usage.QueryTodayCostByEndUser(endUserID); err == nil {
			out.DailySpendingUsed = &n
		}
	}
	if !has {
		return nil
	}
	return out
}

func buildPublicUsageLimits(apiKey string, row *usage.APIKeyRow) *usageLimitsBody {
	if row == nil || row.Disabled {
		return nil
	}
	tenantID := strings.TrimSpace(row.TenantID)
	if tenantID == "" {
		tenantID = usage.ResolveAPIKeyTenant(apiKey)
	}
	effective := usage.EffectiveAPIKeyRowForTenant(tenantID, *row)
	out := &usageLimitsBody{}
	has := false
	if effective.DailyLimit > 0 {
		has = true
		limit := effective.DailyLimit
		out.DailyLimit = &limit
		if n, err := usage.CountTodayByKey(apiKey); err == nil {
			out.DailyUsed = &n
		}
	}
	if effective.TotalQuota > 0 {
		has = true
		limit := effective.TotalQuota
		out.TotalQuota = &limit
		if n, err := usage.CountTotalByKey(apiKey); err == nil {
			out.TotalUsed = &n
		}
	}
	if limit := effective.TotalSpendingLimit(); limit > 0 {
		has = true
		out.SpendingLimit = &limit
		if n, err := usage.QueryTotalCostByKey(apiKey); err == nil {
			out.SpendingUsed = &n
		}
	}
	if effective.DailySpendingLimit > 0 {
		has = true
		limit := effective.DailySpendingLimit
		out.DailySpendingLimit = &limit
		if n, err := usage.QueryTodayCostByKey(apiKey); err == nil {
			out.DailySpendingUsed = &n
		}
	}
	if !has {
		return nil
	}
	return out
}

// publicQuota is one owner of limits, a portal account or a key, and what it has
// used of them.
type publicQuota struct {
	period quota.PeriodSpendingLimits
	limits quota.Matrix
	usage  usage.QuotaUsageSnapshot
	// perDollar turns a dollar left into one of whoever asks: a key can be billed at
	// a rate of its own, and what its account has left is told by its holder's
	// prices. 0 says that money left does not limit them.
	perDollar float64
}

// publicQuotas are the limits a caller's requests have to pass.
type publicQuotas struct {
	account, key *publicQuota
}

func loadPublicQuotas(subject publicUsageSubject, row *usage.APIKeyRow) (publicQuotas, error) {
	var out publicQuotas
	accountID := subject.EndUserID
	if accountID == "" && row != nil && !row.Disabled {
		accountID = strings.TrimSpace(row.EndUserID)
	}
	if accountID != "" {
		if account := usage.GetEndUserQuota(accountID); account != nil {
			effective := usage.EffectiveEndUserQuota(*account)
			snapshot, err := usage.QueryEndUserQuotaUsageSnapshot(subject.TenantID, accountID)
			if err != nil {
				return out, err
			}
			out.account = &publicQuota{period: effective.PeriodSpendingLimits, limits: effective.QuotaMatrix(), usage: snapshot, perDollar: 1}
			if subject.APIKey != "" {
				out.account.perDollar = usage.KeyAmountPerAccountDollar(subject.APIKey)
			}
		}
	}
	// A portal session stands for the account, not for one of its keys.
	if subject.APIKey != "" && row != nil && !row.Disabled {
		period := row.PeriodSpendingLimits
		period.Day = row.DailySpendingLimit
		snapshot, err := usage.QueryAPIKeyQuotaUsageSnapshot(subject.TenantID, row.ID)
		if err != nil {
			return out, err
		}
		limits := apikeysettings.KeyQuotaMatrix(usage.EffectiveAPIKeyRowForTenant(subject.TenantID, *row))
		out.key = &publicQuota{period: period, limits: limits, usage: snapshot, perDollar: 1}
	}
	return out, nil
}

// scopes are the limits and the usage in full: the account's for its own
// session, the key's for whoever holds the key.
func (q publicQuotas) scopes(subject publicUsageSubject, display portalDisplay) []quotaScopeBody {
	out := make([]quotaScopeBody, 0, 2)
	if q.account != nil && subject.EndUserID != "" {
		out = append(out, newQuotaScopeBody("account", q.account.period, q.account.limits, q.account.usage, display))
	}
	if q.key != nil {
		out = append(out, newQuotaScopeBody("key", q.key.period, q.key.limits, q.key.usage, display))
	}
	return out
}

func (q publicQuotas) left(display portalDisplay) []quotaLeftBody {
	var out []quotaLeftBody
	for _, metric := range quota.OrderedMetrics {
		if !display.shows(metric) {
			continue
		}
		for _, window := range quota.OrderedWindows {
			var least *quotaLeftBody
			for _, from := range []*publicQuota{q.key, q.account} {
				left := from.left(metric, window)
				if left != nil && (least == nil || left.Left < least.Left) {
					left.Shared = from == q.account && q.key != nil
					least = left
				}
			}
			if least != nil {
				out = append(out, *least)
			}
		}
	}
	return out
}

// left is nil without a limit on that cell.
func (q *publicQuota) left(metric quota.Metric, window quota.Period) *quotaLeftBody {
	if q == nil || q.limits.Value(metric, window) <= 0 {
		return nil
	}
	out := &quotaLeftBody{Metric: metric, Window: window, Left: max(0, q.limits.Value(metric, window)-q.usage.Total.Value(metric, window))}
	if metric == quota.MetricCost && out.Left > 0 {
		if q.perDollar <= 0 {
			return nil
		}
		out.Left *= q.perDollar
	}
	if window == quota.PeriodFiveHour && !q.usage.FiveHourWindowStart.IsZero() {
		resetsAt := q.usage.FiveHourWindowStart.UTC().Add(quota.FiveHourWindowDuration)
		out.ResetsAt = &resetsAt
	}
	return out
}
