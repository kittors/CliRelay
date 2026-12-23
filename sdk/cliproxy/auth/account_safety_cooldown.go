package auth

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	"github.com/tidwall/gjson"
)

// SessionSafetyBlockedCode is returned directly by the gateway (HTTP 400) when
// a client session repeatedly triggers upstream safety blocks. Returning a
// non-retryable 400 stops client reconnect loops and prompts the user to open a
// new session instead of hammering upstream accounts.
const SessionSafetyBlockedCode = "session_safety_blocked"

const (
	// accountSafetyWindow bounds how long safety/abnormal-400 events count
	// toward pausing an account.
	accountSafetyWindow = 5 * time.Minute
	// Pause an account once at least 2 distinct sessions hit safety blocks
	// within the window (strong signal of an account-level block/cascade), or
	// after 3 total safety blocks (covers stateless clients and rapid retries).
	accountSafetyDistinctSessionThreshold = 2
	accountSafetyTotalThreshold           = 3

	// Fallback protection for unrecognized repeated 400s (excluding known benign
	// client input errors such as context_length_exceeded or bad JSON).
	accountRepeated400DistinctSessionThreshold = 3
	accountRepeated400TotalThreshold           = 6

	// Session circuit-breaker parameters: after a session hits 2 safety blocks
	// within 10 minutes, stop forwarding it upstream for 10 minutes and tell the
	// user to start a new session.
	sessionSafetyWindow         = 10 * time.Minute
	sessionSafetyBlockThreshold = 2
	sessionSafetyBlockDuration  = 10 * time.Minute
	sessionSafetyMaxEntries     = 8192
)

var (
	accountSafetyBackoffs      = []time.Duration{5 * time.Minute, 15 * time.Minute, 30 * time.Minute}
	accountRepeated400Backoffs = []time.Duration{3 * time.Minute, 10 * time.Minute, 30 * time.Minute}
)

var upstreamSafetyBlockCodes = map[string]struct{}{
	"misalignment_policy_violation": {},
	"cyber_policy":                  {},
	"safety_violation":              {},
	"safety_system_block":           {},
	"policy_violation":              {},
	"content_policy_violation":      {},
}

type safetyFailureEvent struct {
	at         time.Time
	sessionKey string
}

type accountSafetyWindowState struct {
	safetyEvents              []safetyFailureEvent
	safetyBackoffLevel        int
	suspicious400Events       []safetyFailureEvent
	suspicious400BackoffLevel int
}

type sessionSafetyState struct {
	windowStart  time.Time
	lastAt       time.Time
	failures     int
	failedAuths  map[string]struct{}
	blockedUntil time.Time
	lastCode     string
}

// accountSafetyGuard protects upstream accounts from repeated safety-block or
// abnormal-400 hammering while isolating bad client sessions before they can
// cascade across a healthy account pool.
//
// All methods expect the owning Manager's m.mu lock to be held.
type accountSafetyGuard struct {
	accounts map[string]*accountSafetyWindowState
	sessions map[string]*sessionSafetyState
}

// isSessionSafetyBlockedError reports whether err is a gateway-generated
// session safety circuit-breaker refusal.
func isSessionSafetyBlockedError(err error) bool {
	if err == nil {
		return false
	}
	var authErr *Error
	return errors.As(err, &authErr) && authErr != nil && strings.TrimSpace(authErr.Code) == SessionSafetyBlockedCode
}

// isUpstreamSafetyBlockError reports whether err is an upstream safety/policy
// block (such as Codex misalignment_policy_violation or cyber_policy) that
// should trigger sticky release, session circuit breaking, and protective
// account cooldown when repeated.
func isUpstreamSafetyBlockError(err error) bool {
	_, ok := upstreamSafetyBlockSignal(err)
	return ok
}

func upstreamSafetyBlockSignal(err error) (string, bool) {
	if err == nil || isSessionSafetyBlockedError(err) || isContentPolicyViolation(err) {
		return "", false
	}
	var authErr *Error
	if errors.As(err, &authErr) && authErr != nil {
		if code, ok := matchUpstreamSafetyBlockCode(authErr.Code); ok {
			return code, true
		}
		if code, ok := matchUpstreamSafetyBlockBody(authErr.Message); ok {
			return code, true
		}
		if matchUpstreamSafetyBlockPhrase(authErr.Message) {
			return CooldownReasonSafetyBlock, true
		}
	}
	raw := strings.TrimSpace(err.Error())
	if raw == "" {
		return "", false
	}
	if code, ok := matchUpstreamSafetyBlockBody(raw); ok {
		return code, true
	}
	if matchUpstreamSafetyBlockPhrase(raw) {
		return CooldownReasonSafetyBlock, true
	}
	return "", false
}

func matchUpstreamSafetyBlockCode(raw string) (string, bool) {
	code := strings.ToLower(strings.TrimSpace(raw))
	if code == "" {
		return "", false
	}
	_, ok := upstreamSafetyBlockCodes[code]
	return code, ok
}

func matchUpstreamSafetyBlockBody(body string) (string, bool) {
	body = strings.TrimSpace(body)
	if !strings.HasPrefix(body, "{") || !gjson.Valid(body) {
		return "", false
	}
	root := gjson.Parse(body)
	for _, node := range []gjson.Result{root.Get("error"), root.Get("response.error"), root} {
		if !node.IsObject() {
			continue
		}
		if code, ok := matchUpstreamSafetyBlockCode(node.Get("code").String()); ok {
			return code, true
		}
		if matchUpstreamSafetyBlockPhrase(node.Get("message").String()) {
			if c := strings.TrimSpace(node.Get("code").String()); c != "" {
				return strings.ToLower(c), true
			}
			return CooldownReasonSafetyBlock, true
		}
	}
	return "", false
}

func matchUpstreamSafetyBlockPhrase(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false
	}
	for _, phrase := range []string{
		"blocked by our safety systems",
		"potentially unintended activity",
		"flagged for possible cybersecurity risk",
	} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

// isBenignClientInputError identifies ordinary client-side input/format 400s
// that must never put an upstream account into protective cooldown.
func isBenignClientInputError(err error) bool {
	if err == nil {
		return false
	}
	if rfe, ok := errors.AsType[cliproxyexecutor.RequestFaultError](err); ok && rfe != nil && rfe.IsRequestFault() {
		return true
	}
	if isDeadFileReferenceError(err) {
		return true
	}
	var parts []string
	var authErr *Error
	if errors.As(err, &authErr) && authErr != nil {
		if authErr.localRequestFault {
			return true
		}
		parts = append(parts, authErr.Code, authErr.Message)
	}
	parts = append(parts, err.Error())
	combined := strings.ToLower(strings.Join(parts, " "))
	if strings.TrimSpace(combined) == "" {
		return false
	}
	switch {
	case IsContextLengthExceeded(combined),
		strings.Contains(combined, "too many tokens"),
		strings.Contains(combined, "tokens > max"),
		strings.Contains(combined, "tokens exceeds"),
		strings.Contains(combined, "prompt length") && strings.Contains(combined, "tokens"),
		strings.Contains(combined, "below the minimum of") && strings.Contains(combined, "pixels"),
		strings.Contains(combined, "total pixels") && strings.Contains(combined, "minimum"),
		strings.Contains(combined, "invalid image"),
		strings.Contains(combined, "unsupported image"),
		strings.Contains(combined, "image_parse_error"),
		strings.Contains(combined, "invalid_image"),
		strings.Contains(combined, "model is not supported"),
		strings.Contains(combined, "model not supported"),
		strings.Contains(combined, "not supported when using codex"),
		strings.Contains(combined, "valid levels:"),
		strings.Contains(combined, "could not parse the json body"),
		strings.Contains(combined, "invalid json"),
		strings.Contains(combined, "invalid_json"),
		strings.Contains(combined, "missing required parameter"),
		strings.Contains(combined, "unknown parameter"),
		strings.Contains(combined, "unsupported parameter"),
		strings.Contains(combined, "invalid value"),
		strings.Contains(combined, "invalid type:"),
		strings.Contains(combined, "invalid_schema"),
		strings.Contains(combined, "json_validate_failed"),
		strings.Contains(combined, "string_above_max_length"),
		strings.Contains(combined, "array_above_max_length"):
		return true
	default:
		return false
	}
}

// isSuspiciousAccount400Error reports an HTTP 400 that is neither a recognised
// safety block nor an ordinary client parameter/schema/context error. Repeated
// hits across sessions or in a streak still pause the account as a fallback
// against future upstream risk-control error shapes.
func isSuspiciousAccount400Error(err error) bool {
	if err == nil || statusCodeFromError(err) != http.StatusBadRequest {
		return false
	}
	if isSessionSafetyBlockedError(err) || isContentPolicyViolation(err) || isUpstreamSafetyBlockError(err) {
		return false
	}
	return !isBenignClientInputError(err)
}

// accountSafetyCooldownActive reports whether auth is currently held back
// account-wide by a protective safety cooldown.
func accountSafetyCooldownActive(auth *Auth, now time.Time) bool {
	if auth == nil || !auth.Unavailable || !auth.NextRetryAfter.After(now) {
		return false
	}
	return CooldownReasonOf(auth.LastError, auth.Quota) == CooldownReasonSafetyBlock
}

func safetySessionKeyFromOptions(opts cliproxyexecutor.Options) string {
	raw := strings.TrimSpace(sessionStickyKey(opts))
	if raw == "" {
		return ""
	}
	return tenantIDFromMetadata(opts.Metadata) + "|" + raw
}

func newSessionSafetyBlockedError(remaining time.Duration, lastCode string) *Error {
	minutes := int(math.Ceil(remaining.Minutes()))
	if minutes < 1 {
		minutes = 1
	}
	reasonSuffix := ""
	if code := strings.TrimSpace(lastCode); code != "" && code != CooldownReasonSafetyBlock {
		reasonSuffix = fmt.Sprintf(" [%s]", code)
	}
	msg := fmt.Sprintf(
		"当前会话已连续触发上游安全拦截%s，为避免账号被封控已暂停该会话自动重试，请新建会话后重新提问（原会话约 %d 分钟后自动解除限制）。 / This session repeatedly triggered upstream safety blocks%s. Automatic retries for this session are paused to protect upstream accounts; please start a new session and try again (resets in ~%d min).",
		reasonSuffix, minutes, reasonSuffix, minutes,
	)
	return &Error{
		Code:       SessionSafetyBlockedCode,
		Message:    msg,
		Retryable:  false,
		HTTPStatus: http.StatusBadRequest,
	}
}

func protectiveSafetyCooldownError(orig *Error) *Error {
	status := http.StatusBadRequest
	origMsg := ""
	if orig != nil {
		if orig.HTTPStatus > 0 {
			status = orig.HTTPStatus
		}
		origMsg = strings.TrimSpace(orig.Message)
	}
	msg := "account paused after repeated safety blocks"
	if origMsg != "" {
		msg = msg + ": " + origMsg
	}
	return &Error{
		Code:       CooldownReasonSafetyBlock,
		Message:    msg,
		Retryable:  true,
		HTTPStatus: status,
	}
}

func (g *accountSafetyGuard) checkSessionLocked(sessionKey string, now time.Time) (map[string]struct{}, *Error) {
	if g == nil || sessionKey == "" || len(g.sessions) == 0 {
		return nil, nil
	}
	st, ok := g.sessions[sessionKey]
	if !ok || st == nil {
		return nil, nil
	}
	if !st.blockedUntil.IsZero() {
		if st.blockedUntil.After(now) {
			return nil, newSessionSafetyBlockedError(st.blockedUntil.Sub(now), st.lastCode)
		}
		delete(g.sessions, sessionKey)
		return nil, nil
	}
	if now.Sub(st.windowStart) > sessionSafetyWindow {
		delete(g.sessions, sessionKey)
		return nil, nil
	}
	if len(st.failedAuths) == 0 {
		return nil, nil
	}
	avoid := make(map[string]struct{}, len(st.failedAuths))
	for authID := range st.failedAuths {
		avoid[authID] = struct{}{}
	}
	return avoid, nil
}

// recordFailureLocked observes a failed request result and reports:
//   - freezeDuration > 0 when the account should enter an account-wide protective cooldown;
//   - releaseSticky == true when the caller should release the session's sticky binding.
func (g *accountSafetyGuard) recordFailureLocked(authID, sessionKey string, err *Error, now time.Time) (freezeDuration time.Duration, releaseSticky bool) {
	if g == nil || authID == "" || err == nil {
		return 0, false
	}
	if signal, ok := upstreamSafetyBlockSignal(err); ok {
		releaseSticky = true
		g.recordSessionSafetyFailureLocked(sessionKey, authID, signal, now)
		st := g.ensureAccountLocked(authID)
		st.safetyEvents = appendPrunedSafetyEvents(st.safetyEvents, now, accountSafetyWindow, sessionKey)
		distinct := distinctSafetySessions(st.safetyEvents)
		if distinct >= accountSafetyDistinctSessionThreshold || len(st.safetyEvents) >= accountSafetyTotalThreshold {
			freezeDuration = pickBackoffDuration(accountSafetyBackoffs, st.safetyBackoffLevel)
			if st.safetyBackoffLevel < len(accountSafetyBackoffs)-1 {
				st.safetyBackoffLevel++
			}
			// Clear the window after pausing so the next request after recovery
			// starts a fresh observation window while keeping the escalated tier
			// until a real success clears it.
			st.safetyEvents = nil
		}
		return freezeDuration, releaseSticky
	}

	if isSuspiciousAccount400Error(err) {
		st := g.ensureAccountLocked(authID)
		st.suspicious400Events = appendPrunedSafetyEvents(st.suspicious400Events, now, accountSafetyWindow, sessionKey)
		distinct := distinctSafetySessions(st.suspicious400Events)
		if distinct >= accountRepeated400DistinctSessionThreshold || len(st.suspicious400Events) >= accountRepeated400TotalThreshold {
			freezeDuration = pickBackoffDuration(accountRepeated400Backoffs, st.suspicious400BackoffLevel)
			if st.suspicious400BackoffLevel < len(accountRepeated400Backoffs)-1 {
				st.suspicious400BackoffLevel++
			}
			st.suspicious400Events = nil
			releaseSticky = true
		}
		return freezeDuration, releaseSticky
	}

	return 0, false
}

func (g *accountSafetyGuard) recordSessionSafetyFailureLocked(sessionKey, authID, code string, now time.Time) {
	if sessionKey == "" {
		return
	}
	if g.sessions == nil {
		g.sessions = make(map[string]*sessionSafetyState)
	}
	g.evictSessionsIfNeededLocked(sessionKey, now)
	st := g.sessions[sessionKey]
	if st == nil || now.Sub(st.windowStart) > sessionSafetyWindow || (!st.blockedUntil.IsZero() && !st.blockedUntil.After(now)) {
		st = &sessionSafetyState{
			windowStart: now,
			failedAuths: make(map[string]struct{}),
		}
		g.sessions[sessionKey] = st
	}
	st.lastAt = now
	st.failures++
	st.lastCode = code
	if authID != "" {
		if st.failedAuths == nil {
			st.failedAuths = make(map[string]struct{})
		}
		st.failedAuths[authID] = struct{}{}
	}
	if st.failures >= sessionSafetyBlockThreshold {
		st.blockedUntil = now.Add(sessionSafetyBlockDuration)
	}
}

func (g *accountSafetyGuard) evictSessionsIfNeededLocked(incoming string, now time.Time) {
	if _, exists := g.sessions[incoming]; exists || len(g.sessions) < sessionSafetyMaxEntries {
		return
	}
	oldestKey := ""
	oldestAt := time.Time{}
	for key, st := range g.sessions {
		if st == nil || (st.blockedUntil.IsZero() && now.Sub(st.windowStart) > sessionSafetyWindow) || (!st.blockedUntil.IsZero() && !st.blockedUntil.After(now)) {
			delete(g.sessions, key)
			continue
		}
		if oldestKey == "" || st.lastAt.Before(oldestAt) {
			oldestKey = key
			oldestAt = st.lastAt
		}
	}
	if len(g.sessions) >= sessionSafetyMaxEntries && oldestKey != "" {
		delete(g.sessions, oldestKey)
	}
}

func (g *accountSafetyGuard) ensureAccountLocked(authID string) *accountSafetyWindowState {
	if g.accounts == nil {
		g.accounts = make(map[string]*accountSafetyWindowState)
	}
	st := g.accounts[authID]
	if st == nil {
		st = &accountSafetyWindowState{}
		g.accounts[authID] = st
	}
	return st
}

func (g *accountSafetyGuard) recordSuccessLocked(authID, sessionKey string) {
	if g == nil {
		return
	}
	if authID != "" {
		delete(g.accounts, authID)
	}
	if sessionKey != "" {
		delete(g.sessions, sessionKey)
	}
}

func (g *accountSafetyGuard) resetAccountLocked(authID string) {
	if g == nil || authID == "" {
		return
	}
	delete(g.accounts, authID)
}

func appendPrunedSafetyEvents(events []safetyFailureEvent, now time.Time, window time.Duration, sessionKey string) []safetyFailureEvent {
	cutoff := now.Add(-window)
	kept := events[:0]
	for _, ev := range events {
		if !ev.at.Before(cutoff) {
			kept = append(kept, ev)
		}
	}
	return append(kept, safetyFailureEvent{at: now, sessionKey: sessionKey})
}

func distinctSafetySessions(events []safetyFailureEvent) int {
	if len(events) == 0 {
		return 0
	}
	seen := make(map[string]struct{}, len(events))
	for _, ev := range events {
		if ev.sessionKey != "" {
			seen[ev.sessionKey] = struct{}{}
		}
	}
	return len(seen)
}

func pickBackoffDuration(tiers []time.Duration, level int) time.Duration {
	if len(tiers) == 0 {
		return 5 * time.Minute
	}
	if level < 0 {
		level = 0
	}
	if level >= len(tiers) {
		level = len(tiers) - 1
	}
	return tiers[level]
}

// applyAccountSafetyCooldownLocked freezes the whole account and all of its
// known model states until now+duration so repeated safety blocks cannot keep
// hitting the credential.
func applyAccountSafetyCooldownLocked(auth *Auth, result Result, duration time.Duration, now time.Time, effects *resultStateEffects) {
	if auth == nil || duration <= 0 {
		return
	}
	next := now.Add(duration)
	protectErr := protectiveSafetyCooldownError(result.Error)
	auth.Unavailable = true
	auth.NextRetryAfter = next
	auth.Status = StatusError
	auth.StatusMessage = protectErr.Message
	auth.LastError = cloneError(protectErr)
	auth.UpdatedAt = now

	var failedState *ModelState
	if result.Model != "" {
		failedState = ensureModelState(auth, result.Model)
		failedState.Unavailable = true
		failedState.Status = StatusError
		failedState.NextRetryAfter = next
		failedState.LastError = cloneError(protectErr)
		failedState.StatusMessage = protectErr.Message
		failedState.UpdatedAt = now
		effects.shouldSuspendModel = true
	}
	holdCredentialModelsLocked(auth, failedState, protectErr, next, now)
	effects.suspendReason = CooldownReasonSafetyBlock
	effects.accountWideCooldown = true
}

// releaseAccountSafetyHoldOnSuccessLocked lifts any sibling model states that
// were paused together with the account by an earlier protective safety hold,
// without disturbing unrelated per-model cooldowns (such as 429 or 404).
func releaseAccountSafetyHoldOnSuccessLocked(auth *Auth, now time.Time) {
	if auth == nil {
		return
	}
	if auth.LastError != nil && CooldownReasonOf(auth.LastError, auth.Quota) == CooldownReasonSafetyBlock {
		auth.Unavailable = false
		auth.NextRetryAfter = time.Time{}
		auth.LastError = nil
		auth.StatusMessage = ""
		if auth.Status == StatusError {
			auth.Status = StatusActive
		}
	}
	for _, state := range auth.ModelStates {
		if state == nil || state.Status == StatusDisabled || state.LastError == nil {
			continue
		}
		if CooldownReasonOf(state.LastError, state.Quota) == CooldownReasonSafetyBlock {
			resetModelState(state, now)
		}
	}
}

func (m *Manager) checkSessionSafety(sessionKey string, now time.Time) (map[string]struct{}, *Error) {
	if m == nil || sessionKey == "" {
		return nil, nil
	}
	m.mu.Lock()
	avoid, blockErr := m.safetyGuard.checkSessionLocked(sessionKey, now)
	m.mu.Unlock()
	return avoid, blockErr
}
