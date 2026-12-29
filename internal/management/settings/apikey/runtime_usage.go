package apikey

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// attachDailySpendingRuntime fills daily-spending-used / daily-spending-remaining via batch queries.
func (s *Service) attachDailySpendingRuntime(entries []config.APIKeyEntry, rows []usage.APIKeyRow) error {
	if len(entries) == 0 || len(rows) == 0 {
		return nil
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if id := strings.TrimSpace(row.ID); id != "" {
			ids = append(ids, id)
		}
	}
	usedByID, err := usage.QueryPeriodSpendingByAPIKeyIDsForTenant(s.tenantID, ids)
	if err != nil {
		return err
	}
	counts, err := usage.ListDailySpendingResetEventCounts(s.tenantID, ids)
	if err != nil {
		return err
	}
	realSpending, err := usage.QueryRealSpendingByAPIKeyIDsForTenant(s.tenantID, ids)
	if err != nil {
		return err
	}
	for i := range entries {
		id := strings.TrimSpace(rows[i].ID)
		used := usedByID[id]
		if real, ok := realSpending[id]; ok {
			entries[i].RealSpending = &real
		}
		entries[i].PeriodSpendingLimits.Day = entries[i].DailySpendingLimit
		entries[i].DailySpendingUsed = used.Day
		entries[i].LifetimeSpendingUsed = used.Lifetime
		entries[i].PeriodSpending = quota.BuildPeriodSpending(entries[i].PeriodSpendingLimits, used)
		entries[i].DailySpendingRemaining = usage.DailySpendingRemaining(entries[i].DailySpendingLimit, used.Day)
		entries[i].DailySpendingResetCount = counts[id]
	}
	return nil
}
