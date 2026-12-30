package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/configsync"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	sqlapikey "github.com/router-for-me/CLIProxyAPI/v6/internal/storage/sqlstore/apikey"
)

// DailyResetFunc resets today's spending baseline for either an end-user or an API key.
// Supplied by the management layer so package billing does not import package usage.
type DailyResetFunc func(ctx context.Context, tenantID string, kind TargetKind, targetID, orderNo string) error

// LifetimeUsageFunc returns everything an end-user or API key has used so far, as
// the lifetime limits count it.
type LifetimeUsageFunc func(tenantID string, kind TargetKind, targetID string) (quota.Matrix, error)

// fulfillOrder applies the purchased plan snapshot to the target account or API key
// inside a transaction and bumps the API key / end-user config sync versions.
func (s *Service) fulfillOrder(ctx context.Context, o Order) (string, error) {
	db := s.store.DB()
	if db == nil {
		return "", ErrUnavailable
	}
	plan := o.PlanSnapshot
	now := time.Now().UTC()

	if plan.Kind == PlanKindDailyReset {
		if s.dailyReset == nil {
			return "", fmt.Errorf("daily reset handler unavailable")
		}
		if err := s.dailyReset(ctx, o.TenantID, o.TargetKind, o.TargetID, o.OrderNo); err != nil {
			return "", err
		}
		return "今日消费额度已重置", nil
	}

	// Read before the transaction: a SQLite store has a single connection.
	var used quota.Matrix
	if s.lifetimeUsage != nil {
		var err error
		if used, err = s.lifetimeUsage(o.TenantID, o.TargetKind, o.TargetID); err != nil {
			return "", fmt.Errorf("read what the target has used: %w", err)
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()

	parts := make([]string, 0, 4)

	switch plan.Kind {
	case PlanKindSubscription:
		days := plan.DurationDays
		if days <= 0 {
			return "", fmt.Errorf("subscription plan missing duration_days")
		}
		var nextExp time.Time
		if o.Source == "admin_manual_from_paid_at" && o.PaidAt != nil {
			// Historical offline payment: compute expiry starting from paid_at + days,
			// preserving any already-longer expiry so backfilling never shortens a customer.
			candidate := o.PaidAt.UTC().Add(time.Duration(days) * 24 * time.Hour)
			var raw any
			if qErr := tx.QueryRowContext(ctx, `
				SELECT expires_at FROM billing_entitlements
				 WHERE tenant_id = ? AND target_kind = ? AND target_id = ?
			`, o.TenantID, string(o.TargetKind), o.TargetID).Scan(&raw); qErr != nil && !errors.Is(qErr, sql.ErrNoRows) {
				return "", qErr
			}
			nextExp = candidate
			if current, ok := parseAnyTime(raw); ok && current.After(nextExp) {
				nextExp = current
			}
			if err := setEntitlementExpiryTx(ctx, tx, o.TenantID, o.TargetKind, o.TargetID, &nextExp, now); err != nil {
				return "", err
			}
		} else {
			var extErr error
			nextExp, extErr = extendEntitlementExpiryTx(ctx, tx, o.TenantID, o.TargetKind, o.TargetID, days, now, now)
			if extErr != nil {
				return "", extErr
			}
		}
		parts = append(parts, fmt.Sprintf("有效期顺延 +%d 天（至 %s）", days, nextExp.In(time.Local).Format("2006-01-02 15:04")))

		if o.TargetKind == TargetKindEndUser && strings.TrimSpace(plan.PermissionProfileID) != "" {
			if err := applyProfileToEndUserTx(ctx, tx, o.TenantID, o.TargetID, strings.TrimSpace(plan.PermissionProfileID)); err != nil {
				return "", err
			}
			parts = append(parts, "已应用权限模板")
		}
		if plan.QuotaAmountUSD > 0 {
			if err := addQuotaTx(ctx, tx, o.TenantID, o.TargetKind, o.TargetID, used, QuotaGrant{CostUSD: plan.QuotaAmountUSD}, now); err != nil {
				return "", err
			}
			parts = append(parts, fmt.Sprintf("累计额度 +$%.2f", plan.QuotaAmountUSD))
		}

	case PlanKindQuotaPack:
		if err := addQuotaTx(ctx, tx, o.TenantID, o.TargetKind, o.TargetID, used, QuotaGrant{CostUSD: plan.QuotaAmountUSD, Requests: plan.QuotaRequests, Tokens: plan.QuotaTokens}, now); err != nil {
			return "", err
		}
		if plan.QuotaAmountUSD > 0 {
			parts = append(parts, fmt.Sprintf("累计额度 +$%.2f", plan.QuotaAmountUSD))
		}
		if plan.QuotaRequests > 0 {
			parts = append(parts, fmt.Sprintf("请求次数 +%d", plan.QuotaRequests))
		}
		if plan.QuotaTokens > 0 {
			parts = append(parts, fmt.Sprintf("Token 额度 +%d", plan.QuotaTokens))
		}

	case PlanKindCustomQuota:
		usd := math.Round((float64(o.AmountCents)/100.0)*plan.RateUSDPerCNY*100) / 100
		if usd <= 0 {
			return "", fmt.Errorf("computed quota USD must be positive")
		}
		if err := addQuotaTx(ctx, tx, o.TenantID, o.TargetKind, o.TargetID, used, QuotaGrant{CostUSD: usd}, now); err != nil {
			return "", err
		}
		parts = append(parts, fmt.Sprintf("累计额度 +$%.2f", usd))

	default:
		return "", fmt.Errorf("unsupported plan kind %q", plan.Kind)
	}

	if err := commitQuotaChange(ctx, tx, o.TenantID); err != nil {
		return "", err
	}
	if s.onQuotaChanged != nil {
		_ = s.onQuotaChanged()
	}
	return strings.Join(parts, " · "), nil
}

// commitQuotaChange commits a change of account or key limits and tells every
// node to reload both.
func commitQuotaChange(ctx context.Context, tx *sql.Tx, tenantID string) error {
	err := configsync.BumpAndCommit(ctx, tx, configsync.DomainAPIKeys, tenantID,
		configsync.Event(configsync.DomainEndUsers, tenantID))
	if err != nil && isMissingTableErr(err) {
		// In unit tests without config_versions table, fall back to direct commit cleanly.
		return tx.Commit()
	}
	return err
}

func applyProfileToEndUserTx(ctx context.Context, tx *sql.Tx, tenantID, userID, profileID string) error {
	profile, err := sqlapikey.LoadPermissionProfileTx(ctx, tx, tenantID, profileID)
	if err != nil {
		return err
	}
	if profile == nil {
		return fmt.Errorf("permission profile %s not found", profileID)
	}
	modelsJSON, _ := json.Marshal(profile.AllowedModels)
	channelsJSON, _ := json.Marshal(profile.AllowedChannels)
	groupsJSON, _ := json.Marshal(profile.AllowedChannelGroups)
	policyJSON := quota.EncodeAccessPolicy(profile.AccessPolicy)
	_, err = tx.ExecContext(ctx, `
		UPDATE end_users
		   SET permission_profile_id = ?,
		       daily_limit = ?, total_quota = ?,
		       daily_spending_limit = ?, five_hour_spending_limit = ?,
		       weekly_spending_limit = ?, monthly_spending_limit = ?,
		       concurrency_limit = ?, rpm_limit = ?, tpm_limit = ?,
		       allowed_models = ?, allowed_channels = ?, allowed_channel_groups = ?,
		       system_prompt = ?, access_policy = ?, updated_at = ?, version = version + 1
		 WHERE tenant_id = ? AND id = ?
	`,
		profile.ID,
		profile.DailyLimit, profile.TotalQuota,
		profile.DailySpendingLimit, profile.PeriodSpendingLimits.FiveHour,
		profile.PeriodSpendingLimits.Week, profile.PeriodSpendingLimits.Month,
		profile.ConcurrencyLimit, profile.RPMLimit, profile.TPMLimit,
		string(modelsJSON), string(channelsJSON), string(groupsJSON),
		profile.SystemPrompt, policyJSON, time.Now().UTC(),
		tenantID, userID,
	)
	return err
}

func isMissingTableErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") || strings.Contains(msg, "does not exist")
}
