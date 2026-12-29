package auth

import (
	"context"
	"errors"
	"net/http"
	"time"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/routetrace"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v6/sdk/translator"
)

// errNoSaturatedCandidate marks "there was nothing to queue on", which is an
// internal control signal rather than the reason a request failed.
var errNoSaturatedCandidate = errors.New("no saturated candidate to wait for")

type executionService struct {
	manager *Manager
}

type mixedExecutionScope struct {
	providers       []string
	routeModel      string
	opts            cliproxyexecutor.Options
	singlePickRoute bool
	tried           map[string]struct{}
	// failed lists, in order, the accounts a streaming attempt of this pass
	// failed on before its first byte. tried also holds accounts that were only
	// picked (queued behind their concurrency limit) or excluded up front; those
	// did not fail this pass, so they must not be reported as failures.
	failed []string
	// saturated collects candidates skipped because their account was already at
	// its concurrency limit. Once no idle candidate is left they become the queue
	// this request waits on.
	saturated []*mixedExecutionCandidate
	// lastErr keeps the most recent failover reason so an exhausted candidate list
	// reports why every candidate was rejected instead of a generic "no auth".
	lastErr error
	// sticky records what session stickiness decided for this request, so a
	// bound account found at its concurrency limit is queued on rather than
	// failed over (selector_session_sticky_saturation.go).
	sticky stickyPickNote
	// sessionKey is the tenant-scoped client conversation identity used for
	// session safety circuit breaking and account safety protection windows.
	sessionKey string
	// avoidAuths lists credentials this session already hit an upstream safety
	// block on recently; selection avoids them when other healthy accounts exist
	// and falls back once in single-account pools.
	avoidAuths      map[string]struct{}
	avoidedFallback bool
}

type mixedExecutionCandidate struct {
	auth     *Auth
	executor ProviderExecutor
	provider string
	// group is the route group the credential was picked in.
	group     string
	stickyKey string
	execCtx   context.Context
	execReq   cliproxyexecutor.Request
}

func newExecutionService(manager *Manager) executionService {
	return executionService{manager: manager}
}

func (s executionService) execute(ctx context.Context, providers []string, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return runExecutionWithRetry(s.manager, ctx, providers, req, opts, true, s.executeMixedOnce)
}

// executeCount never busy-waits: a token count is a quick side query, and a
// client asking for one would rather hear the pool is busy than wait for it.
func (s executionService) executeCount(ctx context.Context, providers []string, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return runExecutionWithRetry(s.manager, ctx, providers, req, opts, false, s.executeCountMixedOnce)
}

func (s executionService) executeStream(ctx context.Context, providers []string, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	return runExecutionWithRetry(s.manager, ctx, providers, req, opts, true, s.executeStreamMixedOnce)
}

func runExecutionWithRetry[T any](
	manager *Manager,
	ctx context.Context,
	providers []string,
	req cliproxyexecutor.Request,
	opts cliproxyexecutor.Options,
	busyWait bool,
	executeOnce func(context.Context, []string, cliproxyexecutor.Request, cliproxyexecutor.Options) (T, error),
) (T, error) {
	var zero T
	if opts.Metadata == nil {
		opts.Metadata = make(map[string]any)
	}

	normalized := manager.normalizeProviders(providers)
	if len(normalized) == 0 {
		return zero, &Error{Code: "provider_not_found", Message: "no provider supplied"}
	}

	_, maxWait := manager.retrySettings()
	budget := retryWaitBudgetFor(ctx)
	trace := routetrace.FromContext(ctx)
	trace.SetRequest(req.Model, opts.Stream, isSinglePickRouteRequest(opts.Metadata))
	// A failed attempt waits for the decision after it (see routetrace); the
	// last one has none but returning, unless the caller still has one to take
	// (a virtual model turning to its next member). Such a caller has
	// somewhere else to go, so it hears of the failure at once instead of
	// busy-waiting for this pool to recover.
	callerDecides := routetrace.CallerDecides(ctx)
	if !callerDecides {
		defer trace.SettlePending()
	}
	busyWait = busyWait && !callerDecides

	var lastErr error
	for attempt := 0; ; attempt++ {
		resp, errExec := executeOnce(ctx, normalized, req, opts)
		if errExec == nil {
			return resp, nil
		}
		lastErr = errExec
		plan, shouldRetry := manager.nextRetryPlan(ctx, errExec, attempt, normalized, req.Model, maxWait, opts, budget, busyWait)
		if !shouldRetry {
			break
		}
		wait := trace.BeginWait(plan.kind, plan.wait)
		errWait := plan.run(ctx)
		wait.End(errWait)
		if errWait != nil {
			return zero, errWait
		}
	}
	if lastErr != nil {
		return zero, lastErr
	}
	return zero, &Error{Code: "auth_not_found", Message: "no auth available"}
}

func (s executionService) executeMixedOnce(ctx context.Context, providers []string, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	scope, err := s.newMixedScope(providers, req, opts)
	if err != nil {
		return cliproxyexecutor.Response{}, err
	}

	for {
		candidate, releaseSlot, errReady := s.nextReadyCandidate(ctx, &scope, req)
		if errReady != nil {
			return cliproxyexecutor.Response{}, errReady
		}

		attempt := beginTracedAttempt(ctx, candidate, scope.routeModel)
		// An account whose proxy is known to be out fails here, before the
		// executor does any work for it; see conductor_egress.go.
		var resp cliproxyexecutor.Response
		errExec := s.egressRefusal(candidate)
		if errExec == nil {
			resp, errExec = candidate.executor.Execute(candidate.execCtx, candidate.auth, candidate.execReq, scope.opts)
		}
		releaseSlot()
		result := Result{
			AuthID:     candidate.auth.ID,
			Provider:   candidate.provider,
			Model:      scope.routeModel,
			Success:    errExec == nil,
			SessionKey: scope.sessionKey,
			StickyKey:  candidate.stickyKey,
		}
		if errExec != nil {
			if errCtx := candidate.execCtx.Err(); errCtx != nil {
				attempt.Finish(canceledOutcome(errCtx))
				return cliproxyexecutor.Response{}, errCtx
			}
			result.Error = errorFromExecution(errExec)
			result.Headers = headersFromError(errExec)
			if ra := retryAfterFromError(errExec); ra != nil {
				result.RetryAfter = ra
			}
			s.manager.MarkResult(candidate.execCtx, result)
			s.manager.finishTracedAttempt(attempt, candidate.auth.ID, scope.routeModel, errExec, false)
			if isRequestFault(errExec) || scope.singlePickRoute {
				return cliproxyexecutor.Response{}, errExec
			}
			scope.lastErr = errExec
			continue
		}

		result.Headers = resp.Headers.Clone()
		s.manager.MarkResult(candidate.execCtx, result)
		attempt.Finish(routetrace.Outcome{Outcome: routetrace.OutcomeSuccess})
		return resp, nil
	}
}

func (s executionService) executeCountMixedOnce(ctx context.Context, providers []string, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	scope, err := s.newMixedScope(providers, req, opts)
	if err != nil {
		return cliproxyexecutor.Response{}, err
	}

	for {
		candidate, releaseSlot, errReady := s.nextReadyCandidate(ctx, &scope, req)
		if errReady != nil {
			return cliproxyexecutor.Response{}, errReady
		}

		attempt := beginTracedAttempt(ctx, candidate, scope.routeModel)
		var resp cliproxyexecutor.Response
		errExec := s.egressRefusal(candidate)
		if errExec == nil {
			resp, errExec = candidate.executor.CountTokens(candidate.execCtx, candidate.auth, candidate.execReq, scope.opts)
		}
		releaseSlot()
		if errExec != nil {
			if errCtx := candidate.execCtx.Err(); errCtx != nil {
				attempt.Finish(canceledOutcome(errCtx))
				return cliproxyexecutor.Response{}, errCtx
			}
			// A token count leaves the account's state alone (no MarkResult),
			// so its failure is described from the error alone.
			attempt.Finish(tracedFailure(errExec))
			if isRequestFault(errExec) || scope.singlePickRoute {
				return cliproxyexecutor.Response{}, errExec
			}
			scope.lastErr = errExec
			continue
		}

		attempt.Finish(routetrace.Outcome{Outcome: routetrace.OutcomeSuccess})
		return resp, nil
	}
}

func (s executionService) executeStreamMixedOnce(ctx context.Context, providers []string, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	scope, err := s.newMixedScope(providers, req, opts)
	if err != nil {
		return nil, err
	}

	for {
		candidate, releaseSlot, errReady := s.nextReadyCandidate(ctx, &scope, req)
		if errReady != nil {
			return nil, errReady
		}

		attempt := beginTracedAttempt(ctx, candidate, scope.routeModel)
		streamResult, errStream := s.executeStreamAttempt(candidate, &scope)
		if errStream != nil {
			releaseSlot()
			if errCtx := candidate.execCtx.Err(); errCtx != nil {
				attempt.Finish(canceledOutcome(errCtx))
				return nil, errCtx
			}
			rerr := errorFromExecution(errStream)
			result := Result{
				AuthID:     candidate.auth.ID,
				Provider:   candidate.provider,
				Model:      scope.routeModel,
				Success:    false,
				Error:      rerr,
				RetryAfter: retryAfterFromError(errStream),
				Headers:    headersFromError(errStream),
				SessionKey: scope.sessionKey,
				StickyKey:  candidate.stickyKey,
			}
			s.manager.MarkResult(candidate.execCtx, result)
			s.manager.finishTracedAttempt(attempt, candidate.auth.ID, scope.routeModel, errStream, true)
			if isRequestFault(errStream) || scope.singlePickRoute {
				return nil, errStream
			}
			scope.failed = append(scope.failed, candidate.auth.ID)
			scope.lastErr = errStream
			continue
		}

		attempt.Streaming()
		wrapped := s.wrapStreamResult(candidate.execCtx, candidate.auth, candidate.provider, scope.routeModel, scope.sessionKey, candidate.stickyKey, scope.opts.SourceFormat, streamResult, releaseSlot, attempt)
		wrapped.AuthID = candidate.auth.ID
		wrapped.FailedAuthIDs = scope.failed
		return wrapped, nil
	}
}

func (s executionService) newMixedScope(providers []string, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (mixedExecutionScope, error) {
	if len(providers) == 0 {
		return mixedExecutionScope{}, &Error{Code: "provider_not_found", Message: "no provider supplied"}
	}

	routeModel := req.Model
	opts = ensureRequestedModelMetadata(opts, routeModel)
	rememberBodySessionKey(opts)

	sessionKey := safetySessionKeyFromOptions(opts)
	avoidAuths, blockErr := s.manager.checkSessionSafety(sessionKey, time.Now())
	if blockErr != nil {
		return mixedExecutionScope{}, blockErr
	}

	scope := mixedExecutionScope{
		providers:       providers,
		routeModel:      routeModel,
		opts:            opts,
		singlePickRoute: isSinglePickRouteRequest(opts.Metadata),
		tried:           make(map[string]struct{}),
		sessionKey:      sessionKey,
		avoidAuths:      avoidAuths,
	}
	for authID := range avoidAuths {
		scope.tried[authID] = struct{}{}
	}
	applyRetryExclusions(&scope)
	return scope, nil
}

// nextReadyCandidate returns the next candidate that already owns a concurrency
// slot, along with the release function the caller must invoke.
//
// Idle accounts are taken immediately so a healthy pool keeps its low latency.
// A request queues when every candidate is saturated, which is what makes a
// per-account limit a throttle instead of an error: a single-pick route (pinned
// auth) has nowhere to fail over to, so failing fast there would reject requests
// the account could serve moments later. It also queues when the saturated
// account is the one its session is bound to: the conversation's prompt cache
// lives there, and a wait of seconds costs less than a full-price turn
// elsewhere. Only once that wait runs out does the request alone move.
func (s executionService) nextReadyCandidate(ctx context.Context, scope *mixedExecutionScope, req cliproxyexecutor.Request) (*mixedExecutionCandidate, func(), error) {
	for {
		candidate, errPick := s.nextMixedCandidate(ctx, scope, req)
		if errPick != nil {
			queued, releaseSlot, errWait := s.waitForSaturatedSlot(ctx, scope)
			if errWait == nil {
				return queued, releaseSlot, nil
			}
			if !errors.Is(errWait, errNoSaturatedCandidate) {
				scope.lastErr = errWait
			}
			errExhausted := resolveMixedPickError(scope.lastErr, errPick)
			s.traceExhausted(ctx, scope, errExhausted)
			return nil, nil, errExhausted
		}
		if errModeration := s.manager.moderateRequest(candidate.execCtx, candidate.auth, scope.opts); errModeration != nil {
			return nil, nil, errModeration
		}

		releaseSlot, errSlot := s.manager.acquireAccountSlot(candidate.auth)
		if errSlot == nil {
			return candidate, releaseSlot, nil
		}
		if isRequestInvalidError(errSlot) {
			return nil, nil, errSlot
		}
		traceSkip(ctx, candidate)
		if scope.sticky.holds(candidate.auth.ID) {
			queuedRelease, errWait := s.waitForBoundSlot(ctx, candidate)
			if errWait == nil {
				return candidate, queuedRelease, nil
			}
			if ctx.Err() != nil {
				return nil, nil, errWait
			}
			// Not in time: this request alone goes elsewhere and the binding
			// stays. The account has had its wait, so it does not join the queue
			// of saturated candidates either.
			scope.sticky.overflow = true
			scope.lastErr = errWait
			continue
		}
		scope.saturated = append(scope.saturated, candidate)
		scope.lastErr = errSlot
	}
}

// waitForBoundSlot queues on the account the request's session is bound to, for
// as long as a request may wait on any saturated account.
func (s executionService) waitForBoundSlot(ctx context.Context, candidate *mixedExecutionCandidate) (func(), error) {
	queue := routetrace.FromContext(ctx).BeginQueue(1)
	releaseSlot, _, err := s.manager.waitAccountSlot(ctx, []*Auth{candidate.auth})
	if err != nil {
		queue.End(err)
		return nil, err
	}
	queue.Granted(tracedAttemptInfo(candidate))
	queue.End(nil)
	return releaseSlot, nil
}

// waitForSaturatedSlot queues on every candidate that was skipped for being at its
// concurrency limit and resumes with whichever frees a slot first.
func (s executionService) waitForSaturatedSlot(ctx context.Context, scope *mixedExecutionScope) (*mixedExecutionCandidate, func(), error) {
	if len(scope.saturated) == 0 {
		return nil, nil, errNoSaturatedCandidate
	}
	auths := make([]*Auth, 0, len(scope.saturated))
	for _, candidate := range scope.saturated {
		auths = append(auths, candidate.auth)
	}
	queue := routetrace.FromContext(ctx).BeginQueue(len(auths))
	releaseSlot, authID, err := s.manager.waitAccountSlot(ctx, auths)
	if err != nil {
		queue.End(err)
		return nil, nil, err
	}
	for i, candidate := range scope.saturated {
		if candidate.auth.ID != authID {
			continue
		}
		queue.Granted(tracedAttemptInfo(candidate))
		queue.End(nil)
		// Consume the entry: an account that has had its turn must not be queued
		// for again, otherwise a candidate whose request keeps failing would loop
		// through the queue instead of failing over or giving up.
		scope.saturated = append(scope.saturated[:i], scope.saturated[i+1:]...)
		return candidate, releaseSlot, nil
	}
	// Unreachable in practice; release rather than leak the slot we were granted.
	releaseSlot()
	queue.End(errNoSaturatedCandidate)
	return nil, nil, errNoSaturatedCandidate
}

func (s executionService) nextMixedCandidate(ctx context.Context, scope *mixedExecutionScope, req cliproxyexecutor.Request) (*mixedExecutionCandidate, error) {
	scope.sticky.record("")
	auth, executor, provider, routeGroup, errPick := newSelectorService(s.manager).pickMixed(withStickyPickNote(ctx, &scope.sticky), scope.providers, scope.routeModel, scope.opts, scope.tried)
	if errPick != nil && len(scope.avoidAuths) > 0 && !scope.avoidedFallback {
		// In a single-account pool (or when all other accounts are unavailable),
		// relax the soft avoidance once so the session can either recover or hit
		// its circuit-breaker threshold; accounts already in protective cooldown
		// remain blocked by getAvailableAuths.
		scope.avoidedFallback = true
		for authID := range scope.avoidAuths {
			delete(scope.tried, authID)
		}
		scope.sticky.record("")
		auth, executor, provider, routeGroup, errPick = newSelectorService(s.manager).pickMixed(withStickyPickNote(ctx, &scope.sticky), scope.providers, scope.routeModel, scope.opts, scope.tried)
	}
	if errPick != nil {
		return nil, errPick
	}

	entry := logEntryWithRequestID(ctx)
	debugLogAuthSelection(entry, auth, provider, req.Model)
	publishSelectedAuthMetadata(scope.opts.Metadata, auth.ID)
	scope.tried[auth.ID] = struct{}{}

	return &mixedExecutionCandidate{
		auth:      auth,
		executor:  executor,
		provider:  provider,
		group:     routeGroup,
		stickyKey: scope.sticky.key,
		execCtx:   s.executionContext(ctx, auth, scope.routeModel),
		execReq:   s.rewriteRequestForAuth(req, scope.routeModel, auth),
	}, nil
}

func (s executionService) executionContext(ctx context.Context, auth *Auth, routeModel string) context.Context {
	if rt := s.manager.roundTripperFor(auth); rt != nil {
		ctx = context.WithValue(ctx, roundTripperContextKey{}, rt)
		ctx = cliproxyexecutor.WithRoundTripper(ctx, rt)
	}
	ctx = cliproxyexecutor.WithQuotaObserver(ctx, s.manager.quotaObserverFor(auth.ID, routeModel))
	return ctx
}

func (s executionService) rewriteRequestForAuth(req cliproxyexecutor.Request, routeModel string, auth *Auth) cliproxyexecutor.Request {
	execReq := req
	execReq.Model = rewriteModelForAuth(routeModel, auth)
	execReq.Model = s.manager.applyOAuthModelAlias(auth, execReq.Model)
	execReq.Model = s.manager.applyAPIKeyModelAlias(auth, execReq.Model)
	return execReq
}

func (s executionService) wrapStreamResult(
	execCtx context.Context,
	auth *Auth,
	provider string,
	routeModel string,
	sessionKey string,
	stickyKey string,
	sourceFormat sdktranslator.Format,
	streamResult *cliproxyexecutor.StreamResult,
	releaseSlot func(),
	attempt *routetrace.Attempt,
) *cliproxyexecutor.StreamResult {
	out := make(chan cliproxyexecutor.StreamChunk)
	streamHeaders := streamResult.Headers.Clone()
	go func(streamCtx context.Context, streamAuth *Auth, streamProvider string, streamChunks <-chan cliproxyexecutor.StreamChunk, headers http.Header) {
		defer close(out)
		if releaseSlot != nil {
			defer releaseSlot()
		}
		var failed bool
		// delivered is whether data reached the handler, which is what lets a
		// handler still move a failed stream to another account.
		delivered := false
		forward := true
		completionTracker := newResponsesStreamCompletionTracker(sourceFormat)
		for chunk := range streamChunks {
			if chunk.Err == nil && !delivered && hasFirstToken(chunk.Payload) {
				delivered = true
				attempt.FirstToken()
			}
			if chunk.Err == nil && completionTracker != nil && len(chunk.Payload) > 0 {
				completionTracker.Observe(chunk.Payload)
			}
			if chunk.Err != nil && !failed {
				failed = true
				if isClientCanceledStream(streamCtx, chunk.Err) {
					// A client disconnecting mid-stream is not an account
					// failure and must not overwrite or clear an existing
					// cooldown (for example, a 401/429 recorded while this
					// long-lived stream was still running).
					attempt.Finish(canceledOutcome(context.Canceled))
				} else {
					rerr := errorFromExecution(chunk.Err)
					chunkHeaders := headersFromError(chunk.Err)
					if len(chunkHeaders) == 0 {
						chunkHeaders = headers.Clone()
					}
					s.manager.MarkResult(streamCtx, Result{
						AuthID:     streamAuth.ID,
						Provider:   streamProvider,
						Model:      routeModel,
						Success:    false,
						Error:      rerr,
						RetryAfter: retryAfterFromError(chunk.Err),
						Headers:    chunkHeaders,
						SessionKey: sessionKey,
						StickyKey:  stickyKey,
					})
					s.manager.finishTracedAttempt(attempt, streamAuth.ID, routeModel, chunk.Err, !delivered)
				}
			}
			if !forward {
				continue
			}
			if streamCtx == nil {
				out <- chunk
				continue
			}
			select {
			case <-streamCtx.Done():
				forward = false
			case out <- chunk:
			}
		}
		if !failed && isClientCanceledStream(streamCtx, nil) {
			failed = true
			attempt.Finish(canceledOutcome(context.Canceled))
		}
		if !failed && completionTracker != nil {
			if err := completionTracker.ErrIfIncomplete(); err != nil {
				failed = true
				rerr := errorFromExecution(err)
				s.manager.MarkResult(streamCtx, Result{
					AuthID:     streamAuth.ID,
					Provider:   streamProvider,
					Model:      routeModel,
					Success:    false,
					Error:      rerr,
					RetryAfter: retryAfterFromError(err),
					Headers:    headers.Clone(),
					SessionKey: sessionKey,
					StickyKey:  stickyKey,
				})
				s.manager.finishTracedAttempt(attempt, streamAuth.ID, routeModel, err, !delivered)
				if forward {
					chunk := cliproxyexecutor.StreamChunk{Err: err}
					if streamCtx == nil {
						out <- chunk
					} else {
						select {
						case <-streamCtx.Done():
						case out <- chunk:
						}
					}
				}
			}
		}
		if !failed {
			s.manager.MarkResult(streamCtx, Result{
				AuthID:     streamAuth.ID,
				Provider:   streamProvider,
				Model:      routeModel,
				Success:    true,
				Headers:    headers.Clone(),
				SessionKey: sessionKey,
				StickyKey:  stickyKey,
			})
			attempt.Finish(routetrace.Outcome{Outcome: routetrace.OutcomeSuccess})
		}
		// The stream is over. One that failed before anything reached the
		// handler may still be moved to another account by the handler's
		// bootstrap retry, so it waits for that decision as a failed attempt
		// waits for the scheduler's; the request's end settles it at the
		// latest. Any other stream is settled now.
		if !failed || delivered {
			attempt.Settle()
		}
	}(execCtx, auth.Clone(), provider, streamResult.Chunks, streamHeaders)
	return &cliproxyexecutor.StreamResult{
		Headers: streamHeaders.Clone(),
		Chunks:  out,
	}
}

// isClientCanceledStream reports whether a stream ended because the client
// canceled its request context rather than an upstream error or timeout
// (first-token watchdogs cancel with context.DeadlineExceeded, not Canceled).
func isClientCanceledStream(streamCtx context.Context, err error) bool {
	if streamCtx != nil && errors.Is(streamCtx.Err(), context.Canceled) {
		return err == nil || errors.Is(err, context.Canceled)
	}
	return errors.Is(err, context.Canceled)
}

func resolveMixedPickError(lastErr error, errPick error) error {
	if lastErr != nil {
		return lastErr
	}
	return errPick
}
