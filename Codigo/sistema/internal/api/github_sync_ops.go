package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

func validateGitHubConfigRef(req githubConfigReq) error {
	return githubsync.ValidateRepoRef(githubsync.RepoRef{Owner: req.RepoOwner, Name: req.RepoName})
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

func (s *Server) syncPRs(ctx context.Context, ghParams githubsync.FetchParams, taskByKey map[string]string) (int, error) {
	prPage, err := s.ghSyncer.FetchPullRequests(ctx, ghParams, githubsync.PageOptions{Page: 1, PerPage: 30, EnrichDetails: true})
	if err != nil {
		return 0, nil
	}
	out := make([]StoredPullRequest, 0, len(prPage.Items))
	for _, pr := range prPage.Items {
		out = append(out, StoredPullRequest{PullRequestRecord: pr, TaskID: lookupLinkedTaskID(taskByKey, pr.LinkedIssueNumber)})
	}
	if s.pg != nil {
		ep, ok := s.pg.(githubEntitiesPersister)
		if !ok {
			return 0, errors.New("github entities persistence unavailable")
		}
		return s.persistPRRows(ctx, ep, prPersistBatch{projectID: ghParams.ProjectID, prs: out})
	}
	s.store.mu.Lock()
	s.store.pullRequests[ghParams.ProjectID] = out
	s.store.syncCursors[ghParams.ProjectID+":pulls"] = prPage.RateLimit
	s.store.mu.Unlock()
	return len(out), nil
}

type prPersistBatch struct {
	projectID string
	prs       []StoredPullRequest
}

func (s *Server) persistPRRows(ctx context.Context, ep githubEntitiesPersister, batch prPersistBatch) (int, error) {
	saved := 0
	for _, pr := range batch.prs {
		if err := ep.UpsertGitHubPullRequest(ctx, storage.GitHubPRRecord{
			ID: newUUIDv4(), ProjectID: batch.projectID, Number: pr.Number, Title: pr.Title,
			State: pr.State, AuthorLogin: pr.AuthorLogin, Reviewers: pr.Reviewers,
			MergedByLogin: pr.MergedByLogin, LinkedIssueNumber: pr.LinkedIssueNumber,
			TaskID: pr.TaskID, HTMLURL: pr.HTMLURL, CreatedAt: pr.CreatedAt,
			UpdatedAt: pr.UpdatedAt, MergedAt: pr.MergedAt,
		}); err != nil {
			return saved, err
		}
		saved++
	}
	return saved, nil
}

func (s *Server) pickSyncBranches(ctx context.Context, ghParams githubsync.FetchParams) []string {
	bList, _, err := s.ghSyncer.FetchBranches(ctx, ghParams)
	if err == nil && len(bList) > 0 {
		return bList[:min(len(bList), 3)]
	}
	return []string{""}
}

func (s *Server) syncCommits(ctx context.Context, ghParams githubsync.FetchParams, taskByKey map[string]string) (int, error) {
	seen := make(map[string]struct{})
	out := make([]StoredCommit, 0)
	for _, br := range s.pickSyncBranches(ctx, ghParams) {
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
		return 0, nil
	}
	if s.pg != nil {
		ep, ok := s.pg.(githubEntitiesPersister)
		if !ok {
			return 0, errors.New("github entities persistence unavailable")
		}
		return s.persistCommitRows(ctx, ep, commitPersistBatch{projectID: ghParams.ProjectID, commits: out})
	}
	s.store.mu.Lock()
	s.store.commits[ghParams.ProjectID] = out
	s.store.mu.Unlock()
	return len(out), nil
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

func (s *Server) persistCommitRows(ctx context.Context, ep githubEntitiesPersister, batch commitPersistBatch) (int, error) {
	saved := 0
	for _, cm := range batch.commits {
		if err := ep.UpsertGitHubCommit(ctx, storage.GitHubCommitRecord{
			ProjectID: batch.projectID, SHA: cm.SHA, AuthorLogin: cm.AuthorLogin,
			MessageSanitized: cm.MessageSanitized, Branch: cm.Branch,
			TaskID: cm.TaskID, CommittedAt: cm.CommittedAt, HTMLURL: cm.HTMLURL,
		}); err != nil {
			return saved, err
		}
		saved++
	}
	return saved, nil
}

type ciRunPersistBatch struct {
	ep        githubEntitiesPersister
	projectID string
	runs      []githubsync.CIRunRecord
}

func (s *Server) persistCIRunRows(ctx context.Context, batch ciRunPersistBatch) (int, error) {
	saved := 0
	for _, run := range batch.runs {
		cleanWF := sanitizePlainWorkflowName(run.WorkflowName)
		if err := batch.ep.UpsertCIRun(ctx, storage.CIRunStorageRecord{
			ID: newUUIDv4(), ProjectID: batch.projectID, RunID: run.RunID,
			PRNumber: run.PRNumber, WorkflowName: cleanWF,
			Conclusion: run.Conclusion, Attempt: run.Attempt,
			HTMLURL: run.HTMLURL, StartedAt: run.StartedAt, CompletedAt: run.CompletedAt,
		}); err != nil {
			return saved, err
		}
		saved++
	}
	return saved, nil
}

func (s *Server) syncCIRuns(ctx context.Context, ghParams githubsync.FetchParams) (int, error) {
	ciPage, err := s.ghSyncer.FetchCIRuns(ctx, ghParams, githubsync.PageOptions{Page: 1, PerPage: 30})
	if err != nil {
		return 0, nil
	}
	if s.pg != nil {
		ep, ok := s.pg.(githubEntitiesPersister)
		if !ok {
			return 0, errors.New("github entities persistence unavailable")
		}
		return s.persistCIRunRows(ctx, ciRunPersistBatch{ep: ep, projectID: ghParams.ProjectID, runs: ciPage.Items})
	}
	s.store.mu.Lock()
	s.store.ciRuns[ghParams.ProjectID] = ciPage.Items
	s.store.syncCursors[ghParams.ProjectID+":actions"] = ciPage.RateLimit
	s.store.mu.Unlock()
	return len(ciPage.Items), nil
}

func isValidProjectCRev(cRev float64) bool {
	return cRev >= githubsync.MinCRev && cRev <= githubsync.MaxCRev
}

func (s *Server) resolveProjectCRevByID(ctx context.Context, projectID string) (float64, bool) {
	pg, ok := s.pg.(projectByIDPersister)
	if !ok {
		return 0, false
	}
	p, err := pg.GetProject(ctx, projectID)
	return p.CRev, err == nil && isValidProjectCRev(p.CRev)
}

func (s *Server) resolveProjectCRevPG(ctx context.Context, projectID string) float64 {
	if cRev, ok := s.resolveProjectCRevByID(ctx, projectID); ok {
		return cRev
	}
	rf, ok := s.pg.(activeRepoFinder)
	if !ok {
		return domain.DefaultCRev
	}
	rec, err := s.pg.GetGitHubIntegration(ctx, projectID)
	if err != nil || rec.RepoOwner == "" || rec.RepoName == "" {
		return domain.DefaultCRev
	}
	if p, pErr := rf.FindActiveProjectByRepo(ctx, rec.RepoOwner, rec.RepoName); pErr == nil && p.ID == projectID && isValidProjectCRev(p.CRev) {
		return p.CRev
	}
	return domain.DefaultCRev
}

func (s *Server) resolveProjectCRev(ctx context.Context, projectID string) float64 {
	if s.pg != nil {
		return s.resolveProjectCRevPG(ctx, projectID)
	}
	s.store.mu.RLock()
	p, ok := s.store.projects[projectID]
	s.store.mu.RUnlock()
	if ok && isValidProjectCRev(p.CRev) {
		return p.CRev
	}
	return domain.DefaultCRev
}

func (s *Server) syncDerivedEntities(ctx context.Context, ghParams githubsync.FetchParams, tasks []domain.Task) (githubSyncSummary, error) {
	taskByKey := buildTaskKeyMap(tasks)
	prs, err := s.syncPRs(ctx, ghParams, taskByKey)
	if err != nil {
		return githubSyncSummary{}, err
	}
	commits, err := s.syncCommits(ctx, ghParams, taskByKey)
	if err != nil {
		return githubSyncSummary{}, err
	}
	runs, err := s.syncCIRuns(ctx, ghParams)
	if err != nil {
		return githubSyncSummary{}, err
	}
	return githubSyncSummary{SyncedTasks: len(tasks), SyncedPRs: prs, SyncedCommits: commits, SyncedCIRuns: runs}, nil
}

type syncFinishInput struct {
	sc       syncProjectCtx
	ghParams githubsync.FetchParams
	tasks    []domain.Task
	repoKey  string
	newETag  string
}

func (s *Server) syncGitHubAll(ctx context.Context, sc syncProjectCtx) (githubSyncSummary, error) {
	token, err := s.decryptIntegrationToken(sc.cfg.AccessTokenEnc)
	if err != nil {
		return githubSyncSummary{}, err
	}
	repoKey := sc.cfg.RepoOwner + "/" + sc.cfg.RepoName
	ghParams := githubsync.FetchParams{ProjectID: sc.projectID, Repo: githubsync.RepoRef{Owner: sc.cfg.RepoOwner, Name: sc.cfg.RepoName}, Token: token, CRev: s.resolveProjectCRev(ctx, sc.projectID)}
	prevETag := ""
	if s.autoSync != nil {
		prevETag = s.autoSync.GetETag(sc.projectID, repoKey, "issues")
	}
	tasks, newETag, notModified, err := s.ghSyncer.FetchTasksWithETag(ctx, ghParams, prevETag)
	if err != nil {
		return githubSyncSummary{}, err
	}
	fin := syncFinishInput{sc: sc, ghParams: ghParams, tasks: tasks, repoKey: repoKey, newETag: newETag}
	if notModified {
		return s.finishNotModifiedSync(ctx, fin)
	}
	return s.finishModifiedSync(ctx, fin)
}

func (s *Server) finishNotModifiedSync(ctx context.Context, in syncFinishInput) (githubSyncSummary, error) {
	existingTasks, err := s.loadProjectTasks(ctx, in.ghParams.ProjectID)
	if err != nil {
		return githubSyncSummary{}, err
	}
	sum, err := s.syncDerivedEntities(ctx, in.ghParams, existingTasks)
	if err != nil {
		return sum, err
	}
	if s.autoSync != nil {
		s.autoSync.RecordSuccess(in.ghParams.ProjectID, autoSyncSuccessInput{changed: false, fingerprint: s.autoSync.LastFingerprint(in.ghParams.ProjectID), etags: map[string]string{"issues": in.newETag}, repoKey: in.repoKey})
	}
	return sum, nil
}

func (s *Server) finishModifiedSync(ctx context.Context, in syncFinishInput) (githubSyncSummary, error) {
	if err := s.persistSyncedTasks(ctx, in.sc, in.tasks); err != nil {
		return githubSyncSummary{}, err
	}
	sum, err := s.syncDerivedEntities(ctx, in.ghParams, in.tasks)
	if err != nil {
		return sum, err
	}
	if s.autoSync != nil {
		fp := computeTasksFingerprint(in.tasks)
		s.autoSync.RecordSuccess(in.sc.projectID, autoSyncSuccessInput{changed: fp != s.autoSync.LastFingerprint(in.sc.projectID), fingerprint: fp, etags: map[string]string{"issues": in.newETag}, repoKey: in.repoKey})
	}
	var rawCollabs []githubCollaboratorAPIItem
	path := "/repos/" + in.sc.cfg.RepoOwner + "/" + in.sc.cfg.RepoName + "/collaborators?per_page=100"
	if status, cErr := s.githubAPIGet(ctx, ghGetReq{token: in.ghParams.Token, path: path, dst: &rawCollabs}); cErr == nil && status == http.StatusOK && len(rawCollabs) > 0 {
		s.reconcileGitHubCollaborators(ctx, ghReconcileReq{projectID: in.sc.projectID, actorID: actorOrDefault(in.sc.actorID), raw: rawCollabs})
	}
	return sum, nil
}

func actorOrDefault(actorID string) string {
	if actorID == "" {
		return "github-sync"
	}
	return actorID
}
