package aiaccountstatus

import (
	"context"
	"fmt"
	"strings"
	"time"

	xaiauth "github.com/router-for-me/CLIProxyAPI/v6/internal/auth/xai"
	managementapitools "github.com/router-for-me/CLIProxyAPI/v6/internal/management/apitools"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// needsRuntimeQuotaReconcile reports whether local scheduler state has an active
// quota cooldown that still needs ProbeQuotaRecovery. Normal accounts return false
// so status refresh performs only the management probe (one upstream call).
func needsRuntimeQuotaReconcile(auth *coreauth.Auth) bool {
	if auth == nil || auth.Disabled || strings.TrimSpace(auth.ID) == "" {
		return false
	}
	now := time.Now()
	if auth.Quota.Exceeded && auth.Quota.RecoveryRequired {
		return true
	}
	if auth.Unavailable && auth.Quota.Exceeded && auth.NextRetryAfter.After(now) {
		return true
	}
	for _, state := range auth.ModelStates {
		if state == nil {
			continue
		}
		if state.Quota.Exceeded && state.Quota.RecoveryRequired {
			return true
		}
		if state.Unavailable && state.Quota.Exceeded && state.NextRetryAfter.After(now) {
			return true
		}
	}
	return false
}

type refreshFailure struct {
	code          string
	message       string
	summary       string
	detail        string
	recordSubject bool
	recordTenant  bool
	clearResult   bool
}

func (s *Service) failRefresh(jobID, tenantID string, auth *coreauth.Auth, subjectID string, checked time.Time, f refreshFailure) {
	if f.recordSubject {
		_ = usage.UpdateAIAccountSubjectProbeFailure(subjectID, auth.Provider, f.code, f.message, checked)
	}
	if f.recordTenant {
		_ = usage.UpdateAIAccountRefreshFailure(tenantID, subjectID, auth.Index, auth.Provider, string(auth.Status), f.code, f.message, checked)
	}
	msg := f.summary
	if msg == "" {
		msg = sanitizeMsg(f.message)
	}
	s.setResult(jobID, subjectID, func(r *AccountRefreshResult) {
		r.State = RefreshError
		r.ErrorCode = f.code
		if f.summary != "" {
			r.ErrorSummary = f.summary
			r.ErrorDetail = f.detail
		}
		r.ErrorMessage = msg
		r.UpdatedAt = checked
		if f.clearResult {
			r.Result = nil
		}
	})
}

func (s *Service) refreshOne(jobID, tenantID string, auth *coreauth.Auth, subjectID string) {
	now := time.Now().UTC()
	s.setResult(jobID, subjectID, func(r *AccountRefreshResult) {
		r.State = RefreshRunning
		r.UpdatedAt = now
	})
	_ = usage.UpdateAIAccountRefreshState(tenantID, subjectID, auth.Index, auth.Provider, string(RefreshRunning), string(auth.Status), "", "")

	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()

	// Status probe already hits the provider quota endpoint for codex/gemini-cli/etc.
	// Only run ReconcileQuota when the credential has an active runtime quota cooldown,
	// so normal refreshes do not double-call the same upstream URL.
	if needsRuntimeQuotaReconcile(auth) {
		if s.reconcileQuota != nil {
			_, _ = s.reconcileQuota(ctx, auth.ID)
		} else if s.authManager != nil && strings.TrimSpace(auth.ID) != "" {
			_, _ = s.authManager.ReconcileQuota(ctx, auth.ID)
		}
	}

	var probe ProbeResult
	var probeErr error
	var apiTools *managementapitools.Service
	if s.apiToolsFor != nil {
		apiTools = s.apiToolsFor(tenantID)
	}
	probeFn := s.probeFn
	if probeFn == nil {
		probeFn = probeAuth
	}
	if apiTools != nil {
		probe, probeErr = probeFn(ctx, apiTools, s.cfg, auth)
	} else {
		probeErr = fmt.Errorf("api tools unavailable")
	}

	checked := time.Now().UTC()
	if probeErr == nil {
		mergeProviderAssertedFacts(&probe, auth, checked)
	}
	if probeErr != nil {
		classified := classifyProbeError(apiTools, s.cfg, auth, probeErr)
		log.WithFields(log.Fields{
			"auth_subject_id": subjectID, "provider": auth.Provider, "auth_index": auth.Index, "error_code": classified.Code,
		}).WithError(probeErr).Warn("ai account status probe failed; stored quota is kept but not refreshed")
		s.failRefresh(jobID, tenantID, auth, subjectID, checked, refreshFailure{
			code:          classified.Code,
			message:       classified.Summary,
			summary:       classified.Summary,
			detail:        classified.Detail,
			recordSubject: true,
			recordTenant:  true,
		})
		return
	}

	if probe.Unsupported {
		s.failRefresh(jobID, tenantID, auth, subjectID, checked, refreshFailure{
			code:          "unsupported_probe",
			message:       probe.UnsupportedReason,
			recordSubject: true,
			recordTenant:  true,
		})
		return
	}
	// A 200 that parses to zero windows means the upstream payload shape changed or
	// the account genuinely has no quota. Either way the stored windows are carried
	// forward unrefreshed, so surface it instead of silently serving aging values.
	if len(probe.Quotas) == 0 {
		log.WithFields(log.Fields{
			"auth_subject_id": subjectID,
			"provider":        auth.Provider,
			"auth_index":      auth.Index,
		}).Warn("ai account status probe returned no quota windows; stored quota is kept but not refreshed")
	}
	s.applyRuntimeQuotaProbe(ctx, auth, probe)

	healthStatus := strings.TrimSpace(probe.Health)
	if healthStatus == "" {
		healthStatus = "ok"
	}
	record := usage.AIAccountStatusRecord{
		TenantID:               tenantID,
		AuthSubjectID:          subjectID,
		AuthIndex:              auth.Index,
		Provider:               auth.Provider,
		RefreshState:           string(RefreshSuccess),
		HealthStatus:           healthStatus,
		PlanType:               strings.TrimSpace(probe.PlanType),
		Quotas:                 probe.Quotas,
		ResetCreditCount:       probe.ResetCreditCount,
		ResetCreditExpirations: probe.ResetCreditExpirations,
		UpstreamCheckedAt:      &checked,
		ExpiresAt:              probe.Subscription.ExpiresAt,
		UpdatedAt:              checked,
	}
	if len(probe.Quotas) > 0 {
		daily := make(map[string]*float64, len(probe.Quotas))
		points := make([]usage.QuotaSnapshotPoint, 0, len(probe.Quotas))
		for _, q := range probe.Quotas {
			if q.Percent != nil {
				p := *q.Percent
				daily[q.QuotaKey] = &p
			}
			points = append(points, usage.QuotaSnapshotPoint{
				RecordedAt:    checked,
				AuthIndex:     auth.Index,
				Provider:      auth.Provider,
				QuotaKey:      q.QuotaKey,
				QuotaLabel:    q.QuotaLabel,
				Percent:       q.Percent,
				ResetAt:       q.ResetAt,
				WindowSeconds: q.WindowSeconds,
			})
		}
		_ = usage.RecordDailyQuotaSnapshotIdentityForTenant(tenantID, auth.Index, subjectID, auth.Provider, daily)
		_ = usage.RecordQuotaSnapshotPointsIdentityForTenant(tenantID, auth.Index, subjectID, auth.Provider, points)
		if err := usage.RecordAIAccountSubjectQuotaPoints(subjectID, auth.Provider, points); err != nil {
			s.failRefresh(jobID, tenantID, auth, subjectID, checked, refreshFailure{
				code:          "persist_failed",
				message:       err.Error(),
				recordSubject: true,
			})
			return
		}
	}

	// Persist the shared runtime truth before the legacy tenant mirror. Shared
	// status/version must not depend on a legacy reload succeeding.
	if err := usage.UpsertAIAccountSubjectStatus(usage.AIAccountSubjectStatusRecord{
		AuthSubjectID: subjectID, Provider: auth.Provider, LastProbeState: string(RefreshSuccess),
		HealthStatus: healthStatus, PlanType: strings.TrimSpace(probe.PlanType), Subscription: probe.Subscription,
		RestrictionSummary: record.RestrictionSummary, Quotas: probe.Quotas,
		ResetCreditCount: probe.ResetCreditCount, ResetCreditExpirations: probe.ResetCreditExpirations,
		UpstreamCheckedAt: &checked, UpdatedAt: checked,
	}); err != nil {
		s.failRefresh(jobID, tenantID, auth, subjectID, checked, refreshFailure{
			code:         "persist_failed",
			message:      err.Error(),
			recordTenant: true,
			clearResult:  true,
		})
		return
	}

	// Keep the legacy tenant mirror for compatibility while shared remains authoritative.
	upsert := s.upsertStatus
	if upsert == nil {
		upsert = usage.UpsertAIAccountStatus
	}
	if err := upsert(record); err != nil {
		s.failRefresh(jobID, tenantID, auth, subjectID, checked, refreshFailure{
			code:         "persist_failed",
			message:      err.Error(),
			recordTenant: true,
			clearResult:  true,
		})
		return
	}
	legacyPersisted, err := s.loadLegacyPersistedStatus(tenantID, subjectID)
	if err != nil || legacyPersisted == nil {
		msg := "persisted status reload failed"
		if err != nil {
			msg = err.Error()
		}
		s.failRefresh(jobID, tenantID, auth, subjectID, checked, refreshFailure{
			code:         "persist_reload_failed",
			message:      msg,
			recordTenant: true,
			clearResult:  true,
		})
		return
	}
	// DB assigns version = previous+1 on conflict; never invent version from the in-memory draft.
	persisted, err := s.loadPersistedStatus(subjectID)
	if err != nil || persisted == nil {
		msg := "persisted status reload failed"
		if err != nil {
			msg = err.Error()
		}
		s.failRefresh(jobID, tenantID, auth, subjectID, checked, refreshFailure{
			code:         "persist_reload_failed",
			message:      msg,
			recordTenant: true,
			clearResult:  true,
		})
		return
	}
	if s.invalidate != nil {
		s.invalidate(tenantID, auth.Index, subjectID)
	}

	// Progressive view uses DB-truth version/updated fields for frontend monotonic merge.
	view := s.viewFromPersistedRecord(tenantID, auth, *persisted)
	s.setResult(jobID, subjectID, func(r *AccountRefreshResult) {
		r.State = RefreshSuccess
		r.ErrorCode = ""
		r.ErrorMessage = ""
		r.UpdatedAt = checked
		r.Result = view
	})
}

func (s *Service) applyRuntimeQuotaProbe(ctx context.Context, auth *coreauth.Auth, probe ProbeResult) {
	if s == nil || s.authManager == nil || auth == nil || strings.TrimSpace(auth.ID) == "" {
		return
	}
	provider := strings.ToLower(strings.TrimSpace(auth.Provider))
	if provider != "xai" && provider != "x-ai" && provider != "grok" {
		return
	}
	for _, quota := range probe.Quotas {
		if quota.QuotaKey != "weekly_limit" || quota.Percent == nil {
			continue
		}
		// Same threshold the runtime recovery probe uses: percentages now carry
		// upstream precision, and a fraction of a percent left cannot serve a
		// request. Calling that recovered puts the credential back in rotation to
		// take another 402 and cool down again, over and over until the reset.
		exhausted := xaiauth.WeeklyBilling{RemainingPercent: *quota.Percent}.Exhausted()
		result := &coreauth.QuotaProbeResult{
			Recovered:       !exhausted,
			WindowExhausted: exhausted,
			Window:          "week",
			WindowMinutes:   10080,
		}
		if quota.ResetAt != nil && quota.ResetAt.After(time.Now()) {
			result.NextRecoverAt = *quota.ResetAt
		}
		_, _ = s.authManager.UpdateQuotaFromProbe(ctx, auth.ID, result)
		return
	}
}

func (s *Service) loadLegacyPersistedStatus(tenantID, subjectID string) (*usage.AIAccountStatusRecord, error) {
	rows, err := usage.ListAIAccountStatusForTenant(tenantID, []string{subjectID})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("status row missing after upsert")
	}
	rec := rows[0]
	return &rec, nil
}

func (s *Service) loadPersistedStatus(subjectID string) (*usage.AIAccountSubjectStatusRecord, error) {
	rows, err := usage.ListAIAccountSubjectStatus([]string{subjectID})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("status row missing after upsert")
	}
	rec := rows[0]
	return &rec, nil
}
