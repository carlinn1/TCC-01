package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
)

const (
	autoSyncIdle       = "IDLE"
	autoSyncActive     = "ACTIVE"
	autoSyncBackoff    = "BACKOFF"
	autoSyncPausedAuth = "PAUSED_AUTH"
)

// autoSyncConfig defines injectable clock and timing thresholds for deterministic scheduling and tests.
type autoSyncConfig struct {
	Now              func() time.Time
	FastInterval     time.Duration
	MidInterval      time.Duration
	SlowInterval     time.Duration
	IdleTimeout      time.Duration
	ManualCooldown   time.Duration
	TickInterval     time.Duration
	ErrorBackoffBase time.Duration
	MaxAuthFailures  int
	MaxConcurrent    int
}

func defaultAutoSyncConfig() autoSyncConfig {
	return autoSyncConfig{
		Now:              func() time.Time { return time.Now().UTC() },
		FastInterval:     30 * time.Second,
		MidInterval:      5 * time.Minute,
		SlowInterval:     10 * time.Minute,
		IdleTimeout:      30 * time.Minute,
		ManualCooldown:   10 * time.Second,
		TickInterval:     10 * time.Second,
		ErrorBackoffBase: 1 * time.Minute,
		MaxAuthFailures:  3,
		MaxConcurrent:    4,
	}
}

func normalizeAutoSyncConfig(cfg autoSyncConfig) autoSyncConfig {
	def := defaultAutoSyncConfig()
	if cfg.Now == nil {
		cfg.Now = def.Now
	}
	if cfg.FastInterval <= 0 {
		cfg.FastInterval = def.FastInterval
	}
	if cfg.MidInterval <= 0 {
		cfg.MidInterval = def.MidInterval
	}
	if cfg.SlowInterval <= 0 {
		cfg.SlowInterval = def.SlowInterval
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = def.IdleTimeout
	}
	if cfg.ManualCooldown <= 0 {
		cfg.ManualCooldown = def.ManualCooldown
	}
	if cfg.TickInterval <= 0 {
		cfg.TickInterval = def.TickInterval
	}
	if cfg.ErrorBackoffBase <= 0 {
		cfg.ErrorBackoffBase = def.ErrorBackoffBase
	}
	if cfg.MaxAuthFailures <= 0 {
		cfg.MaxAuthFailures = def.MaxAuthFailures
	}
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = def.MaxConcurrent
	}
	return cfg
}

// autoSyncStatus is the safe, read-only payload exposed by GET /github/sync-status.
type autoSyncStatus struct {
	ProjectID       string     `json:"project_id"`
	Mode            string     `json:"mode"`
	SyncStatus      string     `json:"sync_status"`
	InFlight        bool       `json:"in_flight"`
	IntervalSeconds int        `json:"interval_seconds"`
	LastAccessAt    *time.Time `json:"last_access_at,omitempty"`
	LastSyncAt      *time.Time `json:"last_sync_at,omitempty"`
	LastChangeAt    *time.Time `json:"last_change_at,omitempty"`
	NextSyncAt      *time.Time `json:"next_sync_at,omitempty"`
	LastError       string     `json:"last_error,omitempty"`
	RetryAfterSec   int        `json:"retry_after_seconds,omitempty"`
}

type projectSyncState struct {
	mode              string
	syncStatus        string
	repoKey           string
	interval          time.Duration
	inFlight          bool
	lastAccessAt      *time.Time
	lastSyncAt        *time.Time
	lastChangeAt      *time.Time
	nextSyncAt        *time.Time
	lastManualAt      *time.Time
	lastFingerprint   string
	etags             map[string]string
	consecutiveErrors int
	authFailures      int
	lastError         string
}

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
	return &autoSyncScheduler{
		cfg:      c,
		projects: make(map[string]*projectSyncState),
		sem:      make(chan struct{}, c.MaxConcurrent),
	}
}

func (a *autoSyncScheduler) getOrCreateLocked(projectID string) *projectSyncState {
	st, ok := a.projects[projectID]
	if !ok {
		st = &projectSyncState{
			mode:       autoSyncIdle,
			syncStatus: autoSyncIdle,
			interval:   a.cfg.FastInterval,
			etags:      make(map[string]string),
		}
		a.projects[projectID] = st
	}
	return st
}

// Touch registers a real member access (never called by background polling / sync-status).
// Returns true when an IDLE project should wake up and dispatch an async sync.
func (a *autoSyncScheduler) Touch(projectID string) bool {
	if projectID == "" {
		return false
	}
	now := a.cfg.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.getOrCreateLocked(projectID)
	st.lastAccessAt = &now
	if st.mode == autoSyncPausedAuth {
		return false
	}
	if st.mode == autoSyncIdle {
		st.mode = autoSyncActive
		st.interval = a.cfg.FastInterval
		next := now.Add(a.cfg.FastInterval)
		st.nextSyncAt = &next
		return !st.inFlight
	}
	return false
}

// Status returns a snapshot without modifying lastAccessAt.
func (a *autoSyncScheduler) Status(projectID string) autoSyncStatus {
	now := a.cfg.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	st, ok := a.projects[projectID]
	if !ok {
		return autoSyncStatus{
			ProjectID:       projectID,
			Mode:            autoSyncIdle,
			SyncStatus:      autoSyncIdle,
			IntervalSeconds: int(a.cfg.FastInterval.Seconds()),
		}
	}
	status := autoSyncStatus{
		ProjectID:       projectID,
		Mode:            st.mode,
		SyncStatus:      st.syncStatus,
		InFlight:        st.inFlight,
		IntervalSeconds: int(st.interval.Seconds()),
		LastAccessAt:    copyTimePtr(st.lastAccessAt),
		LastSyncAt:      copyTimePtr(st.lastSyncAt),
		LastChangeAt:    copyTimePtr(st.lastChangeAt),
		NextSyncAt:      copyTimePtr(st.nextSyncAt),
		LastError:       st.lastError,
	}
	if st.lastManualAt != nil {
		rem := a.cfg.ManualCooldown - now.Sub(*st.lastManualAt)
		if rem > 0 {
			status.RetryAfterSec = int((rem + time.Second - 1) / time.Second)
		}
	}
	return status
}

// CheckManualCooldown returns remaining seconds if manual sync was executed too recently.
func (a *autoSyncScheduler) CheckManualCooldown(projectID string) int {
	now := a.cfg.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	st, ok := a.projects[projectID]
	if !ok || st.lastManualAt == nil {
		return 0
	}
	rem := a.cfg.ManualCooldown - now.Sub(*st.lastManualAt)
	if rem <= 0 {
		return 0
	}
	return int((rem + time.Second - 1) / time.Second)
}

// MarkManualCompleted records completion time for manual cooldown enforcement.
func (a *autoSyncScheduler) MarkManualCompleted(projectID string) {
	now := a.cfg.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.getOrCreateLocked(projectID)
	st.lastManualAt = &now
}

// TryStart atomically reserves inFlight for a project BEFORE competing for the global semaphore.
func (a *autoSyncScheduler) TryStart(projectID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.getOrCreateLocked(projectID)
	if st.inFlight {
		return false
	}
	st.inFlight = true
	st.syncStatus = "SYNCING"
	return true
}

// Finish clears inFlight for a project.
func (a *autoSyncScheduler) Finish(projectID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.getOrCreateLocked(projectID)
	st.inFlight = false
	if st.syncStatus == "SYNCING" {
		st.syncStatus = st.mode
	}
}

// AcquireSlot blocks until a global concurrency slot is available or ctx is cancelled (SIGTERM safety).
func (a *autoSyncScheduler) AcquireSlot(ctx context.Context) bool {
	select {
	case a.sem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

// ReleaseSlot frees one global concurrency slot.
func (a *autoSyncScheduler) ReleaseSlot() {
	select {
	case <-a.sem:
	default:
	}
}

// GetETag returns a cached ETag for repoKey+endpoint, clearing all project ETags if repoKey changed.
func (a *autoSyncScheduler) GetETag(projectID, repoKey, endpoint string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.getOrCreateLocked(projectID)
	if repoKey != "" && st.repoKey != "" && st.repoKey != repoKey {
		st.etags = make(map[string]string)
		st.lastFingerprint = ""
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
	st.etags = make(map[string]string)
	st.lastFingerprint = ""
	st.repoKey = ""
	st.authFailures = 0
	st.consecutiveErrors = 0
	st.lastError = ""
	if st.mode == autoSyncPausedAuth {
		st.mode = autoSyncIdle
		st.syncStatus = autoSyncIdle
	}
}

// RecordSuccess updates interval (30s on change, else 30s -> 5m -> 10m), fingerprint and ETags.
func (a *autoSyncScheduler) RecordSuccess(projectID string, changed bool, fingerprint string, etags map[string]string, repoKey string) {
	now := a.cfg.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.getOrCreateLocked(projectID)
	if repoKey != "" && st.repoKey != "" && st.repoKey != repoKey {
		st.etags = make(map[string]string)
	}
	if repoKey != "" {
		st.repoKey = repoKey
	}
	for k, v := range etags {
		if strings.TrimSpace(v) != "" {
			st.etags[k] = strings.TrimSpace(v)
		}
	}
	effectiveChanged := changed
	if fingerprint != "" {
		if st.lastFingerprint != "" && st.lastFingerprint != fingerprint {
			effectiveChanged = true
		}
		st.lastFingerprint = fingerprint
	}
	st.lastSyncAt = &now
	st.consecutiveErrors = 0
	st.authFailures = 0
	st.lastError = ""
	st.mode = autoSyncActive
	if effectiveChanged {
		st.lastChangeAt = &now
		st.interval = a.cfg.FastInterval
		st.syncStatus = "SYNCED"
	} else {
		st.interval = a.nextUnchangedInterval(st.interval)
		st.syncStatus = "UNCHANGED"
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

// RecordError classifies HTTP errors: rate limit pauses until reset (never PAUSED_AUTH);
// 401 and non-rate-limit 403 count toward PAUSED_AUTH.
func (a *autoSyncScheduler) RecordError(projectID string, err error) {
	now := a.cfg.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.getOrCreateLocked(projectID)
	st.consecutiveErrors++
	st.lastError = sanitizeSyncError(err)

	var he *githubsync.HTTPError
	if errors.As(err, &he) {
		if he.IsRateLimit() {
			wait := he.RetryAfter
			if !he.RateLimitResetAt.IsZero() && he.RateLimitResetAt.After(now) {
				wait = he.RateLimitResetAt.Sub(now)
			}
			if wait < a.cfg.ErrorBackoffBase {
				wait = a.cfg.ErrorBackoffBase
			}
			next := now.Add(wait)
			st.mode = autoSyncBackoff
			st.syncStatus = autoSyncBackoff
			st.nextSyncAt = &next
			return
		}
		if he.StatusCode == http.StatusUnauthorized || he.StatusCode == http.StatusForbidden {
			st.authFailures++
			if st.authFailures >= a.cfg.MaxAuthFailures {
				st.mode = autoSyncPausedAuth
				st.syncStatus = autoSyncPausedAuth
				st.nextSyncAt = nil
				return
			}
		}
	}
	wait := a.cfg.ErrorBackoffBase << min(st.consecutiveErrors-1, 4)
	if wait > a.cfg.SlowInterval {
		wait = a.cfg.SlowInterval
	}
	next := now.Add(wait)
	st.mode = autoSyncBackoff
	st.syncStatus = autoSyncBackoff
	st.nextSyncAt = &next
}

// DueProjects returns project IDs eligible to sync now and transitions stale projects to IDLE.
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
			st.mode = autoSyncIdle
			st.syncStatus = autoSyncIdle
			st.interval = a.cfg.FastInterval
			st.nextSyncAt = nil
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
	st, ok := a.projects[projectID]
	if !ok {
		return ""
	}
	return st.lastFingerprint
}

func sanitizeSyncError(err error) string {
	var he *githubsync.HTTPError
	if errors.As(err, &he) {
		switch {
		case he.IsRateLimit():
			return "Limite de taxa do GitHub atingido; aguardando reset."
		case he.StatusCode == http.StatusUnauthorized:
			return "Token GitHub expirado ou inválido."
		case he.StatusCode == http.StatusForbidden:
			return "Sem permissão para ler este repositório no GitHub."
		case he.StatusCode == http.StatusNotFound:
			return "Repositório não encontrado ou acesso revogado."
		case he.StatusCode >= 500:
			return "Erro temporário nos servidores do GitHub."
		default:
			return fmt.Sprintf("Falha ao consultar GitHub (HTTP %d).", he.StatusCode)
		}
	}
	return "Não foi possível sincronizar com o GitHub."
}

func copyTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := *t
	return &c
}

func computeTasksFingerprint(tasks []domain.Task) string {
	keys := make([]string, 0, len(tasks))
	for _, t := range tasks {
		keys = append(keys, fmt.Sprintf("%s|%s|%.2f", t.ExternalKey, t.Status, t.ProgressC))
	}
	sort.Strings(keys)
	sum := sha256.Sum256([]byte(strings.Join(keys, "\n")))
	return hex.EncodeToString(sum[:])
}

func (s *Server) StartAutoSync(parent context.Context) {
	if s.autoSync == nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	s.autoSync.mu.Lock()
	s.autoSync.rootCtx = ctx
	s.autoSync.cancel = cancel
	s.autoSync.mu.Unlock()
	s.autoSync.wg.Add(1)
	go func() {
		defer s.autoSync.wg.Done()
		ticker := time.NewTicker(s.autoSync.cfg.TickInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				for _, pid := range s.autoSync.DueProjects() {
					s.dispatchAsyncAutoSync(ctx, pid)
				}
			}
		}
	}()
}

func (s *Server) StopAutoSync() {
	if s.autoSync == nil {
		return
	}
	s.autoSync.stopOnce.Do(func() {
		s.autoSync.mu.Lock()
		cancel := s.autoSync.cancel
		s.autoSync.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	})
	s.autoSync.wg.Wait()
}

func (s *Server) touchProjectSync(r *http.Request, projectID string) {
	if s.autoSync == nil || r.URL.Query().Get("background") == "1" {
		return
	}
	if s.autoSync.Touch(projectID) {
		s.autoSync.mu.Lock()
		parent := s.autoSync.rootCtx
		s.autoSync.mu.Unlock()
		if parent == nil {
			parent = context.Background()
		}
		s.dispatchAsyncAutoSync(parent, projectID)
	}
}

func (s *Server) dispatchAsyncAutoSync(parent context.Context, projectID string) {
	if s.autoSync == nil || !s.autoSync.TryStart(projectID) {
		return
	}
	s.autoSync.wg.Add(1)
	go func() {
		defer s.autoSync.wg.Done()
		defer s.autoSync.Finish(projectID)
		if !s.autoSync.AcquireSlot(parent) {
			return
		}
		defer s.autoSync.ReleaseSlot()
		cfg, ok := s.projectGitHubConfig(parent, projectID)
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(parent, 45*time.Second)
		defer cancel()
		_, err := s.syncGitHubAll(ctx, syncProjectCtx{projectID: projectID, cfg: cfg, actorID: "auto-sync"})
		if err != nil {
			s.autoSync.RecordError(projectID, err)
		}
	}()
}

func (s *Server) handleGetSyncStatus(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	// Never calls Touch() so polling sync-status cannot keep an IDLE project alive.
	writeJSON(w, http.StatusOK, s.autoSync.Status(projectID))
}
