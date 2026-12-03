package cliproxy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/egressbreaker"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/usage"
	log "github.com/sirupsen/logrus"
)

// Run starts the service and blocks until the context is cancelled or the server stops.
// It owns the startup sequence for the HTTP server, watcher, refresh worker, and
// OpenRouter sync loop, then waits for cancellation or server termination.
// coreAuthAutoRefreshInterval is how often the background loop scans in-memory
// auth metadata for expiring tokens or refresh_pending 401 states. The scan is
// purely in-memory (actual exchanges are gated by refreshPendingBackoff and
// cluster refresh leases), and must stay well below the shortest provider
// RefreshLead (5m) and OAuth 401 refresh cooldown (30s). A 15m interval left a
// 10m blind spot whenever a restart or transient lease timeout missed a 5m lead
// window, causing tokens to expire and fail live requests with 401.
const coreAuthAutoRefreshInterval = 15 * time.Second

func (s *Service) Run(ctx context.Context) error {
	if s == nil {
		return fmt.Errorf("cliproxy: service is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	usage.StartDefault(ctx)

	// The egress breaker refuses requests through a proxy it has found broken.
	// Should it ever misjudge one, an operator can turn it off for this node
	// from the environment file, without waiting for a new build.
	if !egressbreaker.EnabledByEnv(os.Getenv(egressbreaker.EnvSwitch)) {
		egressbreaker.Default().SetEnabled(false)
		log.Warnf("cliproxy: the egress breaker is off (%s): requests keep going out through proxies known to be failing", egressbreaker.EnvSwitch)
	}

	// Read here so a malformed CLIRELAY_SHUTDOWN_GRACE is reported at startup.
	grace := shutdownGracePeriod()
	defer func() {
		// The window has to open when shutdown does. It used to be created
		// above, at startup, so in any process up longer than the window
		// (every slot by the time a deploy stops it) SIGTERM handed Shutdown
		// a deadline that had already passed; Shutdown honours its caller's
		// deadline, so the server gave up on every in-flight request within
		// milliseconds of starting to drain.
		shutdownCtx, shutdownCancel := context.WithTimeout(context.WithoutCancel(ctx), grace)
		defer shutdownCancel()
		if err := s.Shutdown(shutdownCtx); err != nil {
			log.Errorf("service shutdown returned error: %v", err)
		}
	}()

	if err := s.loadInitialState(ctx); err != nil {
		return err
	}

	s.configureServer(ctx)

	if s.hooks.OnBeforeStart != nil {
		s.hooks.OnBeforeStart(s.cfg)
	}

	s.startServerLoop()
	s.applyPprofConfig(s.cfg)

	if s.hooks.OnAfterStart != nil {
		s.hooks.OnAfterStart(s)
	}

	if err := s.startWatcher(ctx); err != nil {
		return err
	}

	if s.coreManager != nil {
		interval := coreAuthAutoRefreshInterval
		s.coreManager.StartAutoRefresh(context.WithoutCancel(ctx), interval)
		log.Infof("core auth auto-refresh started (interval=%s)", interval)
	}
	s.startOpenRouterModelSync(ctx)

	select {
	case <-ctx.Done():
		log.Debug("service context cancelled, shutting down...")
		return ctx.Err()
	case err := <-s.serverErr:
		return err
	}
}

func (s *Service) loadInitialState(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if err := s.ensureAuthDir(); err != nil {
		return err
	}

	s.applyDBBackedRuntimeSettings(s.cfg)
	s.applyRetryConfig(s.cfg)
	if s.coreManager != nil {
		s.coreManager.SetConfig(s.cfg)
		s.coreManager.SetOAuthModelAlias(s.cfg.OAuthModelAlias)
		if errLoad := s.coreManager.Load(ctx); errLoad != nil {
			log.Warnf("failed to load auth store: %v", errLoad)
		}
		s.syncConfigDerivedAuths(s.cfg)
		// The pass below registers every credential from lists already at hand —
		// the compiled-in catalogs and the lists the previous process saved — and
		// never waits on an upstream, so the listener comes up whether or not the
		// upstreams answer. Fetching starts first so the first live answers overlap
		// the pass; each re-registers its credentials once it arrives.
		s.loadModelLists()
		s.loadProviderDiscovery()
		s.startProviderDiscovery(ctx)
		s.startLiveModelLists(ctx)
		started := time.Now()
		registered := 0
		for _, auth := range s.coreManager.List() {
			if auth == nil || auth.ID == "" {
				continue
			}
			s.ensureExecutorsForAuth(auth)
			s.registerModelsForAuth(ctx, auth)
			registered++
		}
		s.markProviderDiscoveryRegistrationReady()
		log.Infof("model registration: registered %d credentials in %s; upstream model lists refresh in the background", registered, time.Since(started).Round(time.Millisecond))
	}

	if _, err := s.tokenProvider.Load(ctx, s.cfg); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	if _, err := s.apiKeyProvider.Load(ctx, s.cfg); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

func (s *Service) startServerLoop() {
	if s == nil || s.server == nil {
		return
	}
	s.serverErr = launchServiceServerLoop(s.server)

	time.Sleep(100 * time.Millisecond)
	fmt.Printf("API server started successfully on: %s:%d\n", s.cfg.Host, s.cfg.Port)
}

// Shutdown gracefully stops background workers and the HTTP server.
// It is idempotent and drains every service-owned background worker before the
// process returns control to the caller.
func (s *Service) Shutdown(ctx context.Context) error {
	if s == nil {
		return nil
	}
	var shutdownErr error
	s.shutdownOnce.Do(func() {
		if ctx == nil {
			ctx = context.Background()
		}

		if s.watcherCancel != nil {
			s.watcherCancel()
		}
		if s.coreManager != nil {
			s.coreManager.StopAutoRefresh()
		}
		s.stopProviderDiscovery()
		s.stopLiveModelLists()
		if s.watcher != nil {
			if err := s.watcher.Stop(); err != nil {
				log.Errorf("failed to stop file watcher: %v", err)
				shutdownErr = err
			}
		}
		if s.wsGateway != nil {
			if err := s.wsGateway.Stop(ctx); err != nil {
				log.Errorf("failed to stop websocket gateway: %v", err)
				if shutdownErr == nil {
					shutdownErr = err
				}
			}
		}
		if s.authQueueStop != nil {
			s.authQueueStop()
			s.authQueueWG.Wait()
			s.authQueueStop = nil
		}

		if errShutdownPprof := s.shutdownPprof(ctx); errShutdownPprof != nil {
			log.Errorf("failed to stop pprof server: %v", errShutdownPprof)
			if shutdownErr == nil {
				shutdownErr = errShutdownPprof
			}
		}

		if s.server != nil {
			// Honour the caller's deadline instead of clamping it. Wrapping the
			// incoming context in a fresh 30s timeout here silently overrode
			// whatever budget the caller had granted, so widening the window in
			// Run alone would have changed nothing: this was the limit that
			// actually cut off in-flight requests.
			stopCtx := ctx
			if _, hasDeadline := ctx.Deadline(); !hasDeadline {
				var cancel context.CancelFunc
				stopCtx, cancel = context.WithTimeout(ctx, shutdownGracePeriod())
				defer cancel()
			}
			if err := s.server.Stop(stopCtx); err != nil {
				log.Errorf("error stopping API server: %v", err)
				if shutdownErr == nil {
					shutdownErr = err
				}
			}
		}

		if s.coreManager != nil {
			// StopAutoRefresh above only stops new refreshes. One already
			// exchanging a refresh token runs on (the upstream may have
			// rotated it) and must store the result before the process exits.
			// Waiting after the drain lets it run alongside the drain
			// instead of adding to it.
			waitCtx := ctx
			if _, hasDeadline := ctx.Deadline(); !hasDeadline {
				var cancel context.CancelFunc
				waitCtx, cancel = context.WithTimeout(ctx, shutdownGracePeriod())
				defer cancel()
			}
			if err := s.coreManager.WaitForRefreshes(waitCtx); err != nil {
				log.Warnf("credential refreshes still running at shutdown: %v", err)
			}
		}

		usage.StopDefault()
	})
	return shutdownErr
}

func (s *Service) ensureAuthDir() error {
	if s == nil || s.cfg == nil {
		return nil
	}
	return ensureServiceAuthDir(s.cfg.AuthDir)
}

// shutdownGracePeriod bounds how long a terminating process waits for requests
// already in flight to finish.
//
// This is a proxy in front of LLMs: a single streamed answer routinely runs for
// minutes. The previous fixed 30s meant a blue-green deploy cut off any request
// still streaming 30 seconds after the old slot was signalled, which is a
// user-visible failure even though the deploy itself reported success. The
// window now defaults to five minutes and is overridable. It covers the drain
// only: writing the queued usage records and closing the database run after it
// ends, so the host's systemd TimeoutStopSec has to be longer than the window,
// not equal to it (scripts/deploy-blue-green.sh adds
// SHUTDOWN_STOP_HEADROOM_SECONDS).
//
// Note this is an upper bound, not a delay: Shutdown returns as soon as the
// last in-flight request completes.
func shutdownGracePeriod() time.Duration {
	raw := strings.TrimSpace(os.Getenv("CLIRELAY_SHUTDOWN_GRACE"))
	if raw == "" {
		return defaultShutdownGracePeriod
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil || parsed <= 0 {
		log.Warnf("cliproxy: ignoring invalid CLIRELAY_SHUTDOWN_GRACE %q, using %s", raw, defaultShutdownGracePeriod)
		return defaultShutdownGracePeriod
	}
	return parsed
}

const defaultShutdownGracePeriod = 5 * time.Minute
