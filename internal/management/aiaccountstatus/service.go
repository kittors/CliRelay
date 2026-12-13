package aiaccountstatus

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	managementapitools "github.com/router-for-me/CLIProxyAPI/v6/internal/management/apitools"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/management/jobsnapshot"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	"golang.org/x/sync/singleflight"
)

const (
	defaultMaxConcurrency  = 4
	jobTTL                 = 30 * time.Minute
	accountRefreshMinGap   = 20 * time.Second
	probeTimeout           = 25 * time.Second
	staleRefreshThreshold  = 15 * time.Minute
	staleNormalizeInterval = 5 * time.Minute // GET stays read-mostly; do not UPDATE every list
)

type CacheInvalidator func(tenantID, authIndex, authSubjectID string)
type APIToolsFactory func(tenantID string) *managementapitools.Service

// ProbeFunc is injectable for tests.
type ProbeFunc func(ctx context.Context, svc *managementapitools.Service, cfg *config.Config, auth *coreauth.Auth) (ProbeResult, error)

type Service struct {
	cfg            *config.Config
	authManager    *coreauth.Manager
	apiToolsFor    APIToolsFactory
	invalidate     CacheInvalidator
	maxConcurrency int
	probeFn        ProbeFunc
	// upsertStatus is nil in production (uses usage.UpsertAIAccountStatus); tests may override.
	upsertStatus func(usage.AIAccountStatusRecord) error
	// reconcileQuota is nil in production (uses authManager.ReconcileQuota); tests may override.
	reconcileQuota func(ctx context.Context, authID string) (bool, error)
	// normalizeStale is nil in production (usage.NormalizeStaleAIAccountRefreshStates).
	normalizeStale func(tenantID string, olderThan time.Duration) (int64, error)

	sf  singleflight.Group
	sem chan struct{} // process-wide probe concurrency across jobs

	mu            sync.Mutex
	jobs          map[string]*job
	inFlight      map[string]string    // shared subject -> owning job ID (job visibility stays tenant-private)
	lastSuccess   map[string]time.Time // shared subject -> last successful probe (closes force=false TOCTOU)
	staleNormMu   sync.Mutex
	lastStaleNorm map[string]time.Time
	// sharedJobs publishes job progress to the other nodes; nil on one node.
	sharedJobs *jobsnapshot.Publisher
}

type job struct {
	ID        string
	TenantID  string
	State     string
	CreatedAt time.Time
	UpdatedAt time.Time
	Results   map[string]*AccountRefreshResult
	order     []string
	version   int64
}

func New(cfg *config.Config, authManager *coreauth.Manager, apiToolsFor APIToolsFactory, invalidate CacheInvalidator) *Service {
	return &Service{
		cfg:            cfg,
		authManager:    authManager,
		apiToolsFor:    apiToolsFor,
		invalidate:     invalidate,
		maxConcurrency: defaultMaxConcurrency,
		probeFn:        probeAuth,
		sem:            make(chan struct{}, defaultMaxConcurrency),
		jobs:           make(map[string]*job),
		inFlight:       make(map[string]string),
		lastSuccess:    make(map[string]time.Time),
		lastStaleNorm:  make(map[string]time.Time),
	}
}

// SetProbeFunc overrides upstream probing (tests).
func (s *Service) SetProbeFunc(fn ProbeFunc) {
	if s == nil {
		return
	}
	s.probeFn = fn
}

// SetUpsertStatusFunc overrides latest-status persistence (tests).
func (s *Service) SetUpsertStatusFunc(fn func(usage.AIAccountStatusRecord) error) {
	if s == nil {
		return
	}
	s.upsertStatus = fn
}

// SetReconcileQuotaFunc overrides runtime quota reconcile (tests).
func (s *Service) SetReconcileQuotaFunc(fn func(ctx context.Context, authID string) (bool, error)) {
	if s == nil {
		return
	}
	s.reconcileQuota = fn
}

// SetNormalizeStaleFunc overrides stale refresh normalization (tests).
func (s *Service) SetNormalizeStaleFunc(fn func(tenantID string, olderThan time.Duration) (int64, error)) {
	if s == nil {
		return
	}
	s.normalizeStale = fn
}

// SetMaxConcurrency adjusts the global probe semaphore (tests).
func (s *Service) SetMaxConcurrency(n int) {
	if s == nil || n < 1 {
		return
	}
	s.maxConcurrency = n
	s.sem = make(chan struct{}, n)
}

func (s *Service) StartRefresh(tenantID string, req RefreshRequest) RefreshAccepted {
	s.purgeExpiredJobs()
	tenantID = strings.TrimSpace(tenantID)
	// Refresh boundary: allow stale cleanup without waiting for GET throttle alone.
	s.maybeNormalizeStaleRefresh(tenantID)
	auths := s.listAuths(tenantID)
	// Best-effort: still start refresh even if some binding repairs fail.
	_ = reconcileTenantBindings(auths)
	byIndex := make(map[string]*coreauth.Auth, len(auths))
	bySubject := make(map[string]*coreauth.Auth, len(auths))
	for _, auth := range auths {
		if auth == nil {
			continue
		}
		auth.EnsureIndex()
		byIndex[auth.Index] = auth
		if id := usage.ResolveAuthSubjectIdentity(auth); id != nil && id.ID != "" {
			// Prefer enabled/usable credential when multiple aliases share one subject.
			bySubject[id.ID] = preferAuthRepresentative(bySubject[id.ID], auth)
		}
	}

	// subjectID -> best representative auth (prefer usable over disabled).
	picks := make(map[string]*coreauth.Auth)
	add := func(auth *coreauth.Auth) {
		if auth == nil {
			return
		}
		identity := usage.ResolveAuthSubjectIdentity(auth)
		if identity == nil || identity.ID == "" {
			return
		}
		picks[identity.ID] = preferAuthRepresentative(picks[identity.ID], auth)
	}
	for _, idx := range req.AuthIndexes {
		auth := byIndex[strings.TrimSpace(idx)]
		if auth == nil {
			continue
		}
		add(auth)
		// When multiple aliases share one physical subject (for example an
		// expired legacy plan file alongside a fresh login), probe through the
		// healthiest alias so the stale alias cannot poison shared subject status.
		if identity := usage.ResolveAuthSubjectIdentity(auth); identity != nil && identity.ID != "" {
			add(bySubject[identity.ID])
		}
	}
	for _, sid := range req.AuthSubjectIDs {
		add(bySubject[strings.TrimSpace(sid)])
	}
	if len(req.AuthIndexes) == 0 && len(req.AuthSubjectIDs) == 0 {
		for _, auth := range auths {
			add(auth)
		}
	}

	selected := make([]*coreauth.Auth, 0, len(picks))
	subjectIDs := make([]string, 0, len(picks))
	for sid, auth := range picks {
		selected = append(selected, auth)
		subjectIDs = append(subjectIDs, sid)
	}

	// Batch-load recent success outside s.mu so GetJob/other refreshes are not blocked
	// by N small-table queries under the service lock.
	recentBySubject := map[string]time.Time{}
	if !req.Force && len(subjectIDs) > 0 {
		if rows, err := usage.ListAIAccountSubjectStatus(subjectIDs); err == nil {
			nowCheck := time.Now()
			for _, rec := range rows {
				if rec.LastProbeState != string(RefreshSuccess) || rec.UpstreamCheckedAt == nil {
					continue
				}
				if nowCheck.Sub(*rec.UpstreamCheckedAt) < accountRefreshMinGap {
					recentBySubject[rec.AuthSubjectID] = *rec.UpstreamCheckedAt
				}
			}
		}
	}

	now := time.Now().UTC()
	j := &job{
		ID:        uuid.NewString(),
		TenantID:  tenantID,
		State:     "running",
		CreatedAt: now,
		UpdatedAt: now,
		Results:   make(map[string]*AccountRefreshResult),
	}

	accepted := 0
	deduped := 0
	skipped := make([]string, 0)
	workAuths := make([]*coreauth.Auth, 0)

	s.mu.Lock()
	for _, auth := range selected {
		identity := usage.ResolveAuthSubjectIdentity(auth)
		subjectID := identity.ID
		key := flightKey(tenantID, subjectID)

		// Disabled credentials are represented by the auth manager itself; probing
		// them only creates avoidable upstream failures and cannot make them active.
		// (Representative pick already preferred enabled aliases when any exist.)
		if !isAuthUsable(auth) {
			skipped = append(skipped, auth.Index)
			j.Results[subjectID] = &AccountRefreshResult{
				AuthIndex:     auth.Index,
				AuthSubjectID: subjectID,
				State:         RefreshSuccess,
				ErrorCode:     "disabled",
				ErrorMessage:  "skipped: account disabled",
				UpdatedAt:     now,
			}
			j.order = append(j.order, subjectID)
			continue
		}

		// force never bypasses in-flight singleflight/dedupe.
		if _, busy := s.inFlight[key]; busy {
			deduped++
			j.Results[subjectID] = &AccountRefreshResult{
				AuthIndex:     auth.Index,
				AuthSubjectID: subjectID,
				State:         RefreshError,
				ErrorCode:     "deduplicated",
				ErrorMessage:  "shared refresh already in progress",
				UpdatedAt:     now,
			}
			j.order = append(j.order, subjectID)
			continue
		}

		if !req.Force {
			// Combine lock-external DB batch with lock-local success memory so a
			// probe that finished after the batch read still respects min-gap.
			recent, ok := recentBySubject[subjectID]
			if mem, memOK := s.lastSuccess[key]; memOK && (now.Sub(mem) < accountRefreshMinGap) {
				if !ok || mem.After(recent) {
					recent, ok = mem, true
				}
			}
			if ok {
				skipped = append(skipped, auth.Index)
				j.Results[subjectID] = &AccountRefreshResult{
					AuthIndex:     auth.Index,
					AuthSubjectID: subjectID,
					State:         RefreshSuccess,
					ErrorCode:     "fresh",
					ErrorMessage:  "skipped: recently refreshed",
					UpdatedAt:     recent,
				}
				j.order = append(j.order, subjectID)
				continue
			}
		}

		s.inFlight[key] = j.ID
		j.Results[subjectID] = &AccountRefreshResult{
			AuthIndex:     auth.Index,
			AuthSubjectID: subjectID,
			State:         RefreshQueued,
			UpdatedAt:     now,
		}
		j.order = append(j.order, subjectID)
		workAuths = append(workAuths, auth)
		accepted++
	}
	// Job with only terminal items is already completed.
	if accepted == 0 {
		j.State = "completed"
	}
	s.jobs[j.ID] = j
	shared, sharedSnap := s.shareJobLocked(j)
	s.mu.Unlock()
	shared.Publish(sharedSnap)

	// Persist queued only for truly accepted accounts (partial update).
	for _, auth := range workAuths {
		identity := usage.ResolveAuthSubjectIdentity(auth)
		if identity == nil {
			continue
		}
		_ = usage.UpdateAIAccountRefreshState(tenantID, identity.ID, auth.Index, auth.Provider, string(RefreshQueued), string(auth.Status), "", "")
	}

	if accepted > 0 {
		go s.runJob(j.ID, tenantID, workAuths)
	}

	return RefreshAccepted{
		JobID:        j.ID,
		Accepted:     accepted,
		Deduplicated: deduped,
		Skipped:      skipped,
	}
}

func (s *Service) maybeNormalizeStaleRefresh(tenantID string) {
	if s == nil {
		return
	}
	tenantID = strings.TrimSpace(tenantID)
	now := time.Now()
	s.staleNormMu.Lock()
	if last, ok := s.lastStaleNorm[tenantID]; ok && now.Sub(last) < staleNormalizeInterval {
		s.staleNormMu.Unlock()
		return
	}
	s.lastStaleNorm[tenantID] = now
	s.staleNormMu.Unlock()

	fn := s.normalizeStale
	if fn == nil {
		fn = usage.NormalizeStaleAIAccountRefreshStates
	}
	_, _ = fn(tenantID, staleRefreshThreshold)
}

func (s *Service) runJob(jobID, tenantID string, auths []*coreauth.Auth) {
	var wg sync.WaitGroup
	for _, auth := range auths {
		auth := auth
		identity := usage.ResolveAuthSubjectIdentity(auth)
		if identity == nil || identity.ID == "" {
			continue
		}
		subjectID := identity.ID
		key := flightKey(tenantID, subjectID)

		wg.Add(1)
		go func() {
			defer wg.Done()
			// Global semaphore across all jobs.
			s.sem <- struct{}{}
			defer func() { <-s.sem }()

			_, _, _ = s.sf.Do(key, func() (any, error) {
				s.refreshOne(jobID, tenantID, auth, subjectID)
				return nil, nil
			})

			s.mu.Lock()
			if s.inFlight[key] == jobID {
				delete(s.inFlight, key)
			}
			// Record success under the same lock so force=false cannot TOCTOU-miss
			// a probe that finished between lock-external DB batch and lock acquire.
			if j := s.jobs[jobID]; j != nil {
				if r := j.Results[subjectID]; r != nil && r.State == RefreshSuccess && r.ErrorCode == "" {
					s.lastSuccess[key] = r.UpdatedAt
					if s.lastSuccess[key].IsZero() {
						s.lastSuccess[key] = time.Now().UTC()
					}
				}
			}
			s.mu.Unlock()
		}()
	}
	wg.Wait()
	s.finishJob(jobID)
}

func (s *Service) viewFromPersistedRecord(tenantID string, auth *coreauth.Auth, record usage.AIAccountSubjectStatusRecord) *AccountStatusView {
	cycleStarts, _ := usage.QueryLatestAIAccountSubjectWeeklyCyclesBatch([]string{record.AuthSubjectID})
	summaries, _ := usage.QueryAIAccountSubjectUsageSummaries([]string{record.AuthSubjectID}, cycleStarts)
	subjects, _ := usage.ListAIAccountSubjects([]string{record.AuthSubjectID})
	counts, _ := usage.CountAIAccountTenantBindings(tenantID, []string{record.AuthSubjectID})
	views := withQuotaWindowSpend([]AccountStatusView{statusViewFromSharedRecord(record, auth, summaries[record.AuthSubjectID], subjects[record.AuthSubjectID], counts[record.AuthSubjectID])})
	return &views[0]
}

func (s *Service) ListStatus(tenantID string, authIndexes, authSubjectIDs []string) (StatusListResponse, error) {
	tenantID = strings.TrimSpace(tenantID)
	s.maybeNormalizeStaleRefresh(tenantID)
	auths := s.listAuths(tenantID)
	// Binding reconcile is best-effort; never fail the read path for legacy write noise.
	_ = reconcileTenantBindings(auths)
	indexFilter := make(map[string]struct{})
	for _, idx := range authIndexes {
		if v := strings.TrimSpace(idx); v != "" {
			indexFilter[v] = struct{}{}
		}
	}
	subjectFilter := make(map[string]struct{})
	for _, sid := range authSubjectIDs {
		if v := strings.TrimSpace(sid); v != "" {
			subjectFilter[v] = struct{}{}
		}
	}
	filterOn := len(indexFilter) > 0 || len(subjectFilter) > 0
	wanted := make(map[string]*coreauth.Auth)
	for _, auth := range auths {
		if auth == nil {
			continue
		}
		auth.EnsureIndex()
		identity := usage.ResolveAuthSubjectIdentity(auth)
		if identity == nil || identity.ID == "" {
			continue
		}
		if filterOn {
			_, okIdx := indexFilter[auth.Index]
			_, okSub := subjectFilter[identity.ID]
			if !okIdx && !okSub {
				continue
			}
		}
		wanted[identity.ID] = preferAuthRepresentative(wanted[identity.ID], auth)
	}
	subjectIDs := make([]string, 0, len(wanted))
	for sid := range wanted {
		subjectIDs = append(subjectIDs, sid)
	}
	if len(subjectIDs) == 0 {
		return StatusListResponse{Items: []AccountStatusView{}, Capabilities: statusListCapabilities()}, nil
	}

	statusRows, err := usage.ListAIAccountSubjectStatus(subjectIDs)
	if err != nil {
		return StatusListResponse{}, err
	}
	statusBySubject := make(map[string]usage.AIAccountSubjectStatusRecord, len(statusRows))
	for _, row := range statusRows {
		statusBySubject[row.AuthSubjectID] = row
	}
	subjectRows, err := usage.ListAIAccountSubjects(subjectIDs)
	if err != nil {
		return StatusListResponse{}, err
	}
	bindingCounts, err := usage.CountAIAccountTenantBindings(tenantID, subjectIDs)
	if err != nil {
		return StatusListResponse{}, err
	}
	cycleStart, err := usage.QueryLatestAIAccountSubjectWeeklyCyclesBatch(subjectIDs)
	if err != nil {
		return StatusListResponse{}, err
	}
	summaries, err := usage.QueryAIAccountSubjectUsageSummaries(subjectIDs, cycleStart)
	if err != nil {
		return StatusListResponse{}, err
	}

	items := make([]AccountStatusView, 0, len(subjectIDs))
	for _, sid := range subjectIDs {
		auth := wanted[sid]
		identity := usage.ResolveAuthSubjectIdentity(auth)
		subject := subjectRows[sid]
		if subject.AuthSubjectID == "" && identity != nil {
			subject = usage.AIAccountSubjectRecord{AuthSubjectID: sid, Provider: identity.Provider, SubjectScope: identity.SubjectScope, SeedKind: identity.SeedKind, ShareEligible: identity.ShareEligible}
		}
		row, has := statusBySubject[sid]
		if !has {
			items = append(items, idleStatusViewFromAuth(sid, auth, summaries[sid], subject, bindingCounts[sid]))
			continue
		}
		items = append(items, statusViewFromSharedRecord(row, auth, summaries[sid], subject, bindingCounts[sid]))
	}
	return StatusListResponse{Items: withQuotaWindowSpend(items), Capabilities: statusListCapabilities()}, nil
}

func (s *Service) listAuths(tenantID string) []*coreauth.Auth {
	if s == nil || s.authManager == nil {
		return nil
	}
	return s.authManager.ListForTenant(tenantID)
}
