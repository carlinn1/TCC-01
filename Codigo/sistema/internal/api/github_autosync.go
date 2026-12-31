package api

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/githubsync"
)

const (
	autoSyncIdle       = "IDLE"
	autoSyncActive     = "ACTIVE"
	autoSyncBackoff    = "BACKOFF"
	autoSyncPausedAuth = "PAUSED_AUTH"
)

type autoSyncScheduler struct {
	cfg      autoSyncConfig
	mu       sync.Mutex
	projects map[string]*projectSyncState
	sem      chan struct{}
	stopOnce sync.Once
	rootCtx  context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

func newAutoSyncScheduler(cfg autoSyncConfig) *autoSyncScheduler {
	c := normalizeAutoSyncConfig(cfg)
	return &autoSyncScheduler{cfg: c, projects: make(map[string]*projectSyncState), sem: make(chan struct{}, c.MaxConcurrent)}
}

func (a *autoSyncScheduler) getOrCreateLocked(projectID string) *projectSyncState {
	st, ok := a.projects[projectID]
	if !ok {
		st = &projectSyncState{mode: autoSyncIdle, syncStatus: autoSyncIdle, interval: a.cfg.FastInterval, etags: make(map[string]string)}
		a.projects[projectID] = st
	}
	return st
}

// Touch registers a real member access and returns true when an IDLE project should wake up.
func (a *autoSyncScheduler) Touch(projectID string) bool {
	if projectID == "" {
		return false
	}
	now := a.cfg.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.getOrCreateLocked(projectID)
	st.lastAccessAt = &now
	if st.mode == autoSyncPausedAuth || st.mode != autoSyncIdle {
		return false
	}
	st.mode, st.interval = autoSyncActive, a.cfg.FastInterval
	next := now.Add(a.cfg.FastInterval)
	st.nextSyncAt = &next
	return !st.inFlight
}

func (a *autoSyncScheduler) buildStatusLocked(projectID string, st *projectSyncState, now time.Time) autoSyncStatus {
	out := autoSyncStatus{
		ProjectID: projectID, Mode: st.mode, SyncStatus: st.syncStatus, InFlight: st.inFlight,
		IntervalSeconds: int(st.interval.Seconds()), LastAccessAt: copyTimePtr(st.lastAccessAt),
		LastSyncAt: copyTimePtr(st.lastSyncAt), LastChangeAt: copyTimePtr(st.lastChangeAt),
		NextSyncAt: copyTimePtr(st.nextSyncAt), LastError: st.lastError,
	}
	if st.lastManualAt != nil {
		if rem := a.cfg.ManualCooldown - now.Sub(*st.lastManualAt); rem > 0 {
			out.RetryAfterSec = int((rem + time.Second - 1) / time.Second)
		}
	}
	return out
}

// Status returns a snapshot without modifying lastAccessAt.
func (a *autoSyncScheduler) Status(projectID string) autoSyncStatus {
	now := a.cfg.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	st, ok := a.projects[projectID]
	if !ok {
		return autoSyncStatus{ProjectID: projectID, Mode: autoSyncIdle, SyncStatus: autoSyncIdle, IntervalSeconds: int(a.cfg.FastInterval.Seconds())}
	}
	return a.buildStatusLocked(projectID, st, now)
}

func (a *autoSyncScheduler) CheckManualCooldown(projectID string) int {
	now := a.cfg.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	st, ok := a.projects[projectID]
	if !ok || st.lastManualAt == nil {
		return 0
	}
	if rem := a.cfg.ManualCooldown - now.Sub(*st.lastManualAt); rem > 0 {
		return int((rem + time.Second - 1) / time.Second)
	}
	return 0
}

func (a *autoSyncScheduler) MarkManualCompleted(projectID string) {
	now := a.cfg.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.getOrCreateLocked(projectID).lastManualAt = &now
}

func (a *autoSyncScheduler) TryStart(projectID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.getOrCreateLocked(projectID)
	if st.inFlight {
		return false
	}
	st.inFlight, st.syncStatus = true, "SYNCING"
	return true
}

func (a *autoSyncScheduler) Finish(projectID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.getOrCreateLocked(projectID)
	st.inFlight = false
	if st.syncStatus == "SYNCING" {
		st.syncStatus = st.mode
	}
}

func (a *autoSyncScheduler) AcquireSlot(ctx context.Context) bool {
	select {
	case a.sem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (a *autoSyncScheduler) ReleaseSlot() {
	select {
	case <-a.sem:
	default:
	}
}

func (a *autoSyncScheduler) GetETag(projectID, repoKey, endpoint string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.getOrCreateLocked(projectID)
	if repoKey != "" && st.repoKey != "" && st.repoKey != repoKey {
		st.etags, st.lastFingerprint = make(map[string]string), ""
	}
	if repoKey != "" {
		st.repoKey = repoKey
	}
	return st.etags[endpoint]
}

// ResetForConfigChange clears cached ETags and auth pause when GitHub repo/token is reconfigured.
func (a *autoSyncScheduler) ResetForConfigChange(projectID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.getOrCreateLocked(projectID)
	st.etags, st.lastFingerprint, st.repoKey = make(map[string]string), "", ""
	st.authFailures, st.consecutiveErrors, st.lastError = 0, 0, ""
	if st.mode == autoSyncPausedAuth {
		st.mode, st.syncStatus = autoSyncIdle, autoSyncIdle
	}
}

func mergeETags(dst, src map[string]string) {
	for k, v := range src {
		if t := strings.TrimSpace(v); t != "" {
			dst[k] = t
		}
	}
}

func (a *autoSyncScheduler) RecordSuccess(projectID string, in autoSyncSuccessInput) {
	now := a.cfg.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.getOrCreateLocked(projectID)
	if in.repoKey != "" && st.repoKey != "" && st.repoKey != in.repoKey {
		st.etags = make(map[string]string)
	}
	if in.repoKey != "" {
		st.repoKey = in.repoKey
	}
	mergeETags(st.etags, in.etags)
	changed := in.changed
	if in.fingerprint != "" {
		changed = changed || (st.lastFingerprint != "" && st.lastFingerprint != in.fingerprint)
		st.lastFingerprint = in.fingerprint
	}
	st.lastSyncAt, st.consecutiveErrors, st.authFailures, st.lastError, st.mode = &now, 0, 0, "", autoSyncActive
	a.applySuccessIntervalLocked(st, changed, now)
}

func (a *autoSyncScheduler) applySuccessIntervalLocked(st *projectSyncState, changed bool, now time.Time) {
	if changed {
		st.lastChangeAt, st.interval, st.syncStatus = &now, a.cfg.FastInterval, "SYNCED"
	} else {
		st.interval, st.syncStatus = a.nextUnchangedInterval(st.interval), "UNCHANGED"
	}
	next := now.Add(st.interval)
	st.nextSyncAt = &next
}

func (a *autoSyncScheduler) nextUnchangedInterval(cur time.Duration) time.Duration {
	if cur < a.cfg.MidInterval {
		return a.cfg.MidInterval
	}
	return a.cfg.SlowInterval
}

func (a *autoSyncScheduler) applyRateLimitBackoffLocked(st *projectSyncState, he *githubsync.HTTPError, now time.Time) {
	wait := he.RetryAfter
	if !he.RateLimitResetAt.IsZero() && he.RateLimitResetAt.After(now) {
		wait = he.RateLimitResetAt.Sub(now)
	}
	if wait < a.cfg.ErrorBackoffBase {
		wait = a.cfg.ErrorBackoffBase
	}
	next := now.Add(wait)
	st.mode, st.syncStatus, st.nextSyncAt = autoSyncBackoff, autoSyncBackoff, &next
}

func (a *autoSyncScheduler) handleGitHubErrorLocked(st *projectSyncState, he *githubsync.HTTPError, now time.Time) bool {
	if he.IsRateLimit() {
		a.applyRateLimitBackoffLocked(st, he, now)
		return true
	}
	if he.StatusCode != http.StatusUnauthorized && he.StatusCode != http.StatusForbidden {
		return false
	}
	st.authFailures++
	if st.authFailures < a.cfg.MaxAuthFailures {
		return false
	}
	st.mode, st.syncStatus, st.nextSyncAt = autoSyncPausedAuth, autoSyncPausedAuth, nil
	return true
}

func (a *autoSyncScheduler) RecordError(projectID string, err error) {
	now := a.cfg.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.getOrCreateLocked(projectID)
	st.consecutiveErrors++
	st.lastError = sanitizeSyncError(err)
	var he *githubsync.HTTPError
	if errors.As(err, &he) && a.handleGitHubErrorLocked(st, he, now) {
		return
	}
	wait := min(a.cfg.ErrorBackoffBase<<min(st.consecutiveErrors-1, 4), a.cfg.SlowInterval)
	next := now.Add(wait)
	st.mode, st.syncStatus, st.nextSyncAt = autoSyncBackoff, autoSyncBackoff, &next
}

func (a *autoSyncScheduler) DueProjects() []string {
	now := a.cfg.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	var due []string
	for pid, st := range a.projects {
		if st.inFlight || st.mode == autoSyncIdle || st.mode == autoSyncPausedAuth {
			continue
		}
		if st.lastAccessAt == nil || now.Sub(*st.lastAccessAt) >= a.cfg.IdleTimeout {
			st.mode, st.syncStatus, st.interval, st.nextSyncAt = autoSyncIdle, autoSyncIdle, a.cfg.FastInterval, nil
			continue
		}
		if st.nextSyncAt != nil && !now.Before(*st.nextSyncAt) {
			due = append(due, pid)
		}
	}
	sort.Strings(due)
	return due
}

func (a *autoSyncScheduler) LastFingerprint(projectID string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if st, ok := a.projects[projectID]; ok {
		return st.lastFingerprint
	}
	return ""
}
