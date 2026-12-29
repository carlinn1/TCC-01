package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/crypto"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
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
	if err := githubsync.ValidateRepoRef(githubsync.RepoRef{Owner: req.RepoOwner, Name: req.RepoName}); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.saveGitHubConfig(w, projectID, req)
}

func (s *Server) saveGitHubConfig(w http.ResponseWriter, projectID string, req githubConfigReq) {
	tokEnc, err := s.sealer.Encrypt(req.AccessToken)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to encrypt access token")
		return
	}
	secEnc, err := s.sealer.Encrypt(req.WebhookSecret)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to encrypt webhook secret")
		return
	}
	s.store.mu.Lock()
	s.store.github[projectID] = storedGitHubIntegration{
		RepoOwner: req.RepoOwner, RepoName: req.RepoName,
		AccessTokenEnc: tokEnc, WebhookSecretEnc: secEnc, SyncStatus: "PENDING",
	}
	s.store.mu.Unlock()
	if s.autoSync != nil {
		s.autoSync.ResetForConfigChange(projectID)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"project_id": projectID, "repo_owner": req.RepoOwner, "repo_name": req.RepoName,
		"has_token": tokEnc != "", "has_webhook_secret": secEnc != "", "sync_status": "PENDING",
	})
}

type syncProjectCtx struct {
	projectID string
	cfg       storedGitHubIntegration
	actorID   string
}

func (s *Server) preserveCalibratedEstimates(ctx context.Context, projectID string, tasks []domain.Task) ([]domain.Task, error) {
	existing := make(map[string]domain.Task)
	if s.pg != nil {
		rows, err := s.pg.ListTasks(ctx, projectID)
		if err != nil {
			return nil, err
		}
		for _, t := range rows {
			existing[t.ID] = t
		}
	}
	s.store.mu.RLock()
	for _, t := range s.store.tasks[projectID] {
		if _, ok := existing[t.ID]; !ok {
			existing[t.ID] = t
		}
	}
	s.store.mu.RUnlock()
	for i := range tasks {
		if prev, ok := existing[tasks[i].ID]; ok && !prev.NeedsEstimate {
			tasks[i].TO, tasks[i].TM, tasks[i].TP, tasks[i].NeedsEstimate = prev.TO, prev.TM, prev.TP, false
		}
	}
	return tasks, nil
}

func (s *Server) persistSyncedTasks(ctx context.Context, sc syncProjectCtx, tasks []domain.Task) error {
	var err error
	tasks, err = s.preserveCalibratedEstimates(ctx, sc.projectID, tasks)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	s.store.mu.Lock()
	s.store.tasks[sc.projectID] = tasks
	sc.cfg.LastSyncAt = &now
	sc.cfg.SyncStatus = "SYNCED"
	s.store.github[sc.projectID] = sc.cfg
	s.store.mu.Unlock()
	if s.pg == nil {
		return nil
	}
	for _, t := range tasks {
		if err := s.pg.UpsertTask(ctx, t); err != nil {
			return err
		}
	}
	meta, _ := json.Marshal(map[string]any{"repo": sc.cfg.RepoOwner + "/" + sc.cfg.RepoName, "synced_tasks": len(tasks), "source": "github_sync"})
	_ = s.pg.InsertProjectEvent(ctx, storage.ProjectEventRecord{
		ID: newUUIDv4(), ProjectID: sc.projectID, DeliveryID: fmt.Sprintf("sync-%d", now.UnixNano()),
		EventType: "github.sync", PayloadMeta: string(meta), ObservedAt: now,
	})
	if sc.actorID != "" {
		_ = s.pg.InsertAuditLog(ctx, sc.projectID, sc.actorID, "GITHUB_SYNC", string(meta))
	}
	return nil
}

func buildTaskKeyMap(tasks []domain.Task) map[string]string {
	m := make(map[string]string, len(tasks))
	for _, t := range tasks {
		m[t.ExternalKey] = t.ID
	}
	return m
}

func lookupLinkedTaskID(taskByKey map[string]string, issueNum *int) string {
	if issueNum == nil {
		return ""
	}
	return taskByKey[fmt.Sprintf("#%d", *issueNum)]
}

func (s *Server) syncPRs(ctx context.Context, ghParams githubsync.FetchParams, taskByKey map[string]string) int {
	prPage, err := s.ghSyncer.FetchPullRequests(ctx, ghParams, githubsync.PageOptions{Page: 1, PerPage: 30, EnrichDetails: true})
	if err != nil {
		return 0
	}
	out := make([]StoredPullRequest, 0, len(prPage.Items))
	for _, pr := range prPage.Items {
		out = append(out, StoredPullRequest{PullRequestRecord: pr, TaskID: lookupLinkedTaskID(taskByKey, pr.LinkedIssueNumber)})
	}
	s.store.mu.Lock()
	s.store.pullRequests[ghParams.ProjectID] = out
	s.store.syncCursors[ghParams.ProjectID+":pulls"] = prPage.RateLimit
	s.store.mu.Unlock()
	if ep, ok := s.pg.(githubEntitiesPersister); ok {
		s.persistPRRows(ctx, ep, prPersistBatch{projectID: ghParams.ProjectID, prs: out})
	}
	return len(out)
}

type prPersistBatch struct {
	projectID string
	prs       []StoredPullRequest
}

func (s *Server) persistPRRows(ctx context.Context, ep githubEntitiesPersister, batch prPersistBatch) {
	for _, pr := range batch.prs {
		_ = ep.UpsertGitHubPullRequest(ctx, storage.GitHubPRRecord{
			ID: newUUIDv4(), ProjectID: batch.projectID, Number: pr.Number, Title: pr.Title,
			State: pr.State, AuthorLogin: pr.AuthorLogin, Reviewers: pr.Reviewers,
			MergedByLogin: pr.MergedByLogin, LinkedIssueNumber: pr.LinkedIssueNumber,
			TaskID: pr.TaskID, HTMLURL: pr.HTMLURL, CreatedAt: pr.CreatedAt,
			UpdatedAt: pr.UpdatedAt, MergedAt: pr.MergedAt,
		})
	}
}

func (s *Server) syncCommits(ctx context.Context, ghParams githubsync.FetchParams, taskByKey map[string]string) int {
	branches := []string{""}
	if bList, _, err := s.ghSyncer.FetchBranches(ctx, ghParams); err == nil && len(bList) > 0 {
		branches = bList[:min(len(bList), 3)]
	}
	seen := make(map[string]struct{})
	out := make([]StoredCommit, 0)
	for _, br := range branches {
		cmPage, err := s.ghSyncer.FetchCommitsByBranch(ctx, ghParams, githubsync.PageOptions{Branch: br, Page: 1, PerPage: 30})
		if err != nil {
			continue
		}
		out = appendUniqueCommits(out, cmPage.Items, commitDedupCtx{seen: seen, taskByKey: taskByKey})
		if cmPage.RateLimit.Remaining >= 0 && cmPage.RateLimit.Remaining < 15 {
			break
		}
	}
	if len(out) == 0 {
		return 0
	}
	s.store.mu.Lock()
	s.store.commits[ghParams.ProjectID] = out
	s.store.mu.Unlock()
	if ep, ok := s.pg.(githubEntitiesPersister); ok {
		s.persistCommitRows(ctx, ep, commitPersistBatch{projectID: ghParams.ProjectID, commits: out})
	}
	return len(out)
}

type commitDedupCtx struct {
	seen      map[string]struct{}
	taskByKey map[string]string
}

type commitPersistBatch struct {
	projectID string
	commits   []StoredCommit
}

func appendUniqueCommits(dst []StoredCommit, items []githubsync.CommitRecord, dc commitDedupCtx) []StoredCommit {
	for _, cm := range items {
		if _, dup := dc.seen[cm.SHA]; dup {
			continue
		}
		dc.seen[cm.SHA] = struct{}{}
		dst = append(dst, StoredCommit{CommitRecord: cm, TaskID: lookupLinkedTaskID(dc.taskByKey, cm.LinkedIssueNumber)})
	}
	return dst
}

func (s *Server) persistCommitRows(ctx context.Context, ep githubEntitiesPersister, batch commitPersistBatch) {
	for _, cm := range batch.commits {
		_ = ep.UpsertGitHubCommit(ctx, storage.GitHubCommitRecord{
			ProjectID: batch.projectID, SHA: cm.SHA, AuthorLogin: cm.AuthorLogin,
			MessageSanitized: cm.MessageSanitized, Branch: cm.Branch,
			TaskID: cm.TaskID, CommittedAt: cm.CommittedAt, HTMLURL: cm.HTMLURL,
		})
	}
}

func (s *Server) syncCIRuns(ctx context.Context, ghParams githubsync.FetchParams) int {
	ciPage, err := s.ghSyncer.FetchCIRuns(ctx, ghParams, githubsync.PageOptions{Page: 1, PerPage: 30})
	if err != nil {
		return 0
	}
	s.store.mu.Lock()
	s.store.ciRuns[ghParams.ProjectID] = ciPage.Items
	s.store.syncCursors[ghParams.ProjectID+":actions"] = ciPage.RateLimit
	s.store.mu.Unlock()
	if ep, ok := s.pg.(githubEntitiesPersister); ok {
		for _, run := range ciPage.Items {
			_ = ep.UpsertCIRun(ctx, storage.CIRunStorageRecord{
				ID: newUUIDv4(), ProjectID: ghParams.ProjectID, RunID: run.RunID,
				PRNumber: run.PRNumber, WorkflowName: run.WorkflowName,
				Conclusion: run.Conclusion, Attempt: run.Attempt,
				HTMLURL: run.HTMLURL, StartedAt: run.StartedAt, CompletedAt: run.CompletedAt,
			})
		}
	}
	return len(ciPage.Items)
}

type projectByIDGetter interface {
	GetProject(ctx context.Context, projectID string) (domain.Project, error)
}

func isValidProjectCRev(cRev float64) bool {
	return cRev >= githubsync.MinCRev && cRev <= githubsync.MaxCRev
}

func (s *Server) resolveProjectCRev(ctx context.Context, projectID string) float64 {
	if s.pg != nil {
		if pg, ok := s.pg.(projectByIDGetter); ok {
			if p, err := pg.GetProject(ctx, projectID); err == nil && isValidProjectCRev(p.CRev) {
				return p.CRev
			}
		}
		if rf, ok := s.pg.(activeRepoFinder); ok {
			if rec, err := s.pg.GetGitHubIntegration(ctx, projectID); err == nil && rec.RepoOwner != "" && rec.RepoName != "" {
				if p, pErr := rf.FindActiveProjectByRepo(ctx, rec.RepoOwner, rec.RepoName); pErr == nil && p.ID == projectID && isValidProjectCRev(p.CRev) {
					return p.CRev
				}
			}
		}
	}
	s.store.mu.RLock()
	p, ok := s.store.projects[projectID]
	s.store.mu.RUnlock()
	if ok && isValidProjectCRev(p.CRev) {
		return p.CRev
	}
	return domain.DefaultCRev
}

func (s *Server) syncGitHubAll(ctx context.Context, sc syncProjectCtx) (githubSyncSummary, error) {
	token, _ := s.sealer.Decrypt(sc.cfg.AccessTokenEnc)
	repoKey := sc.cfg.RepoOwner + "/" + sc.cfg.RepoName
	ghParams := githubsync.FetchParams{
		ProjectID: sc.projectID,
		Repo:      githubsync.RepoRef{Owner: sc.cfg.RepoOwner, Name: sc.cfg.RepoName},
		Token:     token,
		CRev:      s.resolveProjectCRev(ctx, sc.projectID),
	}
	prevETag := ""
	if s.autoSync != nil {
		prevETag = s.autoSync.GetETag(sc.projectID, repoKey, "issues")
	}
	tasks, newETag, notModified, err := s.ghSyncer.FetchTasksWithETag(ctx, ghParams, prevETag)
	if err != nil {
		return githubSyncSummary{}, err
	}
	var sum githubSyncSummary
	// Not-modified branch keeps previous fingerprint intact and loads PG16 tasks if available (GF-03).
	if notModified {
		var existingTasks []domain.Task
		if s.pg != nil {
			if rows, pgErr := s.pg.ListTasks(ctx, sc.projectID); pgErr == nil {
				existingTasks = rows
			}
		}
		if len(existingTasks) == 0 {
			s.store.mu.RLock()
			existingTasks = s.store.tasks[sc.projectID]
			s.store.mu.RUnlock()
		}
		taskByKey := buildTaskKeyMap(existingTasks)
		sum = githubSyncSummary{
			SyncedTasks:   len(existingTasks),
			SyncedPRs:     s.syncPRs(ctx, ghParams, taskByKey),
			SyncedCommits: s.syncCommits(ctx, ghParams, taskByKey),
			SyncedCIRuns:  s.syncCIRuns(ctx, ghParams),
		}
		if s.autoSync != nil {
			s.autoSync.RecordSuccess(sc.projectID, false, s.autoSync.LastFingerprint(sc.projectID), map[string]string{"issues": newETag}, repoKey)
		}
		return sum, nil
	}
	if err := s.persistSyncedTasks(ctx, sc, tasks); err != nil {
		return githubSyncSummary{}, err
	}
	taskByKey := buildTaskKeyMap(tasks)
	sum = githubSyncSummary{
		SyncedTasks:   len(tasks),
		SyncedPRs:     s.syncPRs(ctx, ghParams, taskByKey),
		SyncedCommits: s.syncCommits(ctx, ghParams, taskByKey),
		SyncedCIRuns:  s.syncCIRuns(ctx, ghParams),
	}
	if s.autoSync != nil {
		fp := computeTasksFingerprint(tasks)
		changed := fp != s.autoSync.LastFingerprint(sc.projectID)
		s.autoSync.RecordSuccess(sc.projectID, changed, fp, map[string]string{"issues": newETag}, repoKey)
	}
	var rawCollabs []githubCollaboratorAPIItem
	path := "/repos/" + sc.cfg.RepoOwner + "/" + sc.cfg.RepoName + "/collaborators?per_page=100"
	if status, cErr := s.githubAPIGet(ctx, ghGetReq{token: token, path: path, dst: &rawCollabs}); cErr == nil && status == http.StatusOK && len(rawCollabs) > 0 {
		s.reconcileGitHubCollaborators(ctx, ghReconcileReq{projectID: sc.projectID, actorID: actorOrDefault(sc.actorID), raw: rawCollabs})
	}
	return sum, nil
}

func actorOrDefault(actorID string) string {
	if actorID == "" {
		return "github-sync"
	}
	return actorID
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
	if s.autoSync != nil {
		if waitSec := s.autoSync.CheckManualCooldown(projectID); waitSec > 0 {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{
				"error":               "cooldown",
				"message":             fmt.Sprintf("Aguarde %ds antes de sincronizar novamente.", waitSec),
				"retry_after_seconds": waitSec,
			})
			return
		}
		if !s.autoSync.TryStart(projectID) {
			writeJSON(w, http.StatusAccepted, map[string]any{
				"sync_status": "SYNCING",
				"message":     "Sincronização já em andamento.",
			})
			return
		}
		defer s.autoSync.Finish(projectID)
		if !s.autoSync.AcquireSlot(r.Context()) {
			writeJSON(w, http.StatusAccepted, map[string]any{
				"sync_status": "SYNCING",
				"message":     "Sincronização aguardando slot disponível.",
			})
			return
		}
		defer s.autoSync.ReleaseSlot()
	}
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
