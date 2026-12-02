package auth

import (
	"net/http"
	"strings"
	"time"
)

// xAI OAuth health tracks refresh-pending and reauth-required states the same
// way Claude and Codex OAuth do. An expired 6-hour xAI access token used to
// fall through to the generic 30-minute 401 cooldown even though the refresh
// token was still valid.
const (
	XAIOAuthHealthMetadataKey = "xai_oauth_health"

	xaiOAuthHealthStatusActive         = "active"
	xaiOAuthHealthStatusRefreshPending = "refresh_pending"
	xaiOAuthHealthStatusReauthRequired = "reauth_required"

	xaiOAuthRefreshPendingMessage = "xai_oauth_refresh_pending"

	// xaiOAuthRefreshCooldown holds requests briefly while the background
	// refresh loop exchanges the refresh token for a fresh access token.
	xaiOAuthRefreshCooldown = 30 * time.Second
	// xaiOAuthReauthCooldown matches the generic 401 cooldown for dead
	// credentials without a usable refresh token.
	xaiOAuthReauthCooldown = 30 * time.Minute
)

// isXAIOAuthAuth reports whether auth is an xAI OAuth credential (as opposed
// to a static xAI API key).
func isXAIOAuthAuth(auth *Auth) bool {
	if auth == nil {
		return false
	}
	provider := strings.ToLower(strings.TrimSpace(auth.Provider))
	if provider != "xai" && provider != "x-ai" && provider != "grok" {
		return false
	}
	if auth.Attributes != nil {
		if strings.TrimSpace(auth.Attributes["api_key"]) != "" {
			return false
		}
		if strings.EqualFold(strings.TrimSpace(auth.Attributes["auth_kind"]), "api_key") {
			return false
		}
	}
	if auth.Metadata != nil {
		if kind, ok := auth.Metadata["auth_kind"].(string); ok && strings.EqualFold(strings.TrimSpace(kind), "api_key") {
			return false
		}
	}
	return authTokenValue(auth, "access_token", "accessToken") != "" || authRefreshToken(auth) != ""
}

// xaiOAuthRefreshPending reports whether a runtime 401 marked this xAI OAuth
// credential for immediate token refresh.
func xaiOAuthRefreshPending(auth *Auth) bool {
	if !isXAIOAuthAuth(auth) || authRefreshToken(auth) == "" || isPermanentRefreshFailedToken(auth) {
		return false
	}
	health := cloneXAIOAuthHealth(auth)
	if len(health) == 0 {
		return false
	}
	status, _ := health["status"].(string)
	return strings.EqualFold(strings.TrimSpace(status), xaiOAuthHealthStatusRefreshPending)
}

func xaiOAuthReauthRequired(auth *Auth) bool {
	if !isXAIOAuthAuth(auth) {
		return false
	}
	health := cloneXAIOAuthHealth(auth)
	if len(health) == 0 {
		return false
	}
	status, _ := health["status"].(string)
	return strings.EqualFold(strings.TrimSpace(status), xaiOAuthHealthStatusReauthRequired)
}

func xaiOAuthReauthBlockError(auth *Auth) *Error {
	if auth != nil && auth.LastError != nil && CooldownReasonOf(auth.LastError, QuotaState{}) == CooldownReasonReauthRequired {
		return auth.LastError
	}
	reason := ""
	if health := cloneXAIOAuthHealth(auth); len(health) > 0 {
		if r, ok := health["reauth_reason"].(string); ok {
			reason = strings.TrimSpace(r)
		}
	}
	if reason == "" {
		reason = "invalid_grant"
	}
	return &Error{
		HTTPStatus: http.StatusUnauthorized,
		Code:       reason,
		Message:    "re-login required: " + reason,
	}
}

func markXAIOAuthHealthSuccessLocked(auth *Auth, now time.Time) {
	if !isXAIOAuthAuth(auth) {
		return
	}
	if _, ok := auth.Metadata[XAIOAuthHealthMetadataKey]; !ok {
		return
	}
	health := ensureXAIOAuthHealth(auth, now)
	health["status"] = xaiOAuthHealthStatusActive
	health["last_runtime_at"] = formatClaudeOAuthHealthTime(now)
	delete(health, "temporary_unschedulable_until")
	delete(health, "temporary_unschedulable_reason")
	delete(health, "reauth_reason")
	auth.Metadata[XAIOAuthHealthMetadataKey] = health
}

func markXAIOAuthHealthRefreshSuccessLocked(auth *Auth, now time.Time) {
	if !isXAIOAuthAuth(auth) {
		return
	}
	if _, ok := auth.Metadata[XAIOAuthHealthMetadataKey]; !ok {
		return
	}
	health := ensureXAIOAuthHealth(auth, now)
	health["status"] = xaiOAuthHealthStatusActive
	health["last_refresh_at"] = formatClaudeOAuthHealthTime(now)
	delete(health, "temporary_unschedulable_until")
	delete(health, "temporary_unschedulable_reason")
	delete(health, "reauth_reason")
	auth.Metadata[XAIOAuthHealthMetadataKey] = health
}

func markXAIOAuthHealthRefreshPermanentFailureLocked(auth *Auth, now time.Time, err error) bool {
	if !isXAIOAuthAuth(auth) {
		return false
	}
	health := ensureXAIOAuthHealth(auth, now)
	reason := codexRefreshPermanentReason(err)
	health["status"] = xaiOAuthHealthStatusReauthRequired
	health["reauth_reason"] = reason
	health["last_refresh_at"] = formatClaudeOAuthHealthTime(now)
	if err != nil && strings.TrimSpace(err.Error()) != "" {
		health["last_refresh_error"] = trimClaudeOAuthHealthMessage(err.Error())
	}
	delete(health, "temporary_unschedulable_until")
	delete(health, "temporary_unschedulable_reason")
	auth.Metadata[XAIOAuthHealthMetadataKey] = health
	return true
}

func clearXAIOAuthRuntimeRestrictionLocked(auth *Auth, now time.Time) bool {
	if auth == nil || auth.Metadata == nil {
		return false
	}
	if _, ok := auth.Metadata[XAIOAuthHealthMetadataKey]; !ok {
		return false
	}
	health := cloneXAIOAuthHealth(auth)
	changed := false
	if status, _ := health["status"].(string); !strings.EqualFold(strings.TrimSpace(status), xaiOAuthHealthStatusActive) {
		health["status"] = xaiOAuthHealthStatusActive
		changed = true
	}
	for _, key := range []string{"temporary_unschedulable_until", "temporary_unschedulable_reason", "reauth_reason"} {
		if _, ok := health[key]; ok {
			delete(health, key)
			changed = true
		}
	}
	if !changed {
		return false
	}
	health["updated_at"] = formatClaudeOAuthHealthTime(now)
	auth.Metadata[XAIOAuthHealthMetadataKey] = health
	return true
}

// applyXAIOAuthFailureLocked turns a runtime 401 on an xAI OAuth credential
// into a short refresh_pending cooldown when a usable refresh token exists,
// or reauth_required when no refresh token can renew it.
func applyXAIOAuthFailureLocked(auth *Auth, result Result, now time.Time, effects *resultStateEffects) bool {
	if !isXAIOAuthAuth(auth) || statusCodeFromResult(result.Error) != http.StatusUnauthorized {
		return false
	}

	health := ensureXAIOAuthHealth(auth, now)
	health["last_runtime_status"] = http.StatusUnauthorized
	health["last_runtime_at"] = formatClaudeOAuthHealthTime(now)
	health["last_401_at"] = formatClaudeOAuthHealthTime(now)
	if result.Error != nil && strings.TrimSpace(result.Error.Message) != "" {
		health["last_401_message"] = trimClaudeOAuthHealthMessage(result.Error.Message)
	}

	failure := cloneError(result.Error)
	if failure == nil {
		failure = &Error{HTTPStatus: http.StatusUnauthorized}
	}

	if authRefreshToken(auth) != "" && !isPermanentRefreshFailedToken(auth) && !xaiOAuthReauthRequired(auth) {
		next := now.Add(xaiOAuthRefreshCooldown)
		if wait := auth.NextRefreshAfter; wait.After(next) {
			next = wait
		}
		if limit := now.Add(xaiOAuthReauthCooldown); next.After(limit) {
			next = limit
		}
		failure.Code = codexOAuthReasonTokenExpired
		health["status"] = xaiOAuthHealthStatusRefreshPending
		health["temporary_unschedulable_until"] = formatClaudeOAuthHealthTime(next)
		health["temporary_unschedulable_reason"] = codexOAuthReasonTokenExpired
		delete(health, "reauth_reason")
		auth.Metadata[XAIOAuthHealthMetadataKey] = health
		applyXAIOAuthCooldownLocked(auth, result.Model, now, next, StatusActive, xaiOAuthRefreshPendingMessage, failure, codexOAuthReasonTokenExpired, effects)
		return true
	}

	reason := codexOAuthReasonExpiredNoRefresh
	if existingReason, ok := health["reauth_reason"].(string); ok && strings.TrimSpace(existingReason) != "" {
		reason = strings.TrimSpace(existingReason)
	} else if authRefreshToken(auth) != "" && isPermanentRefreshFailedToken(auth) {
		reason = "invalid_grant"
	}
	failure.Code = reason
	health["status"] = xaiOAuthHealthStatusReauthRequired
	health["reauth_reason"] = reason
	delete(health, "temporary_unschedulable_until")
	delete(health, "temporary_unschedulable_reason")
	auth.Metadata[XAIOAuthHealthMetadataKey] = health
	message := "re-login required: " + reason
	applyXAIOAuthCooldownLocked(auth, result.Model, now, now.Add(xaiOAuthReauthCooldown), StatusError, message, failure, "unauthorized", effects)
	return true
}

func applyXAIOAuthCooldownLocked(auth *Auth, model string, now, next time.Time, status Status, message string, failure *Error, suspendReason string, effects *resultStateEffects) {
	if model != "" {
		state := ensureModelState(auth, model)
		state.Unavailable = true
		state.Status = status
		state.StatusMessage = message
		state.NextRetryAfter = next
		state.LastError = cloneError(failure)
		state.Quota = QuotaState{}
		state.UpdatedAt = now
		holdCredentialModelsLocked(auth, state, failure, next, now)
		if effects != nil {
			effects.suspendReason = suspendReason
			effects.shouldSuspendModel = true
		}
		auth.LastError = cloneError(failure)
		auth.StatusMessage = message
		auth.Status = status
		auth.UpdatedAt = now
		updateAggregatedAvailability(auth, now)
		return
	}
	auth.Unavailable = true
	auth.Status = status
	auth.StatusMessage = message
	auth.NextRetryAfter = next
	auth.LastError = cloneError(failure)
	auth.UpdatedAt = now
}

func ensureXAIOAuthHealth(auth *Auth, now time.Time) map[string]any {
	if auth.Metadata == nil {
		auth.Metadata = make(map[string]any)
	}
	health := cloneXAIOAuthHealth(auth)
	if health == nil {
		health = make(map[string]any)
	}
	health["updated_at"] = formatClaudeOAuthHealthTime(now)
	return health
}

func cloneXAIOAuthHealth(auth *Auth) map[string]any {
	if auth == nil || auth.Metadata == nil {
		return nil
	}
	return cloneAnyMap(auth.Metadata[XAIOAuthHealthMetadataKey])
}
