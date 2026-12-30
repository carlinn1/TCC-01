package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
)

func (s *Server) handleSimulationHistory(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	if s.pg != nil {
		s.respondSimulationHistoryPG(w, r.Context(), projectID)
		return
	}
	s.store.mu.RLock()
	out := make([]SimulationHistoryEntry, 0, len(s.store.simHistory[projectID]))
	for _, e := range s.store.simHistory[projectID] {
		if !e.IsPartial {
			out = append(out, e)
		}
	}
	s.store.mu.RUnlock()
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) respondSimulationHistoryPG(w http.ResponseWriter, ctx context.Context, projectID string) {
	gp, ok := s.pg.(governancePersister)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "governance persistence unavailable")
		return
	}
	rows, err := gp.ListSimulationHistory(ctx, projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load simulation history")
		return
	}
	writeJSON(w, http.StatusOK, nonNilSlice(rows))
}

func (s *Server) handleListPullRequests(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	prs, _, _, err := s.loadProjectGitHubEntities(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load pull requests")
		return
	}
	writeJSON(w, http.StatusOK, nonNilSlice(prs))
}

func (s *Server) handleListCommits(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	_, commits, _, err := s.loadProjectGitHubEntities(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load commits")
		return
	}
	writeJSON(w, http.StatusOK, nonNilSlice(commits))
}

func (s *Server) handleListCIRuns(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	_, _, runs, err := s.loadProjectGitHubEntities(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load CI runs")
		return
	}
	writeJSON(w, http.StatusOK, nonNilSlice(runs))
}

func (s *Server) loadProjectTasks(ctx context.Context, projectID string) ([]domain.Task, error) {
	if s.pg != nil {
		return s.pg.ListTasks(ctx, projectID)
	}
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	return append([]domain.Task(nil), s.store.tasks[projectID]...), nil
}

func (s *Server) collectActivityItems(ctx context.Context, projectID string) ([]ActivityItem, error) {
	prs, commits, runs, err := s.loadProjectGitHubEntities(ctx, projectID)
	if err != nil {
		return nil, err
	}
	tasks, err := s.loadProjectTasks(ctx, projectID)
	if err != nil {
		return nil, err
	}
	items := make([]ActivityItem, 0, len(tasks)+len(prs)+len(commits)+len(runs))
	for _, t := range tasks {
		items = append(items, ActivityItem{
			ID: "task-" + t.ID, Type: "ISSUE", Title: fmt.Sprintf("%s %s", t.ExternalKey, t.TitleSanitized),
			ActorLogin: t.OpenedByLogin, TaskID: t.ID, State: string(t.Status), HTMLURL: t.GitHubURL, ObservedAt: timeOrNow(t.OpenedAt),
		})
	}
	for _, pr := range prs {
		items = append(items, ActivityItem{
			ID: fmt.Sprintf("pr-%d", pr.Number), Type: "PR", Title: fmt.Sprintf("PR #%d %s", pr.Number, pr.Title),
			ActorLogin: pr.AuthorLogin, TaskID: pr.TaskID, State: pr.State, HTMLURL: pr.HTMLURL, ObservedAt: pr.UpdatedAt,
		})
	}
	for _, cm := range commits {
		items = append(items, ActivityItem{
			ID: "commit-" + cm.SHA, Type: "COMMIT", Title: cm.MessageSanitized,
			ActorLogin: cm.AuthorLogin, TaskID: cm.TaskID, State: cm.Branch, HTMLURL: cm.HTMLURL, ObservedAt: cm.CommittedAt,
		})
	}
	for _, run := range runs {
		items = append(items, ActivityItem{
			ID: fmt.Sprintf("ci-%d-%d", run.RunID, run.Attempt), Type: "CI", Title: run.WorkflowName,
			State: run.Conclusion, HTMLURL: run.HTMLURL, ObservedAt: timeOrNow(run.StartedAt),
		})
	}
	return items, nil
}

func activityMatchesQuery(it ActivityItem, queryFilter string) bool {
	if queryFilter == "" {
		return true
	}
	return strings.Contains(strings.ToLower(it.ActorLogin), queryFilter) ||
		strings.Contains(strings.ToLower(it.Title), queryFilter) ||
		strings.Contains(strings.ToLower(it.State), queryFilter)
}

func filterActivityItems(items []ActivityItem, typeFilter, queryFilter string) []ActivityItem {
	out := make([]ActivityItem, 0, len(items))
	for _, it := range items {
		if typeFilter != "" && typeFilter != "ALL" && it.Type != typeFilter {
			continue
		}
		if !activityMatchesQuery(it, queryFilter) {
			continue
		}
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ObservedAt.After(out[j].ObservedAt) })
	return out
}

func (s *Server) handleListActivity(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	s.touchProjectSync(r, projectID)
	items, err := s.collectActivityItems(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load activity")
		return
	}
	tf := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("type")))
	qf := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	writeJSON(w, http.StatusOK, filterActivityItems(items, tf, qf))
}

func (s *Server) handleListUnlinked(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	storedPRs, storedCommits, _, err := s.loadProjectGitHubEntities(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load unlinked items")
		return
	}
	prs := make([]StoredPullRequest, 0)
	for _, pr := range storedPRs {
		if pr.TaskID == "" {
			prs = append(prs, pr)
		}
	}
	commits := make([]StoredCommit, 0)
	for _, cm := range storedCommits {
		if cm.TaskID == "" {
			commits = append(commits, cm)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"pull_requests": prs, "commits": commits})
}

type linkUnlinkedReq struct {
	Kind   string `json:"kind"`
	Ref    string `json:"ref"`
	TaskID string `json:"task_id"`
}

type unlinkedLinkPersister interface {
	LinkPRToTask(ctx context.Context, projectID string, prNumber int, taskID string) error
	LinkCommitToTask(ctx context.Context, projectID, sha, taskID string) error
}

type pgUnlinkedLinkInput struct {
	projectID string
	kind      string
	req       linkUnlinkedReq
}

func (s *Server) applyUnlinkedLinkPG(ctx context.Context, in pgUnlinkedLinkInput) (int, string) {
	lp, ok := s.pg.(unlinkedLinkPersister)
	if !ok {
		return http.StatusInternalServerError, "unlinked link persistence unavailable"
	}
	var err error
	if in.kind == "pr" {
		prNum, pErr := strconv.Atoi(in.req.Ref)
		if pErr != nil {
			return http.StatusBadRequest, "invalid PR number"
		}
		err = lp.LinkPRToTask(ctx, in.projectID, prNum, in.req.TaskID)
	} else {
		err = lp.LinkCommitToTask(ctx, in.projectID, in.req.Ref, in.req.TaskID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return http.StatusNotFound, "item or target task not found in this project"
	}
	if err != nil {
		return http.StatusInternalServerError, "failed to persist link"
	}
	return 0, ""
}

func (s *Server) applyUnlinkedLink(ctx context.Context, projectID string, req linkUnlinkedReq) (int, string) {
	kind := strings.ToLower(req.Kind)
	if kind != "pr" && kind != "commit" {
		return http.StatusBadRequest, "kind must be pr or commit"
	}
	if s.pg != nil {
		return s.applyUnlinkedLinkPG(ctx, pgUnlinkedLinkInput{projectID: projectID, kind: kind, req: req})
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	if kind == "pr" {
		return s.linkPRToTask(projectID, req.Ref, req.TaskID)
	}
	return s.linkCommitToTask(projectID, req.Ref, req.TaskID)
}

func (s *Server) linkPRToTask(projectID, ref, taskID string) (int, string) {
	for i := range s.store.pullRequests[projectID] {
		if fmt.Sprintf("%d", s.store.pullRequests[projectID][i].Number) == ref {
			s.store.pullRequests[projectID][i].TaskID = taskID
			return 0, ""
		}
	}
	return http.StatusNotFound, "item not found"
}

func (s *Server) linkCommitToTask(projectID, ref, taskID string) (int, string) {
	for i := range s.store.commits[projectID] {
		if s.store.commits[projectID][i].SHA == ref {
			s.store.commits[projectID][i].TaskID = taskID
			return 0, ""
		}
	}
	return http.StatusNotFound, "item not found"
}

func (s *Server) handleLinkUnlinked(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	if role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub); err != nil || role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "only project MANAGER can link items")
		return
	}
	var req linkUnlinkedReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid link payload")
		return
	}
	if code, msg := s.applyUnlinkedLink(r.Context(), projectID, req); code != 0 {
		writeErr(w, code, msg)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"linked": true, "task_id": req.TaskID})
}
