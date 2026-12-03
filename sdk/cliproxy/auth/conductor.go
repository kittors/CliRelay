package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/egressbreaker"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
)

// ProviderExecutor defines the contract required by Manager to execute provider calls.
type ProviderExecutor interface {
	// Identifier returns the provider key handled by this executor.
	Identifier() string
	// Execute handles non-streaming execution and returns the provider response payload.
	Execute(ctx context.Context, auth *Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error)
	// ExecuteStream handles streaming execution and returns a StreamResult containing
	// upstream headers and a channel of provider chunks.
	ExecuteStream(ctx context.Context, auth *Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error)
	// Refresh attempts to refresh provider credentials and returns the updated auth state.
	Refresh(ctx context.Context, auth *Auth) (*Auth, error)
	// CountTokens returns the token count for the given request.
	CountTokens(ctx context.Context, auth *Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error)
	// HttpRequest injects provider credentials into the supplied HTTP request and executes it.
	// Callers must close the response body when non-nil.
	HttpRequest(ctx context.Context, auth *Auth, req *http.Request) (*http.Response, error)
}

// ExecutionSessionCloser allows executors to release per-session runtime resources.
type ExecutionSessionCloser interface {
	CloseExecutionSession(sessionID string)
}

const (
	// CloseAllExecutionSessionsID asks an executor to release all active execution sessions.
	// Executors that do not support this marker may ignore it.
	CloseAllExecutionSessionsID = "__all_execution_sessions__"
)

// RefreshEvaluator allows runtime state to override refresh decisions.
type RefreshEvaluator interface {
	ShouldRefresh(now time.Time, auth *Auth) bool
}

const (
	refreshCheckInterval  = 5 * time.Second
	refreshMaxConcurrency = 16
	refreshPendingBackoff = time.Minute
	refreshFailureBackoff = 5 * time.Minute
	// refreshWorkTimeout bounds a background refresh's exchange once it no
	// longer follows the refresh loop. It exceeds refreshguard.ExchangeTimeout
	// (2 minutes), which bounds the providers that rotate refresh tokens.
	refreshWorkTimeout = 3 * time.Minute
	// refreshStoreTimeout bounds storing a refresh result. It starts when the
	// exchange returns, so a slow exchange cannot leave the write no time.
	refreshStoreTimeout = 30 * time.Second
	quotaBackoffBase    = time.Second
	quotaBackoffMax     = 30 * time.Minute
)

// PermanentAuthError indicates a refresh failure that should be surfaced as
// unavailable instead of retried immediately. It is not proof that the user
// intentionally removed the credential.
type PermanentAuthError struct {
	Reason string
	Cause  error
}

func (e *PermanentAuthError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("permanent auth failure: %s: %v", e.Reason, e.Cause)
	}
	return fmt.Sprintf("permanent auth failure: %s", e.Reason)
}

func (e *PermanentAuthError) Unwrap() error { return e.Cause }

// IsPermanentAuthError reports whether err (or any error in its chain)
// is a PermanentAuthError.
func IsPermanentAuthError(err error) bool {
	var p *PermanentAuthError
	return errors.As(err, &p)
}

var quotaCooldownDisabled atomic.Bool

// SetQuotaCooldownDisabled toggles quota cooldown scheduling globally.
func SetQuotaCooldownDisabled(disable bool) {
	quotaCooldownDisabled.Store(disable)
}

func quotaCooldownDisabledForAuth(auth *Auth) bool {
	if auth != nil {
		if override, ok := auth.DisableCoolingOverride(); ok {
			return override
		}
	}
	return quotaCooldownDisabled.Load()
}

// Result captures execution outcome used to adjust auth state.
type Result struct {
	// AuthID references the auth that produced this result.
	AuthID string
	// Provider is copied for convenience when emitting hooks.
	Provider string
	// Model is the upstream model identifier used for the request.
	Model string
	// Success marks whether the execution succeeded.
	Success bool
	// RetryAfter carries a provider supplied retry hint (e.g. 429 retryDelay).
	RetryAfter *time.Duration
	// RetryAfterAdvisory marks RetryAfter as the manager's own reading of the
	// upstream response (headers, error fields, message text) rather than a value
	// the executor published after parsing the provider's documented format.
	//
	// The difference matters for disable-cooling: an operator who switched
	// cooling off for an account has asked for failures to be retried at once, and
	// a generic guess must not override that. A value an executor published
	// itself (Codex's resets_at, xAI's weekly window) states when an allowance
	// comes back and is honoured either way, as it always was.
	RetryAfterAdvisory bool
	// Headers carries upstream response headers used for provider-specific
	// runtime health decisions such as Anthropic rate-limit windows.
	Headers http.Header
	// SessionKey identifies the tenant-scoped client conversation for session
	// safety circuit breaking and distinct-session account protection windows.
	// Runtime-only; never persisted.
	SessionKey string
	// StickyKey is the exact SessionStickySelector key honoured or bound for
	// this attempt, used to release local and shared sticky affinity on safety
	// blocks without re-deriving routing scope.
	StickyKey string
	// Error describes the failure when Success is false.
	Error *Error
}

// Selector chooses an auth candidate for execution.
type Selector interface {
	Pick(ctx context.Context, provider, model string, opts cliproxyexecutor.Options, auths []*Auth) (*Auth, error)
}

// Hook captures lifecycle callbacks for observing auth changes.
type Hook interface {
	// OnAuthRegistered fires when a new auth is registered.
	OnAuthRegistered(ctx context.Context, auth *Auth)
	// OnAuthUpdated fires when an existing auth changes state.
	OnAuthUpdated(ctx context.Context, auth *Auth)
	// OnResult fires when execution result is recorded.
	OnResult(ctx context.Context, result Result)
}

// AuthLoadedHook and AuthDeletedHook are optional lifecycle extensions. Keeping
// them separate preserves compatibility with existing Hook implementations.
type AuthLoadedHook interface {
	OnAuthLoaded(ctx context.Context, auth *Auth)
}

type AuthDeletedHook interface {
	OnAuthDeleted(ctx context.Context, auth *Auth)
}

// NoopHook provides optional hook defaults.
type NoopHook struct{}

// OnAuthRegistered implements Hook.
func (NoopHook) OnAuthRegistered(context.Context, *Auth) {}

// OnAuthUpdated implements Hook.
func (NoopHook) OnAuthUpdated(context.Context, *Auth) {}

// OnResult implements Hook.
func (NoopHook) OnResult(context.Context, Result) {}

// Manager orchestrates auth lifecycle, selection, execution, and persistence.
type Manager struct {
	store                 Store
	executors             map[string]ProviderExecutor
	tenantExecutors       map[string]map[string]ProviderExecutor
	selector              Selector
	roundRobinSelector    *RoundRobinSelector
	fillFirstSelector     *FillFirstSelector
	leastLoadSelector     *LeastLoadSelector
	resetAwareSelector    *ResetAwareSelector
	sessionStickySelector *SessionStickySelector
	scheduler             *schedulerDeps
	hook                  Hook
	mu                    sync.RWMutex
	auths                 map[string]*Auth
	// providerOffsets tracks per-model provider rotation state for multi-provider routing.
	providerOffsets map[string]int

	// Retry controls request retry behavior.
	requestRetry     atomic.Int32
	maxRetryInterval atomic.Int64
	// busyWaiters counts requests waiting for a cooling account, capped by
	// maxBusyWaiters; see busy_wait.go.
	busyWaiters    atomic.Int32
	maxBusyWaiters atomic.Int32
	// busyWaitSpread picks where in the wake-up window a waiter resumes; nil
	// means uniformly at random. Tests replace it to make the spread exact.
	busyWaitSpread func(window time.Duration) time.Duration

	// accountConcurrencyWait is how long a request may queue for a saturated
	// account before failing, in nanoseconds. Zero disables queuing.
	accountConcurrencyWait atomic.Int64
	// accountConcurrencyQueueDepth caps queued requests per account. Zero means unlimited.
	accountConcurrencyQueueDepth atomic.Int32

	// oauthModelAlias stores tenant -> channel -> alias mappings used during OAuth execution.
	oauthModelAlias atomic.Value

	// apiKeyModelAlias caches resolved model alias mappings for API-key auths.
	// Keyed by auth.ID, value is alias(lower) -> upstream model (including suffix).
	apiKeyModelAlias atomic.Value

	// runtimeConfig stores the narrowed runtime config snapshot used for
	// request-time routing and alias resolution.
	runtimeConfig atomic.Value

	// sharedAuthGrants holds which system credentials other tenants may use;
	// see shared_grants.go.
	sharedAuthGrants atomic.Pointer[sharedAuthGrantIndex]

	// Optional HTTP RoundTripper provider injected by host.
	rtProvider RoundTripperProvider

	// egress is the breaker consulted before an executor is called; nil means
	// the process-wide one, which the upstream transports report to. See
	// conductor_egress.go.
	egress *egressbreaker.Breaker

	modelRegistry ModelRegistry

	requestModerator RequestModerator

	// upstreamRefusalObserver hears of the attempts an upstream refused for
	// their content; see upstream_content_refusal.go.
	upstreamRefusalObserver UpstreamRefusalObserver

	concurrencyLimiter *AccountConcurrencyLimiter

	// cooldownPublisher receives the cooldowns this process sets, for peers;
	// see conductor_cooldown_cluster.go.
	cooldownPublisher atomic.Pointer[cooldownPublisherRef]

	// quotaObservations coalesces the quota windows executors observe on live
	// answers before they reach the host's hook; see quota_observation.go.
	quotaObservations quotaObservationBook

	// safetyGuard tracks repeated upstream safety blocks and suspicious 400s per
	// account and per client session; protected by m.mu.
	safetyGuard accountSafetyGuard

	// Auto refresh state
	refreshCancel    context.CancelFunc
	refreshSemaphore chan struct{}
	quotaProbeAfter  map[string]time.Time
	// refreshInflight counts the refreshes the auto-refresh loop started;
	// WaitForRefreshes waits for them at shutdown.
	refreshInflight sync.WaitGroup

	// refreshCoordinator holds a refreshCoordinatorHolder; see SetRefreshCoordinator.
	refreshCoordinator atomic.Value
}

// NewManager constructs a manager with optional custom selector and hook.
func NewManager(store Store, selector Selector, hook Hook) *Manager {
	if selector == nil {
		selector = &RoundRobinSelector{}
	}
	if hook == nil {
		hook = NoopHook{}
	}
	limiter := NewAccountConcurrencyLimiter()
	deps := &schedulerDeps{tracker: newSelectionPressureTracker(), limiter: limiter}

	roundRobinSelector, _ := selector.(*RoundRobinSelector)
	if roundRobinSelector == nil {
		roundRobinSelector = &RoundRobinSelector{}
	}
	roundRobinSelector.deps = deps
	fillFirstSelector, _ := selector.(*FillFirstSelector)
	if fillFirstSelector == nil {
		fillFirstSelector = &FillFirstSelector{}
	}
	fillFirstSelector.deps = deps
	leastLoadSelector := &LeastLoadSelector{deps: deps}
	resetAwareSelector := &ResetAwareSelector{deps: deps}
	sessionStickySelector, _ := selector.(*SessionStickySelector)
	if sessionStickySelector == nil {
		sessionStickySelector = NewSessionStickySelector(roundRobinSelector)
	}
	sessionStickySelector.deps = deps

	manager := &Manager{
		store:                 store,
		executors:             make(map[string]ProviderExecutor),
		tenantExecutors:       make(map[string]map[string]ProviderExecutor),
		selector:              selector,
		roundRobinSelector:    roundRobinSelector,
		fillFirstSelector:     fillFirstSelector,
		leastLoadSelector:     leastLoadSelector,
		resetAwareSelector:    resetAwareSelector,
		sessionStickySelector: sessionStickySelector,
		scheduler:             deps,
		hook:                  hook,
		auths:                 make(map[string]*Auth),
		providerOffsets:       make(map[string]int),
		concurrencyLimiter:    limiter,
		refreshSemaphore:      make(chan struct{}, refreshMaxConcurrency),
		quotaProbeAfter:       make(map[string]time.Time),
	}
	// Hosts that never call SetAccountConcurrencyConfig still get queuing rather
	// than hard failures on a busy account.
	manager.accountConcurrencyWait.Store(DefaultAccountConcurrencyWait.Nanoseconds())
	// Sticky delegates new conversations to whichever distribution the group
	// configures, so it needs to reach the manager's singleton selectors.
	sessionStickySelector.distribution = func(name string) Selector {
		return manager.distributionSelectorLocked(name)
	}
	// atomic.Value requires non-nil initial value.
	manager.runtimeConfig.Store(runtimeConfigSnapshotSet{defaultTenantID: newRuntimeConfigSnapshot(nil)})
	manager.apiKeyModelAlias.Store(apiKeyModelAliasTable(nil))
	AttachDefaultModelRegistry(manager)
	manager.adoptStoreRefreshCoordinator(store)
	return manager
}

// SetHook replaces lifecycle callbacks. It is intended for host wiring before
// Load/Register traffic starts.
func (m *Manager) SetHook(hook Hook) {
	if m == nil {
		return
	}
	if hook == nil {
		hook = NoopHook{}
	}
	m.mu.Lock()
	m.hook = hook
	m.mu.Unlock()
}

func (m *Manager) SetModelRegistry(registry ModelRegistry) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.modelRegistry = registry
	m.mu.Unlock()
}

// ConcurrencyLimiter returns the manager's AccountConcurrencyLimiter instance.
func (m *Manager) ConcurrencyLimiter() *AccountConcurrencyLimiter {
	if m == nil {
		return nil
	}
	return m.concurrencyLimiter
}

func (m *Manager) acquireAccountSlot(auth *Auth) (func(), error) {
	if m == nil || m.concurrencyLimiter == nil || auth == nil {
		return func() {}, nil
	}
	return m.concurrencyLimiter.AcquireSlot(auth)
}

// waitAccountSlot queues for a slot on any of the given auths. It is the fallback
// used once every candidate is saturated, so a burst does not fail requests that
// a short wait could serve.
func (m *Manager) waitAccountSlot(ctx context.Context, auths []*Auth) (func(), string, error) {
	if m == nil || m.concurrencyLimiter == nil || len(auths) == 0 {
		return nil, "", ErrAccountConcurrencyExceeded
	}
	timeout := time.Duration(m.accountConcurrencyWait.Load())
	maxQueueDepth := int(m.accountConcurrencyQueueDepth.Load())
	return m.concurrencyLimiter.AcquireSlotWait(ctx, auths, timeout, maxQueueDepth)
}
