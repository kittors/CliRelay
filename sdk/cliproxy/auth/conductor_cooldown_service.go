package auth

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/retryhint"
)

type cooldownService struct {
	manager *Manager
}

type resultStateEffects struct {
	shouldResumeModel   bool
	shouldSuspendModel  bool
	suspendReason       string
	clearModelQuota     bool
	setModelQuota       bool
	accountWideCooldown bool
	releaseSticky       bool
}

func newCooldownService(manager *Manager) cooldownService {
	return cooldownService{manager: manager}
}

func (m *Manager) retrySettings() (int, time.Duration) {
	if m == nil {
		return 0, 0
	}
	return int(m.requestRetry.Load()), time.Duration(m.maxRetryInterval.Load())
}

func (m *Manager) closestCooldownWait(providers []string, model string, attempt int) (time.Duration, bool) {
	return newCooldownService(m).closestWait(providers, model, attempt)
}

func (m *Manager) shouldRetryAfterError(err error, attempt int, providers []string, model string, maxWait time.Duration, meta map[string]any) (time.Duration, bool) {
	return newCooldownService(m).shouldRetryAfterError(err, attempt, providers, model, maxWait, meta)
}

func waitForCooldown(ctx context.Context, wait time.Duration) error {
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// MarkResult records an execution result and notifies hooks.
func (m *Manager) MarkResult(ctx context.Context, result Result) {
	newCooldownService(m).markResult(ctx, result)
	// Every attempt's result passes here, a stream that failed after its first
	// byte included, so this is where an upstream content refusal is reported.
	m.observeUpstreamRefusal(ctx, result)
}

func (s cooldownService) closestWait(providers []string, model string, attempt int) (time.Duration, bool) {
	if s.manager == nil || len(providers) == 0 {
		return 0, false
	}
	now := time.Now()
	defaultRetry := int(s.manager.requestRetry.Load())
	if defaultRetry < 0 {
		defaultRetry = 0
	}
	providerSet := make(map[string]struct{}, len(providers))
	for i := range providers {
		key := strings.TrimSpace(strings.ToLower(providers[i]))
		if key == "" {
			continue
		}
		providerSet[key] = struct{}{}
	}
	s.manager.mu.RLock()
	defer s.manager.mu.RUnlock()
	var (
		found   bool
		minWait time.Duration
	)
	for _, auth := range s.manager.auths {
		if auth == nil {
			continue
		}
		providerKey := strings.TrimSpace(strings.ToLower(auth.Provider))
		if _, ok := providerSet[providerKey]; !ok {
			continue
		}
		effectiveRetry := defaultRetry
		if override, ok := auth.RequestRetryOverride(); ok {
			effectiveRetry = override
		}
		if effectiveRetry < 0 {
			effectiveRetry = 0
		}
		if attempt >= effectiveRetry {
			continue
		}
		blocked, reason, next := isAuthBlockedForModel(auth, model, now)
		if !blocked || next.IsZero() || reason == blockReasonDisabled {
			continue
		}
		wait := next.Sub(now)
		if wait < 0 {
			continue
		}
		if !found || wait < minWait {
			minWait = wait
			found = true
		}
	}
	return minWait, found
}

func (s cooldownService) shouldRetryAfterError(err error, attempt int, providers []string, model string, maxWait time.Duration, meta map[string]any) (time.Duration, bool) {
	if err == nil || maxWait <= 0 {
		return 0, false
	}
	if isSinglePickRouteRequest(meta) {
		return 0, false
	}
	if status := statusCodeFromError(err); status == http.StatusOK {
		return 0, false
	}
	if isRequestFault(err) {
		return 0, false
	}
	// A freeze outlasts any cooldown: waiting for a frozen provider's accounts to
	// recover would only end in the same refusal.
	if isProviderAccessFrozen(err) {
		return 0, false
	}
	wait, found := s.closestWait(providers, model, attempt)
	if !found || wait > maxWait {
		return 0, false
	}
	return wait, true
}

func (s cooldownService) markResult(ctx context.Context, result Result) {
	if s.manager == nil || result.AuthID == "" {
		return
	}
	// The proxy failed, not the account (see conductor_egress.go): nothing
	// about the account changed, so there is no state to update or to persist.
	// The hook still hears of the attempt.
	if !result.Success && isEgressUnavailable(result.Error) {
		s.manager.hook.OnResult(ctx, result)
		return
	}

	// What the executor itself published, before the scheduler reads the response
	// for a hint: the weekly-balance probe below keys on whether the executor
	// knew the reset time.
	published := result
	result = withInferredRetryAfter(result, time.Now())

	var effects resultStateEffects
	var cooldown *CooldownNotice
	s.manager.mu.Lock()
	if auth, ok := s.manager.auths[result.AuthID]; ok && auth != nil {
		now := time.Now()
		before := s.manager.cooldownBeforeLocked(auth, result, now)
		effects = s.applyResultLocked(auth, result, now)
		cooldown = s.manager.cooldownNoticeLocked(auth, result, effects, before, now)
		_ = s.manager.persist(withResultPersist(ctx), auth)
	}
	s.manager.mu.Unlock()

	s.applyRegistryEffects(result, effects)
	if effects.releaseSticky && result.StickyKey != "" {
		s.manager.releaseStickyBinding(ctx, result.StickyKey, result.AuthID)
	}
	s.manager.publishCooldown(cooldown)
	s.manager.hook.OnResult(ctx, result)
	if !published.Success && published.RetryAfter == nil && isXAIWeekBalanceExhaustedError(published.Error) {
		probeCtx := context.Background()
		if ctx != nil {
			probeCtx = context.WithoutCancel(ctx)
		}
		go s.manager.probeQuotaRecoveryWithLimit(probeCtx, result.AuthID, false)
	}
}

func (s cooldownService) applyResultLocked(auth *Auth, result Result, now time.Time) resultStateEffects {
	var effects resultStateEffects
	if result.Success {
		s.applySuccessLocked(auth, result, now, &effects)
		return effects
	}
	s.applyFailureLocked(auth, result, now, &effects)
	return effects
}

func (s cooldownService) applySuccessLocked(auth *Auth, result Result, now time.Time, effects *resultStateEffects) {
	if auth == nil {
		return
	}
	s.manager.safetyGuard.recordSuccessLocked(auth.ID, result.SessionKey)
	releaseAccountSafetyHoldOnSuccessLocked(auth, now)
	markClaudeOAuthHealthSuccessLocked(auth, result, now)
	markCodexOAuthHealthSuccessLocked(auth, now)
	markXAIOAuthHealthSuccessLocked(auth, now)
	if result.Model != "" {
		state := ensureModelState(auth, result.Model)
		if activeModelQuotaCooldown(state, now) && !quotaNeedsConfirmedRecovery(state.Quota, now) {
			updateAggregatedAvailability(auth, now)
			auth.UpdatedAt = now
			return
		}
		resetModelState(state, now)
		updateAggregatedAvailability(auth, now)
		if !hasModelError(auth, now) {
			auth.LastError = nil
			auth.StatusMessage = ""
			auth.Status = StatusActive
		}
		auth.UpdatedAt = now
		effects.shouldResumeModel = true
		effects.clearModelQuota = true
		return
	}
	if activeAuthQuotaCooldown(auth, now) && !quotaNeedsConfirmedRecovery(auth.Quota, now) {
		updateAggregatedAvailability(auth, now)
		auth.UpdatedAt = now
		return
	}
	clearAuthStateOnSuccess(auth, now)
}

func (s cooldownService) applyFailureLocked(auth *Auth, result Result, now time.Time, effects *resultStateEffects) {
	if auth == nil {
		return
	}
	if result.Error != nil && isSandboxLockdownError(result.Error) {
		return
	}
	// Client request errors (400 invalid payload/image/etc.) are not auth health
	// signals, so single occurrences do not start a cooldown. However, repeated
	// upstream safety blocks (such as misalignment_policy_violation) or repeated
	// unrecognized 400s on the same account must release session stickiness and
	// pause the account protectively to prevent account bans and cascades.
	if result.Error != nil && isRequestFault(result.Error) {
		freezeDuration, releaseSticky := s.manager.safetyGuard.recordFailureLocked(auth.ID, result.SessionKey, result.Error, now)
		effects.releaseSticky = releaseSticky
		if freezeDuration > 0 {
			applyAccountSafetyCooldownLocked(auth, result, freezeDuration, now, effects)
		}
		return
	}
	result = dropAdvisoryRetryAfter(auth, result)
	if applyClaudeOAuthFailureLocked(auth, result, now, effects) {
		return
	}
	if applyCodexOAuthFailureLocked(auth, result, now, effects) {
		return
	}
	if applyXAIOAuthFailureLocked(auth, result, now, effects) {
		return
	}
	if result.Model != "" {
		s.applyModelFailureLocked(auth, result, now, effects)
		return
	}
	applyAuthFailureState(auth, result.Error, result.RetryAfter, now)
}

func (s cooldownService) applyModelFailureLocked(auth *Auth, result Result, now time.Time, effects *resultStateEffects) {
	state := ensureModelState(auth, result.Model)
	previousStatus := statusCodeFromResult(state.LastError)
	state.Unavailable = true
	state.Status = StatusError
	state.UpdatedAt = now
	if result.Error != nil {
		state.LastError = cloneError(result.Error)
		state.StatusMessage = result.Error.Message
		auth.LastError = cloneError(result.Error)
		auth.StatusMessage = result.Error.Message
	}
	if isResponseStreamIncompleteError(result.Error) {
		state.Unavailable = false
		state.NextRetryAfter = time.Time{}
		auth.Status = StatusError
		auth.UpdatedAt = now
		updateAggregatedAvailability(auth, now)
		return
	}

	statusCode := statusCodeFromResult(result.Error)
	if statusCode != 0 && statusCode == previousStatus {
		state.FailureStreak++
	} else {
		state.FailureStreak = 1
	}
	// xAI Grok Build returns HTTP 402 for weekly usage balance exhaustion.
	// Route those as quota cooldowns (window/retry metadata from executor),
	// not the generic 30m payment_required probe loop.
	if statusCode == 402 && isQuotaExhaustionError(result.Error, result.RetryAfter) {
		applyModelQuotaFailureLocked(auth, state, result, now, effects)
	} else {
		switch statusCode {
		case 401:
			// The upstream rejected the credential, not this model, so every
			// model of the account is held back with it: the ones it has state
			// for here, the others by the selector (credentialRejected). A dead
			// key is then not tried once per model.
			next := now.Add(30 * time.Minute)
			state.NextRetryAfter = next
			holdCredentialModelsLocked(auth, state, result.Error, next, now)
			effects.suspendReason = "unauthorized"
			effects.shouldSuspendModel = true
		case 402, 403:
			// A billing or permission refusal can be about this model alone (a
			// relay key not allowed to use it), so it stays per model. One that
			// keeps coming back is retried less often.
			state.NextRetryAfter = now.Add(repeatedFailureBackoff(30*time.Minute, 2*time.Hour, state.FailureStreak))
			effects.suspendReason = "payment_required"
			effects.shouldSuspendModel = true
		case 404:
			state.NextRetryAfter = now.Add(notFoundCooldown(result.Error, state.FailureStreak))
			effects.suspendReason = "not_found"
			effects.shouldSuspendModel = true
		case 429:
			// A 429 is not automatically an exhausted quota. Google's CloudCode
			// answers "Resource has been exhausted" for ordinary per-minute
			// throttling, and treating that as quota exhaustion suspends the
			// model on an account that still has its full allowance.
			//
			// Observed in production: an antigravity account reporting 100%
			// remaining cycled suspend → resume → suspend within five seconds,
			// repeatedly, because the first request after each recovery drew
			// another throttling 429 and was again read as exhaustion.
			if isTransientRateLimitError(result.Error) {
				applyTransientRateLimitLocked(auth, state, result, now, effects)
				break
			}
			applyModelQuotaFailureLocked(auth, state, result, now, effects)
		case 408, 500, 502, 503, 504:
			// An upstream load-shed says the provider is busy right now, not that
			// this credential is unhealthy. Parking the model for a full minute
			// turns a sub-second blip into an outage once every account in a small
			// pool has been shed, so those back off briefly instead.
			if quotaCooldownDisabledForAuth(auth) {
				state.NextRetryAfter = time.Time{}
			} else if isProxyFailure(result) {
				// The proxy in front of the upstream failed, not this credential.
				state.NextRetryAfter = time.Time{}
			} else if wait, ok := upstreamFailureCooldown(result); ok {
				// The upstream said how long to leave it alone. A capacity
				// refusal names the client's backoff, not how long this
				// credential must stay out: every account would draw the same
				// answer, and the figure an overloaded fleet ships (Codex sends
				// ~370s) would empty a small pool for six minutes. Bound that
				// case; ordinary 5xx hints are still followed.
				if isTransientUpstreamOverloadError(result.Error) {
					wait = min(wait, maxTransientOverloadCooldown)
				}
				state.NextRetryAfter = now.Add(wait)
			} else if isTransientUpstreamOverloadError(result.Error) {
				state.NextRetryAfter = now.Add(transientUpstreamOverloadCooldown)
			} else {
				state.NextRetryAfter = now.Add(1 * time.Minute)
			}
		default:
			state.NextRetryAfter = time.Time{}
			// Anthropic's 529 "overloaded" carries no cooldown of its own; it only
			// backs off when the upstream names a time.
			if statusCode == statusSiteOverloaded && !quotaCooldownDisabledForAuth(auth) {
				if wait, ok := upstreamFailureCooldown(result); ok {
					state.NextRetryAfter = now.Add(wait)
				}
			}
		}
	}

	auth.Status = StatusError
	auth.UpdatedAt = now
	updateAggregatedAvailability(auth, now)
}

func isResponseStreamIncompleteError(err *Error) bool {
	return err != nil && strings.TrimSpace(err.Code) == "response_stream_incomplete"
}

// applyModelQuotaFailureLocked records a provider quota exhaustion against a model.
// Used for classic 429s and for quota-like 402s (e.g. xAI weekly balance exhausted).
func applyModelQuotaFailureLocked(auth *Auth, state *ModelState, result Result, now time.Time, effects *resultStateEffects) {
	if state == nil {
		return
	}
	backoffLevel := state.Quota.BackoffLevel
	cooldown, nextLevel := quotaFailureCooldown(result.Error, result.RetryAfter, backoffLevel, quotaCooldownDisabledForAuth(auth))
	var next time.Time
	if cooldown > 0 {
		next = now.Add(cooldown)
	}
	backoffLevel = nextLevel
	var window string
	var windowMinutes int
	if result.Error != nil {
		window = result.Error.QuotaWindow
		windowMinutes = result.Error.QuotaWindowMinutes
	}
	state.NextRetryAfter = next
	state.Quota = QuotaState{
		Exceeded:         true,
		RecoveryRequired: isXAIWeekBalanceExhaustedError(result.Error),
		Reason:           "quota",
		Window:           window,
		WindowMinutes:    windowMinutes,
		NextRecoverAt:    next,
		BackoffLevel:     backoffLevel,
	}
	if result.Error != nil && result.Error.Message != "" {
		state.StatusMessage = result.Error.Message
	} else {
		state.StatusMessage = "quota exhausted"
	}
	effects.suspendReason = "quota"
	effects.shouldSuspendModel = true
	effects.setModelQuota = true
}

// isQuotaExhaustionError reports whether a non-429 failure should still be treated
// as quota exhaustion (window metadata and/or balance-exhausted body).
func isQuotaExhaustionError(err *Error, retryAfter *time.Duration) bool {
	if err == nil {
		return false
	}
	if err.QuotaWindow != "" || err.QuotaWindowMinutes > 0 {
		return true
	}
	if retryAfter != nil && *retryAfter > 0 && isUsageBalanceExhaustedMessage(err.Message) {
		return true
	}
	return isUsageBalanceExhaustedMessage(err.Message)
}

// isTransientRateLimitError reports whether a 429 describes short-term
// throttling rather than an exhausted allowance.
//
// The distinction is in the message: providers name an exhausted quota
// explicitly ("quota_exhausted", a quotaResetDelay, a daily quota, 额度/余额),
// whereas a bare "resource has been exhausted" is the generic throttle Google
// returns for per-minute limits and a Chinese relay says "请求过于频繁" for the
// same thing. retryhint.ClassifyMessage holds the phrase lists. Anything it does
// not recognise keeps the previous behaviour and is treated as exhaustion, so
// growing the lists can only narrow the cases that suspend a model, never widen
// them.
func isTransientRateLimitError(err *Error) bool {
	return err != nil && retryhint.ClassifyMessage(err.Message) == retryhint.KindRateLimit
}

// applyTransientRateLimitLocked backs off briefly without declaring the model
// out of quota: no quota state, no suspension, so the next scheduling pass can
// use the account again instead of parking it behind a quota cooldown.
func applyTransientRateLimitLocked(auth *Auth, state *ModelState, result Result, now time.Time, effects *resultStateEffects) {
	if state == nil {
		return
	}
	cooldown := transientRateLimitCooldown
	if result.RetryAfter != nil && *result.RetryAfter > 0 {
		cooldown = *result.RetryAfter
	}
	if quotaCooldownDisabledForAuth(auth) {
		cooldown = 0
	}
	if cooldown > 0 {
		state.NextRetryAfter = now.Add(cooldown)
	} else {
		state.NextRetryAfter = time.Time{}
	}
	// Explicitly clear any quota flag a previous misclassification may have set,
	// so one throttled request cannot leave the model parked indefinitely.
	state.Quota = QuotaState{}
	effects.clearModelQuota = true
	auth.Status = StatusError
	auth.UpdatedAt = now
	updateAggregatedAvailability(auth, now)
}

// transientRateLimitCooldown matches the shortest window a provider realistically
// throttles on; a per-minute limit clears within it.
const transientRateLimitCooldown = time.Minute

// transientUpstreamOverloadCooldown is the back-off for a provider load-shed.
// Long enough to let the current spike pass, short enough that a small pool
// recovers before a retrying client can notice it was ever empty.
const transientUpstreamOverloadCooldown = 5 * time.Second

// maxTransientOverloadCooldown bounds a wait an overloaded fleet published for
// itself. It is the client's retry-after, not a statement about this credential.
const maxTransientOverloadCooldown = time.Minute

// isTransientUpstreamOverloadError reports whether a 5xx describes the provider
// shedding load rather than a fault attributable to this credential.
//
// ChatGPT answers `server_is_overloaded` / `service_unavailable_error` inside a
// 200 SSE stream when it is busy; the executor surfaces that as a 502 because no
// other mapping fits. Any account would have drawn the same answer, so the model
// must not be parked on the assumption this one is broken.
//
// Only phrases that name overload count. Anything unrecognised keeps the
// existing one-minute cooldown, so this can only shorten the cases it matches,
// never widen them.
func isTransientUpstreamOverloadError(err *Error) bool {
	if err == nil {
		return false
	}
	haystack := strings.ToLower(err.Code + " " + err.Message)
	if strings.TrimSpace(haystack) == "" {
		return false
	}
	for _, signal := range []string{
		"server_is_overloaded",
		"service_unavailable_error",
		"service_unavailable",
		"overloaded",
	} {
		if strings.Contains(haystack, signal) {
			return true
		}
	}
	return false
}

func isUsageBalanceExhaustedMessage(message string) bool {
	lower := strings.ToLower(strings.TrimSpace(message))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "usage balance exhausted") ||
		strings.Contains(lower, "balance exhausted")
}

func (s cooldownService) applyRegistryEffects(result Result, effects resultStateEffects) {
	registryRef := s.manager.modelRegistry
	if registryRef == nil {
		return
	}
	if effects.clearModelQuota && result.Model != "" {
		registryRef.ClearModelQuotaExceeded(result.AuthID, result.Model)
	}
	if effects.setModelQuota && result.Model != "" {
		registryRef.SetModelQuotaExceeded(result.AuthID, result.Model)
	}
	if effects.shouldResumeModel {
		registryRef.ResumeClientModel(result.AuthID, result.Model)
	} else if effects.shouldSuspendModel {
		registryRef.SuspendClientModel(result.AuthID, result.Model, effects.suspendReason)
	}
}

// notFoundCooldown is how long a model stays held back after a 404. A 404
// that says the model does not exist or the plan leaves it out holds for 12
// hours. A bare one may be a relay's passing routing miss, so it holds for 10
// minutes the first time and twice as long each time it comes back without a
// success in between, up to the same 12 hours.
func notFoundCooldown(failure *Error, streak int) time.Duration {
	const limit = 12 * time.Hour
	if failure != nil && isModelUnavailableMessage(failure.Message) {
		return limit
	}
	return repeatedFailureBackoff(10*time.Minute, limit, streak)
}

// repeatedFailureBackoff is base for the first failure of a streak, doubled
// for each repeat, and never more than limit.
func repeatedFailureBackoff(base, limit time.Duration, streak int) time.Duration {
	wait := base
	for i := 1; i < streak && wait < limit; i++ {
		wait *= 2
	}
	return min(wait, limit)
}

// holdCredentialModelsLocked gives every other model auth has state for the
// cooldown of a 401 one of them got, unless it is held back longer already.
func holdCredentialModelsLocked(auth *Auth, failed *ModelState, failure *Error, until, now time.Time) {
	for _, state := range auth.ModelStates {
		if state == nil || state == failed || state.Status == StatusDisabled {
			continue
		}
		if state.Unavailable && !state.NextRetryAfter.Before(until) {
			continue
		}
		state.Unavailable = true
		state.Status = StatusError
		state.NextRetryAfter = until
		state.UpdatedAt = now
		if failure != nil {
			state.LastError = cloneError(failure)
			state.StatusMessage = failure.Message
		}
	}
}
