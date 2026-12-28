package management

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/aiaccountstatus"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// The usage board has two halves with an audience each: what the AI accounts
// used (read like the account list) and who used it (read like the monitor
// center). Both cover whole local days, today included.

const (
	usageBoardDefaultDays = 14
	usageBoardMaxDays     = 90
)

// consumerDaysResponse is the body of GET /usage/daily-consumers.
type consumerDaysResponse struct {
	GeneratedAt time.Time            `json:"generated_at"`
	Days        []string             `json:"days"`
	Consumers   []usage.ConsumerName `json:"consumers"`
	Rows        []consumerDayRow     `json:"rows"`
}

// consumerDayRow leaves out what a request did not name: no consumer for calls
// without a user or key, no account for upstreams that are not AI accounts.
type consumerDayRow struct {
	Day      string  `json:"day"`
	Consumer string  `json:"consumer,omitempty"`
	Account  string  `json:"account,omitempty"`
	Requests int64   `json:"requests"`
	Failures int64   `json:"failures"`
	Tokens   int64   `json:"tokens"`
	Cost     float64 `json:"cost"`
}

func usageBoardDays(c *gin.Context) int {
	days, err := strconv.Atoi(c.Query("days"))
	if err != nil || days <= 0 {
		return usageBoardDefaultDays
	}
	return min(days, usageBoardMaxDays)
}

// GetAIAccountUsageBoard serves GET /ai-accounts/usage-board?days=14. With
// view=overview it is the list of accounts, without the periods of windows
// shorter than a day; with account=<subject> it is that account alone.
func (h *Handler) GetAIAccountUsageBoard(c *gin.Context) {
	tenantID := effectiveTenantID(c)
	options := aiaccountstatus.UsageBoardOptions{Days: usageBoardDays(c), Overview: c.Query("view") == "overview"}
	subject := strings.TrimSpace(c.Query("account"))
	if subject != "" {
		// Not cached: the key would be whatever the caller sent, and one account is
		// cheap to read.
		only := slices.DeleteFunc(usageBoardAccounts(h.currentAuthManager(), tenantID), func(account aiaccountstatus.UsageBoardAccount) bool { return account.Subject != subject })
		board, err := aiaccountstatus.BuildUsageBoard(only, options, time.Now())
		if err != nil {
			writeUsageBoardFailure(c, "ai account usage board", err)
			return
		}
		c.JSON(http.StatusOK, board)
		return
	}
	board, err := h.usageBoard(c.Request.Context(), tenantID, options)
	if err != nil {
		writeUsageBoardFailure(c, "ai account usage board", err)
		return
	}
	c.JSON(http.StatusOK, board)
}

// usageBoard is the board of all the tenant's accounts, shared for a moment by
// everybody who asks: the operators here and the portal's reset periods.
func (h *Handler) usageBoard(ctx context.Context, tenantID string, options aiaccountstatus.UsageBoardOptions) (aiaccountstatus.UsageBoard, error) {
	key := usageBoardCacheKey(tenantID, options.Days) + "|" + strconv.FormatBool(options.Overview)
	return h.boardCache.get(ctx, key, time.Now(), func(_ context.Context, now time.Time) (aiaccountstatus.UsageBoard, error) {
		return aiaccountstatus.BuildUsageBoard(usageBoardAccounts(h.currentAuthManager(), tenantID), options, now)
	})
}

// GetDailyConsumers serves GET /usage/daily-consumers?days=14.
func (h *Handler) GetDailyConsumers(c *gin.Context) {
	tenantID, days := effectiveTenantID(c), usageBoardDays(c)
	response, err := h.consumerCache.get(c.Request.Context(), usageBoardCacheKey(tenantID, days), time.Now(), func(_ context.Context, now time.Time) (consumerDaysResponse, error) {
		return computeConsumerDays(tenantID, days, now)
	})
	if err != nil {
		writeUsageBoardFailure(c, "daily consumers", err)
		return
	}
	c.JSON(http.StatusOK, response)
}

func usageBoardCacheKey(tenantID string, days int) string {
	return tenantID + "|" + strconv.Itoa(days)
}

func writeUsageBoardFailure(c *gin.Context, what string, err error) {
	log.WithError(err).Warn(what + ": could not be computed")
	c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "usage_board_failed", "message": "the usage could not be added up"}})
}

func computeConsumerDays(tenantID string, days int, now time.Time) (consumerDaysResponse, error) {
	response := consumerDaysResponse{GeneratedAt: now.UTC(), Days: usage.LocalDayKeys(days), Rows: []consumerDayRow{}, Consumers: []usage.ConsumerName{}}
	rows, names, err := usage.QueryConsumerDays(tenantID, response.Days[0])
	if err != nil {
		return response, err
	}
	for _, row := range rows {
		response.Rows = append(response.Rows, consumerDayRow{
			Day: row.Day, Consumer: row.Consumer, Account: row.Subject,
			Requests: row.Requests, Failures: row.Failures, Tokens: row.Tokens, Cost: row.Cost,
		})
	}
	response.Consumers = append(response.Consumers, names...)
	return response, nil
}

// usageBoardAccounts lists the tenant's signed-in accounts once per physical
// account, by provider and name. A switched-off account stays in: what it used
// before is still part of the days shown.
func usageBoardAccounts(manager *coreauth.Manager, tenantID string) []aiaccountstatus.UsageBoardAccount {
	if manager == nil {
		return nil
	}
	var out []aiaccountstatus.UsageBoardAccount
	index := make(map[string]int)
	for _, auth := range manager.ListForTenant(tenantID) {
		if auth == nil || isStaticKeyCredential(auth) {
			continue
		}
		identity := usage.ResolveAuthSubjectIdentity(auth)
		if identity == nil || identity.ID == "" {
			continue
		}
		disabled := auth.Disabled || auth.Status == coreauth.StatusDisabled
		if at, dup := index[identity.ID]; dup {
			out[at].Disabled = out[at].Disabled && disabled
			continue
		}
		index[identity.ID] = len(out)
		out = append(out, aiaccountstatus.UsageBoardAccount{
			Subject: identity.ID, Name: accountDisplayName(auth),
			Provider: strings.ToLower(strings.TrimSpace(auth.Provider)), Disabled: disabled,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].Name < out[j].Name
	})
	return out
}
