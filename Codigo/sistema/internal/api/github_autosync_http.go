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
	"time"

	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
)

var errGitHubTokenDecrypt = errors.New("failed to decrypt github integration token")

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

// autoSyncSuccessInput groups parameters for RecordSuccess (R15).
type autoSyncSuccessInput struct {
	changed     bool
	fingerprint string
	etags       map[string]string
	repoKey     string
}

func defaultAutoSyncConfig() autoSyncConfig {
	return autoSyncConfig{
		Now: func() time.Time { return time.Now().UTC() },
		FastInterval: 30 * time.Second, MidInterval: 5 * time.Minute, SlowInterval: 10 * time.Minute,
		IdleTimeout: 30 * time.Minute, ManualCooldown: 10 * time.Second, TickInterval: 10 * time.Second,
		ErrorBackoffBase: 1 * time.Minute, MaxAuthFailures: 3, MaxConcurrent: 4,
	}
}

func durOr(v, def time.Duration) time.Duration {
	if v <= 0 {
		return def
	}
	return v
}

func intOr(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

func normalizeAutoSyncConfig(cfg autoSyncConfig) autoSyncConfig {
	def := defaultAutoSyncConfig()
	if cfg.Now == nil {
		cfg.Now = def.Now
	}
	cfg.FastInterval, cfg.MidInterval = durOr(cfg.FastInterval, def.FastInterval), durOr(cfg.MidInterval, def.MidInterval)
	cfg.SlowInterval, cfg.IdleTimeout = durOr(cfg.SlowInterval, def.SlowInterval), durOr(cfg.IdleTimeout, def.IdleTimeout)
	cfg.ManualCooldown, cfg.TickInterval = durOr(cfg.ManualCooldown, def.ManualCooldown), durOr(cfg.TickInterval, def.TickInterval)
	cfg.ErrorBackoffBase = durOr(cfg.ErrorBackoffBase, def.ErrorBackoffBase)
	cfg.MaxAuthFailures, cfg.MaxConcurrent = intOr(cfg.MaxAuthFailures, def.MaxAuthFailures), intOr(cfg.MaxConcurrent, def.MaxConcurrent)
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

func (s *Server) decryptIntegrationToken(enc string) (string, error) {
	if strings.TrimSpace(enc) == "" {
		return "", errGitHubTokenDecrypt
	}
	token, err := s.sealer.Decrypt(enc)
	if err != nil || strings.TrimSpace(token) == "" {
		return "", errGitHubTokenDecrypt
	}
	return token, nil
}

func sanitizeSyncError(err error) string {
	if errors.Is(err, errGitHubTokenDecrypt) {
		return "Não foi possível ler o token GitHub do projeto. Reconecte o GitHub em Meu Perfil ou verifique SECRETS_ENCRYPTION_KEY."
	}
	var he *githubsync.HTTPError
	if errors.As(err, &he) {
		return sanitizeGitHubHTTPError(he)
	}
	return "Não foi possível sincronizar com o GitHub."
}

func sanitizeGitHubHTTPError(he *githubsync.HTTPError) string {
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

func (s *Server) dispatchDueAutoSyncs(ctx context.Context) {
	for _, pid := range s.autoSync.DueProjects() {
		s.dispatchAsyncAutoSync(ctx, pid)
	}
}

func (s *Server) runAutoSyncLoop(ctx context.Context) {
	defer s.autoSync.wg.Done()
	ticker := time.NewTicker(s.autoSync.cfg.TickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.dispatchDueAutoSyncs(ctx)
		}
	}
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
	go s.runAutoSyncLoop(ctx)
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
	if !s.autoSync.Touch(projectID) {
		return
	}
	s.autoSync.mu.Lock()
	parent := s.autoSync.rootCtx
	s.autoSync.mu.Unlock()
	if parent == nil {
		parent = context.Background()
	}
	s.dispatchAsyncAutoSync(parent, projectID)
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
		if _, err := s.syncGitHubAll(ctx, syncProjectCtx{projectID: projectID, cfg: cfg, actorID: "auto-sync"}); err != nil {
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
	writeJSON(w, http.StatusOK, s.autoSync.Status(projectID))
}
