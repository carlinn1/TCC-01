package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
)

func (s *Server) handleGetTaskDetail(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	taskID := r.PathValue("taskID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	task, err := s.findTaskByID(r.Context(), projectID, taskID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load task")
		return
	}
	if task == nil {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	prs, commits, runs, err := s.filterTaskArtifacts(r.Context(), projectID, taskID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load task artifacts")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": task, "pull_requests": prs, "commits": commits, "ci_runs": runs})
}

func (s *Server) findTaskByIDPG(ctx context.Context, projectID, taskID string) (*domain.Task, error) {
	if tg, ok := s.pg.(taskByIDPersister); ok {
		t, err := tg.GetTaskByID(ctx, projectID, taskID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return &t, nil
	}
	rows, err := s.pg.ListTasks(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if rows[i].ID == taskID {
			cp := rows[i]
			return &cp, nil
		}
	}
	return nil, nil
}

func (s *Server) findTaskByID(ctx context.Context, projectID, taskID string) (*domain.Task, error) {
	if s.pg != nil {
		return s.findTaskByIDPG(ctx, projectID, taskID)
	}
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	for i := range s.store.tasks[projectID] {
		if s.store.tasks[projectID][i].ID == taskID {
			cp := s.store.tasks[projectID][i]
			return &cp, nil
		}
	}
	return nil, nil
}

func matchCIRunsForPRs(allRuns []githubsync.CIRunRecord, prNums map[int]struct{}) []githubsync.CIRunRecord {
	runs := make([]githubsync.CIRunRecord, 0)
	for _, run := range allRuns {
		if run.PRNumber == nil {
			continue
		}
		if _, ok := prNums[*run.PRNumber]; ok {
			runs = append(runs, run)
		}
	}
	return runs
}

func (s *Server) filterTaskArtifacts(ctx context.Context, projectID, taskID string) ([]StoredPullRequest, []StoredCommit, []githubsync.CIRunRecord, error) {
	allPRs, allCommits, allRuns, err := s.loadProjectGitHubEntities(ctx, projectID)
	if err != nil {
		return nil, nil, nil, err
	}
	prs := make([]StoredPullRequest, 0)
	prNums := make(map[int]struct{})
	for _, pr := range allPRs {
		if pr.TaskID == taskID {
			prs = append(prs, pr)
			prNums[pr.Number] = struct{}{}
		}
	}
	commits := make([]StoredCommit, 0)
	for _, cm := range allCommits {
		if cm.TaskID == taskID {
			commits = append(commits, cm)
		}
	}
	return prs, commits, matchCIRunsForPRs(allRuns, prNums), nil
}

type updateEstimateReq struct {
	TO float64 `json:"t_o"`
	TM float64 `json:"t_m"`
	TP float64 `json:"t_p"`
}

type taskEstimateInput struct {
	projectID string
	taskID    string
	req       updateEstimateReq
}

func (s *Server) applyTaskEstimate(in taskEstimateInput) *domain.Task {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	for i := range s.store.tasks[in.projectID] {
		if s.store.tasks[in.projectID][i].ID == in.taskID {
			t := &s.store.tasks[in.projectID][i]
			t.TO, t.TM, t.TP, t.NeedsEstimate = in.req.TO, in.req.TM, in.req.TP, false
			cp := *t
			return &cp
		}
	}
	return nil
}

func (s *Server) persistTaskEstimatePG(ctx context.Context, in taskEstimateInput) (*domain.Task, int, string) {
	found, err := s.findTaskByID(ctx, in.projectID, in.taskID)
	if err != nil {
		return nil, http.StatusInternalServerError, "failed to load task"
	}
	if found == nil {
		return nil, http.StatusNotFound, "task not found"
	}
	found.TO, found.TM, found.TP, found.NeedsEstimate = in.req.TO, in.req.TM, in.req.TP, false
	if err := s.pg.UpsertTask(ctx, *found); err != nil {
		return nil, http.StatusInternalServerError, "failed to persist task estimate"
	}
	return found, 0, ""
}

func validEstimateReq(req updateEstimateReq) bool {
	return req.TO > 0 && req.TO <= req.TM && req.TM <= req.TP
}

func (s *Server) handleUpdateTaskEstimate(w http.ResponseWriter, r *http.Request) {
	projectID, taskID := r.PathValue("projectID"), r.PathValue("taskID")
	claims, ok := s.requireProjectRole(w, r, projectRoleCheck{projectID: projectID, allowed: []auth.Role{auth.RoleManager, auth.RoleDeveloper}})
	if !ok {
		return
	}
	var req updateEstimateReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil || !validEstimateReq(req) {
		writeErr(w, http.StatusBadRequest, "PERT estimates must satisfy 0 < t_o <= t_m <= t_p")
		return
	}
	updated, code, msg := s.saveTaskEstimate(r.Context(), taskEstimateInput{projectID: projectID, taskID: taskID, req: req})
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	meta := marshalCanonicalMeta(map[string]any{"task_id": taskID, "t_o": req.TO, "t_m": req.TM, "t_p": req.TP})
	if _, err := s.appendAuditEvent(r.Context(), auditEventInput{projectID: projectID, actorID: claims.Sub, actionType: "TASK_ESTIMATED", payloadCanonical: meta}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to append audit log")
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) saveTaskEstimate(ctx context.Context, in taskEstimateInput) (*domain.Task, int, string) {
	if s.pg != nil {
		return s.persistTaskEstimatePG(ctx, in)
	}
	updated := s.applyTaskEstimate(in)
	if updated == nil {
		return nil, http.StatusNotFound, "task not found"
	}
	return updated, 0, ""
}

func suggestTaskFromPR(projectID string, pr StoredPullRequest) domain.Task {
	st, prog := domain.StatusTodo, 0.0
	if pr.State == "MERGED" {
		st, prog = domain.StatusDone, 1.0
	} else if pr.State == "OPEN_REVIEW" {
		st, prog = domain.StatusInReview, 0.6
	}
	return domain.Task{
		ID: newUUIDv4(), ProjectID: projectID, ExternalKey: fmt.Sprintf("PR#%d", pr.Number),
		TitleSanitized: domain.TruncateCodepoints(pr.Title, domain.MaxTitleCodepoints),
		TO: 1, TM: 2, TP: 4, ProgressC: prog, Status: st, NeedsEstimate: true, GitHubURL: pr.HTMLURL,
	}
}

func (s *Server) persistBootstrappedTasks(ctx context.Context, projectID string, suggestions []domain.Task) error {
	if s.pg == nil {
		s.store.mu.Lock()
		s.store.tasks[projectID] = append(s.store.tasks[projectID], suggestions...)
		s.store.mu.Unlock()
		return nil
	}
	for _, t := range suggestions {
		if err := s.pg.UpsertTask(ctx, t); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) buildBootstrapSuggestions(ctx context.Context, projectID string) ([]domain.Task, error) {
	prs, _, _, err := s.loadProjectGitHubEntities(ctx, projectID)
	if err != nil {
		return nil, err
	}
	existing, err := s.loadProjectTasks(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if len(existing) > 0 {
		return []domain.Task{}, nil
	}
	suggestions := make([]domain.Task, 0, len(prs))
	for _, pr := range prs {
		suggestions = append(suggestions, suggestTaskFromPR(projectID, pr))
	}
	return suggestions, nil
}

func (s *Server) handleBootstrapTasksFromGitHub(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	if role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub); err != nil || role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "only project MANAGER can bootstrap tasks")
		return
	}
	var req struct{ Confirm bool `json:"confirm"` }
	_ = decodeStrictJSON(w, r, MaxRequestBodyBytes, &req)
	suggestions, err := s.buildBootstrapSuggestions(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load bootstrap sources")
		return
	}
	if !req.Confirm || len(suggestions) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"preview": true, "suggestions": suggestions})
		return
	}
	if err := s.persistBootstrappedTasks(r.Context(), projectID, suggestions); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to persist bootstrapped task")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"created": len(suggestions), "tasks": suggestions})
}
