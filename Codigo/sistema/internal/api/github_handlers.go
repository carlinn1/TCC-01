package api

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/crypto"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

type githubConfigReq struct {
	RepoOwner     string `json:"repo_owner"`
	RepoName      string `json:"repo_name"`
	AccessToken   string `json:"access_token"`
	WebhookSecret string `json:"webhook_secret"`
}

type storedGitHubIntegration struct {
	RepoOwner        string
	RepoName         string
	AccessTokenEnc   string
	WebhookSecretEnc string
	LastSyncAt       *time.Time
	SyncStatus       string
}

type githubSyncSummary struct {
	SyncedTasks   int `json:"synced_tasks"`
	SyncedPRs     int `json:"synced_prs"`
	SyncedCommits int `json:"synced_commits"`
	SyncedCIRuns  int `json:"synced_ci_runs"`
}

type githubConfigSaveInput struct {
	projectID string
	req       githubConfigReq
}

func (s *Server) handleConfigureGitHub(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	if role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub); err != nil || role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "only project MANAGER can configure GitHub integration")
		return
	}
	var req githubConfigReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid github config payload")
		return
	}
	if err := validateGitHubConfigRef(req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.saveGitHubConfig(w, r.Context(), githubConfigSaveInput{projectID: projectID, req: req})
}

func (s *Server) encryptGitHubSecrets(req githubConfigReq) (string, string, error) {
	tokEnc, err := s.sealer.Encrypt(req.AccessToken)
	if err != nil {
		return "", "", fmt.Errorf("failed to encrypt access token")
	}
	secEnc, err := s.sealer.Encrypt(req.WebhookSecret)
	if err != nil {
		return "", "", fmt.Errorf("failed to encrypt webhook secret")
	}
	return tokEnc, secEnc, nil
}

func (s *Server) saveGitHubConfig(w http.ResponseWriter, ctx context.Context, in githubConfigSaveInput) {
	tokEnc, secEnc, err := s.encryptGitHubSecrets(in.req)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.pg != nil {
		if err := s.pg.UpsertGitHubIntegration(ctx, storage.GitHubIntegrationRecord{
			ProjectID: in.projectID, RepoOwner: in.req.RepoOwner, RepoName: in.req.RepoName,
			AccessTokenEnc: tokEnc, WebhookSecretEnc: secEnc, SyncStatus: "PENDING",
		}); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to persist github integration")
			return
		}
	} else {
		s.store.mu.Lock()
		s.store.github[in.projectID] = storedGitHubIntegration{
			RepoOwner: in.req.RepoOwner, RepoName: in.req.RepoName,
			AccessTokenEnc: tokEnc, WebhookSecretEnc: secEnc, SyncStatus: "PENDING",
		}
		s.store.mu.Unlock()
	}
	if s.autoSync != nil {
		s.autoSync.ResetForConfigChange(in.projectID)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"project_id": in.projectID, "repo_owner": in.req.RepoOwner, "repo_name": in.req.RepoName,
		"has_token": tokEnc != "", "has_webhook_secret": secEnc != "", "sync_status": "PENDING",
	})
}

type syncProjectCtx struct {
	projectID string
	cfg       storedGitHubIntegration
	actorID   string
}

func (s *Server) preserveCalibratedEstimates(ctx context.Context, projectID string, tasks []domain.Task) ([]domain.Task, error) {
	rows, err := s.loadProjectTasks(ctx, projectID)
	if err != nil {
		return nil, err
	}
	existing := make(map[string]domain.Task, len(rows))
	for _, t := range rows {
		existing[t.ID] = t
	}
	for i := range tasks {
		if prev, ok := existing[tasks[i].ID]; ok && !prev.NeedsEstimate {
			tasks[i].TO, tasks[i].TM, tasks[i].TP, tasks[i].NeedsEstimate = prev.TO, prev.TM, prev.TP, false
		}
	}
	return tasks, nil
}

type syncedTasksBatch struct {
	sc    syncProjectCtx
	tasks []domain.Task
	now   time.Time
}

func (s *Server) persistSyncedTasks(ctx context.Context, sc syncProjectCtx, tasks []domain.Task) error {
	var err error
	tasks, err = s.preserveCalibratedEstimates(ctx, sc.projectID, tasks)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if s.pg == nil {
		s.persistSyncedTasksMemory(sc, tasks, now)
		return nil
	}
	return s.persistSyncedTasksPG(ctx, syncedTasksBatch{sc: sc, tasks: tasks, now: now})
}

func (s *Server) persistSyncedTasksMemory(sc syncProjectCtx, tasks []domain.Task, now time.Time) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	s.store.tasks[sc.projectID] = tasks
	if p, ok := s.store.projects[sc.projectID]; ok && len(tasks) > 0 {
		p.StateVersion++
		s.store.projects[sc.projectID] = p
	}
	sc.cfg.LastSyncAt = &now
	sc.cfg.SyncStatus = "SYNCED"
	s.store.github[sc.projectID] = sc.cfg
}

func (s *Server) persistSyncedTasksPG(ctx context.Context, b syncedTasksBatch) error {
	for _, t := range b.tasks {
		if err := s.pg.UpsertTask(ctx, t); err != nil {
			return err
		}
	}
	if err := s.pg.UpsertGitHubIntegration(ctx, storage.GitHubIntegrationRecord{
		ProjectID: b.sc.projectID, RepoOwner: b.sc.cfg.RepoOwner, RepoName: b.sc.cfg.RepoName,
		AccessTokenEnc: b.sc.cfg.AccessTokenEnc, WebhookSecretEnc: b.sc.cfg.WebhookSecretEnc, SyncStatus: "SYNCED",
	}); err != nil {
		return err
	}
	meta := marshalCanonicalMeta(map[string]any{"repo": b.sc.cfg.RepoOwner + "/" + b.sc.cfg.RepoName, "synced_tasks": len(b.tasks), "source": "github_sync"})
	if err := s.pg.InsertProjectEvent(ctx, storage.ProjectEventRecord{
		ID: newUUIDv4(), ProjectID: b.sc.projectID, DeliveryID: "sync-" + newUUIDv4(),
		EventType: "github.sync", PayloadMeta: meta, ObservedAt: b.now,
	}); err != nil {
		return err
	}
	if len(b.tasks) > 0 {
		if err := s.bumpStateVersion(ctx, b.sc.projectID); err != nil {
			return err
		}
	}
	if b.sc.actorID == "" {
		return nil
	}
	return s.pg.InsertAuditLog(ctx, storage.AuditLogInput{ProjectID: b.sc.projectID, ActorID: b.sc.actorID, ActionType: "GITHUB_SYNC", PayloadCanonical: meta})
}

func (s *Server) acquireManualSyncSlot(w http.ResponseWriter, r *http.Request, projectID string) (func(), bool) {
	if s.autoSync == nil {
		return func() {}, true
	}
	if waitSec := s.autoSync.CheckManualCooldown(projectID); waitSec > 0 {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"error": "cooldown", "message": fmt.Sprintf("Aguarde %ds antes de sincronizar novamente.", waitSec), "retry_after_seconds": waitSec,
		})
		return nil, false
	}
	if !s.autoSync.TryStart(projectID) {
		writeJSON(w, http.StatusAccepted, map[string]any{"sync_status": "SYNCING", "message": "Sincronização já em andamento."})
		return nil, false
	}
	if !s.autoSync.AcquireSlot(r.Context()) {
		s.autoSync.Finish(projectID)
		writeJSON(w, http.StatusAccepted, map[string]any{"sync_status": "SYNCING", "message": "Sincronização aguardando slot disponível."})
		return nil, false
	}
	return func() {
		s.autoSync.ReleaseSlot()
		s.autoSync.Finish(projectID)
	}, true
}

func (s *Server) handleSyncGitHub(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	if role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub); err != nil || role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "only project MANAGER can trigger manual GitHub sync")
		return
	}
	cfg, ok := s.projectGitHubConfig(r.Context(), projectID)
	if !ok {
		writeErr(w, http.StatusBadRequest, "github integration not configured for this project")
		return
	}
	release, ready := s.acquireManualSyncSlot(w, r, projectID)
	if !ready {
		return
	}
	defer release()
	summary, err := s.syncGitHubAll(r.Context(), syncProjectCtx{projectID: projectID, cfg: cfg, actorID: claims.Sub})
	if err != nil {
		if s.autoSync != nil {
			s.autoSync.RecordError(projectID, err)
		}
		writeErr(w, http.StatusBadGateway, sanitizeSyncError(err))
		return
	}
	if s.autoSync != nil {
		s.autoSync.MarkManualCompleted(projectID)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"synced_tasks": summary.SyncedTasks, "synced_prs": summary.SyncedPRs,
		"synced_commits": summary.SyncedCommits, "synced_ci_runs": summary.SyncedCIRuns,
		"sync_status": "SYNCED",
	})
}

func defaultDevSealer() *crypto.Sealer {
	s, _ := crypto.NewSealer([]byte("gdg-dev-local-32-byte-aes256-key"))
	return s
}
