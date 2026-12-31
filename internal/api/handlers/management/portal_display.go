package management

import (
	"context"
	"errors"
	"slices"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/enduser"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/settings/store"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/portalaccess"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// portalDisplay says which of their own figures a portal user, or whoever looks
// an API key up, is shown (the display features of package portalaccess).
//
// What it withholds never leaves the server: it is missing from the answer or 0
// there, and the answer carries this value so that a page can tell a withheld
// figure from an empty one.
type portalDisplay struct {
	TodayUsage   bool `json:"today-usage"`
	RequestsLeft bool `json:"requests-left"`
	Balance      bool `json:"balance"`
	RequestCosts bool `json:"request-costs"`
}

func newPortalDisplay(settings portalaccess.Settings, scope portalaccess.Scope) portalDisplay {
	return portalDisplay{
		TodayUsage:   settings.Allowed(scope, portalaccess.TodayUsage),
		RequestsLeft: settings.Allowed(scope, portalaccess.RequestsLeft),
		Balance:      settings.Allowed(scope, portalaccess.Balance),
		RequestCosts: settings.Allowed(scope, portalaccess.RequestCosts),
	}
}

// publicSubjectDisplay is the display of a public lookup.
func (h *Handler) publicSubjectDisplay(c *gin.Context, subject publicUsageSubject) (portalDisplay, error) {
	display, _, err := h.publicSubjectShown(c, subject)
	return display, err
}

// publicSubjectShown is that and, for the holder of a key, every feature the
// lookup has. A key nobody has gets empty figures whatever this says, so it is
// not worth a read.
func (h *Handler) publicSubjectShown(c *gin.Context, subject publicUsageSubject) (portalDisplay, map[portalaccess.Feature]bool, error) {
	if !subject.known() {
		return portalDisplay{TodayUsage: true, RequestsLeft: true, Balance: true, RequestCosts: true}, nil, nil
	}
	settings, scope, err := h.publicSubjectAccess(c, subject)
	if errors.Is(err, enduser.ErrNotFound) {
		// The account is gone, and with it what its profile withheld.
		return portalDisplay{}, nil, nil
	}
	if err != nil {
		return portalDisplay{}, nil, err
	}
	var features map[portalaccess.Feature]bool
	if scope.ByKey {
		features = make(map[portalaccess.Feature]bool)
		for _, feature := range portalaccess.KeyFeatures() {
			features[feature] = settings.Allowed(scope, feature)
		}
	}
	return newPortalDisplay(settings, scope), features, nil
}

// accountPortalDisplay is the display of a portal account.
func accountPortalDisplay(ctx context.Context, user enduser.User) (portalDisplay, error) {
	settings, _, err := store.PortalAccessSettings{}.Load(ctx, user.TenantID)
	if err != nil {
		return portalDisplay{}, err
	}
	return newPortalDisplay(settings, accountPortalScope(user)), nil
}

func (d portalDisplay) shows(metric quota.Metric) bool {
	if metric == quota.MetricCost {
		return d.Balance
	}
	return d.RequestsLeft
}

// limits keeps the limits whose remainder may be shown.
func (d portalDisplay) limits(m quota.Matrix) quota.Matrix {
	if !d.Balance {
		m.Cost = quota.WindowValues{}
	}
	if !d.RequestsLeft {
		m.Requests, m.Tokens = quota.WindowValues{}, quota.WindowValues{}
	}
	return m
}

// used keeps what counts against limits that may be shown. What was used today
// without a limit on the day is TodayUsage's to show.
func (d portalDisplay) used(used, limits quota.Matrix) quota.Matrix {
	used = d.limits(used)
	if !d.TodayUsage {
		for _, metric := range quota.OrderedMetrics {
			if limits.Value(metric, quota.PeriodDay) <= 0 {
				used.Set(metric, quota.PeriodDay, 0)
			}
		}
	}
	return used
}

func (d portalDisplay) usageView(view *quota.UsageView, limits quota.Matrix, rules []quota.ModelRule) *quota.UsageView {
	if view == nil {
		return nil
	}
	out := *view
	out.Total = d.used(view.Total, limits)
	out.Rules = slices.Clone(view.Rules)
	for i := range out.Rules {
		ruleLimits := quota.Matrix{}
		if at := slices.IndexFunc(rules, func(rule quota.ModelRule) bool { return rule.ID == out.Rules[i].ID }); at >= 0 {
			ruleLimits = rules[at].Limits
		}
		out.Rules[i].Used = d.used(out.Rules[i].Used, ruleLimits)
	}
	if view.InFlight != nil {
		held := *view.InFlight
		if !d.Balance {
			held.Cost = 0
		}
		if !d.RequestsLeft {
			held.Requests, held.Tokens = 0, 0
		}
		out.InFlight = &held
	}
	return &out
}

// user withholds the figures of an account from its own portal.
func (d portalDisplay) user(user enduser.User) enduser.User {
	user.QuotaUsage = d.usageView(user.QuotaUsage, user.QuotaLimits, user.ModelRules)
	user.QuotaLimits = d.limits(user.QuotaLimits)
	user.ModelRules = slices.Clone(user.ModelRules)
	for i := range user.ModelRules {
		user.ModelRules[i].Limits = d.limits(user.ModelRules[i].Limits)
	}
	if !d.RequestsLeft {
		user.DailyLimit, user.TotalQuota = 0, 0
	}
	if !d.Balance {
		user.SpendingLimit, user.DailySpendingLimit = 0, 0
		user.PeriodSpendingLimits = quota.PeriodSpendingLimits{}
		user.PeriodSpending = []quota.PeriodSpending{}
		user.LifetimeSpendingUsed = 0
	}
	if !d.Balance && !d.TodayUsage {
		user.DailySpendingUsed = 0
	}
	return user
}

// key withholds what a key has used. Its limits stay: they are the owner's own
// to set, and the form that changes them starts from them.
func (d portalDisplay) key(key enduser.APIKey) enduser.APIKey {
	key.QuotaUsage = d.usageView(key.QuotaUsage, key.QuotaLimits, key.ModelRules)
	if !d.Balance {
		key.PeriodSpending = []quota.PeriodSpending{}
		key.LifetimeSpendingUsed = 0
		key.AccountSpending = nil
	}
	if !d.Balance && !d.TodayUsage {
		key.DailySpendingUsed = 0
	}
	return key
}

// chart withholds the costs in the answer of the public chart lookup, and logs
// does the same for the request log. Both write what is shown into the answer.
func (d portalDisplay) chart(payload map[string]any) map[string]any {
	payload["display"] = d
	if d.RequestCosts {
		return payload
	}
	days, _ := payload["heatmap_series"].([]usage.DailyHeatmapPoint)
	for i := range days {
		days[i].Cost = 0
	}
	models, _ := payload["model_distribution"].([]usage.ModelDistributionPoint)
	for i := range models {
		models[i].Cost = 0
	}
	keys, _ := payload["api_key_distribution"].([]usage.PublicAPIKeyDistributionPoint)
	for i := range keys {
		keys[i].Cost = 0
	}
	withholdTotalCost(payload)
	return payload
}

func (d portalDisplay) logs(payload map[string]any) map[string]any {
	payload["display"] = d
	if d.RequestCosts {
		return payload
	}
	rows, _ := payload["items"].([]usage.LogRow)
	for i := range rows {
		rows[i].Cost = 0
	}
	withholdTotalCost(payload)
	return payload
}

func withholdTotalCost(payload map[string]any) {
	if stats, ok := payload["stats"].(usage.LogStats); ok {
		stats.TotalCost = 0
		payload["stats"] = stats
	}
}
