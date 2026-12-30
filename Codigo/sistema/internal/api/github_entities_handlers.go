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
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
)

func (s *Server) handleSimulationHistory(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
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

func (s *Server) handleListPullRequests(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	prs, _, _ := s.loadProjectGitHubEntities(r.Context(), projectID)
	writeJSON(w, http.StatusOK, nonNilSlice(prs))
}

func (s *Server) handleListCommits(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	_, commits, _ := s.loadProjectGitHubEntities(r.Context(), projectID)
	writeJSON(w, http.StatusOK, nonNilSlice(commits))
}

func (s *Server) handleListCIRuns(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	_, _, runs := s.loadProjectGitHubEntities(r.Context(), projectID)
	writeJSON(w, http.StatusOK, nonNilSlice(runs))
}

func (s *Server) collectActivityItems(ctx context.Context, projectID string) []ActivityItem {
	prs, commits, runs := s.loadProjectGitHubEntities(ctx, projectID)
	items := make([]ActivityItem, 0, len(prs)+len(commits)+len(runs))
	s.store.mu.RLock()
	for _, t := range s.store.tasks[projectID] {
		items = append(items, ActivityItem{
			ID: "task-" + t.ID, Type: "ISSUE", Title: fmt.Sprintf("%s %s", t.ExternalKey, t.TitleSanitized),
			ActorLogin: t.OpenedByLogin, TaskID: t.ID, State: string(t.Status), HTMLURL: t.GitHubURL, ObservedAt: timeOrNow(t.OpenedAt),
		})
	}
	s.store.mu.RUnlock()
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
	return items
}

func filterActivityItems(items []ActivityItem, typeFilter, queryFilter string) []ActivityItem {
	out := make([]ActivityItem, 0, len(items))
	for _, it := range items {
		if typeFilter != "" && typeFilter != "ALL" && it.Type != typeFilter {
			continue
		}
		if queryFilter != "" {
			matchLogin := strings.Contains(strings.ToLower(it.ActorLogin), queryFilter)
			matchTitle := strings.Contains(strings.ToLower(it.Title), queryFilter)
			matchState := strings.Contains(strings.ToLower(it.State), queryFilter)
			if !matchLogin && !matchTitle && !matchState {
				continue
			}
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
	items := s.collectActivityItems(r.Context(), projectID)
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
	storedPRs, storedCommits, _ := s.loadProjectGitHubEntities(r.Context(), projectID)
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

func (s *Server) applyUnlinkedLink(ctx context.Context, projectID string, req linkUnlinkedReq) (int, string) {
	kind := strings.ToLower(req.Kind)
	if kind != "pr" && kind != "commit" {
		return http.StatusBadRequest, "kind must be pr or commit"
	}
	if lp, ok := s.pg.(unlinkedLinkPersister); ok {
		var err error
		if kind == "pr" {
			prNum, pErr := strconv.Atoi(req.Ref)
			if pErr != nil {
				return http.StatusBadRequest, "invalid PR number"
			}
			err = lp.LinkPRToTask(ctx, projectID, prNum, req.TaskID)
		} else {
			err = lp.LinkCommitToTask(ctx, projectID, req.Ref, req.TaskID)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return http.StatusNotFound, "item or target task not found in this project"
		}
		if err != nil {
			return http.StatusInternalServerError, "failed to persist link"
		}
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	if kind == "pr" {
		code, msg := s.linkPRToTask(projectID, req.Ref, req.TaskID)
		if code == http.StatusNotFound && s.pg != nil {
			return 0, ""
		}
		return code, msg
	}
	code, msg := s.linkCommitToTask(projectID, req.Ref, req.TaskID)
	if code == http.StatusNotFound && s.pg != nil {
		return 0, ""
	}
	return code, msg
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

func (s *Server) handleGetTaskDetail(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	taskID := r.PathValue("taskID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	task := s.findTaskByID(projectID, taskID)
	if task == nil {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	prs, commits, runs := s.filterTaskArtifacts(r.Context(), projectID, taskID)
	writeJSON(w, http.StatusOK, map[string]any{"task": task, "pull_requests": prs, "commits": commits, "ci_runs": runs})
}

func (s *Server) findTaskByID(projectID, taskID string) *domain.Task {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	for i := range s.store.tasks[projectID] {
		if s.store.tasks[projectID][i].ID == taskID {
			cp := s.store.tasks[projectID][i]
			return &cp
		}
	}
	return nil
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

func (s *Server) filterTaskArtifacts(ctx context.Context, projectID, taskID string) ([]StoredPullRequest, []StoredCommit, []githubsync.CIRunRecord) {
	allPRs, allCommits, allRuns := s.loadProjectGitHubEntities(ctx, projectID)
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
	return prs, commits, matchCIRunsForPRs(allRuns, prNums)
}

type updateEstimateReq struct {
	TO float64 `json:"t_o"`
	TM float64 `json:"t_m"`
	TP float64 `json:"t_p"`
}

func (s *Server) applyTaskEstimate(projectID, taskID string, req updateEstimateReq) *domain.Task {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	for i := range s.store.tasks[projectID] {
		if s.store.tasks[projectID][i].ID == taskID {
			t := &s.store.tasks[projectID][i]
			t.TO, t.TM, t.TP, t.NeedsEstimate = req.TO, req.TM, req.TP, false
			cp := *t
			return &cp
		}
	}
	return nil
}

func (s *Server) handleUpdateTaskEstimate(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	taskID := r.PathValue("taskID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	if role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub); err != nil || (role != auth.RoleManager && role != auth.RoleDeveloper) {
		writeErr(w, http.StatusForbidden, "only project MANAGER or DEVELOPER can estimate tasks")
		return
	}
	var req updateEstimateReq
	if err := decodeStrictJSON(w, r, MaxRequestBodyBytes, &req); err != nil || req.TO <= 0 || req.TO > req.TM || req.TM > req.TP {
		writeErr(w, http.StatusBadRequest, "PERT estimates must satisfy 0 < t_o <= t_m <= t_p")
		return
	}
	updated := s.applyTaskEstimate(projectID, taskID, req)
	if updated == nil {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	if s.pg != nil {
		_ = s.pg.UpsertTask(r.Context(), *updated)
	}
	s.appendAuditEvent(projectID, claims.Sub, "TASK_ESTIMATED", fmt.Sprintf(`{"task_id":"%s","t_o":%.2f,"t_m":%.2f,"t_p":%.2f}`, taskID, req.TO, req.TM, req.TP))
	writeJSON(w, http.StatusOK, updated)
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

func (s *Server) handleBootstrapTasksFromGitHub(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, _ := auth.ClaimsFromContext(r.Context())
	if role, err := s.users.GetMemberRole(r.Context(), projectID, claims.Sub); err != nil || role != auth.RoleManager {
		writeErr(w, http.StatusForbidden, "only project MANAGER can bootstrap tasks")
		return
	}
	var req struct{ Confirm bool `json:"confirm"` }
	_ = decodeStrictJSON(w, r, MaxRequestBodyBytes, &req)
	prs, _, _ := s.loadProjectGitHubEntities(r.Context(), projectID)
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	suggestions := make([]domain.Task, 0)
	if len(s.store.tasks[projectID]) == 0 {
		for _, pr := range prs {
			suggestions = append(suggestions, suggestTaskFromPR(projectID, pr))
		}
	}
	if req.Confirm && len(suggestions) > 0 {
		s.store.tasks[projectID] = append(s.store.tasks[projectID], suggestions...)
		writeJSON(w, http.StatusCreated, map[string]any{"created": len(suggestions), "tasks": suggestions})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"preview": true, "suggestions": suggestions})
}

type milestoneGroup struct {
	Name       string        `json:"name"`
	TotalTasks int           `json:"total_tasks"`
	DoneTasks  int           `json:"done_tasks"`
	NeedsEst   int           `json:"needs_estimate"`
	Tasks      []domain.Task `json:"tasks"`
}

func groupTasksByMilestone(tasks []domain.Task) []milestoneGroup {
	groups := make(map[string]*milestoneGroup)
	for _, t := range tasks {
		name := t.Milestone
		if name == "" {
			name = "Sem marco"
		}
		g, ok := groups[name]
		if !ok {
			g = &milestoneGroup{Name: name, Tasks: []domain.Task{}}
			groups[name] = g
		}
		g.TotalTasks++
		if t.Status == domain.StatusDone {
			g.DoneTasks++
		}
		if t.NeedsEstimate {
			g.NeedsEst++
		}
		g.Tasks = append(g.Tasks, t)
	}
	out := make([]milestoneGroup, 0, len(groups))
	for _, g := range groups {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (s *Server) handleListMilestones(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	s.store.mu.RLock()
	tasks := append([]domain.Task(nil), s.store.tasks[projectID]...)
	s.store.mu.RUnlock()
	writeJSON(w, http.StatusOK, groupTasksByMilestone(tasks))
}

func findStalledPRs(prs []StoredPullRequest, cutoff time.Time) []StoredPullRequest {
	out := make([]StoredPullRequest, 0)
	for _, pr := range prs {
		if pr.State == "OPEN_REVIEW" && pr.UpdatedAt.Before(cutoff) {
			out = append(out, pr)
		}
	}
	return out
}

func analyzeTaskBottlenecks(tasks []domain.Task) ([]domain.Task, []map[string]any) {
	unassigned := make([]domain.Task, 0)
	loadByUser := make(map[string]int)
	for _, t := range tasks {
		if t.Status == domain.StatusDone || t.Status == domain.StatusCancelled {
			continue
		}
		if len(t.Assignees) == 0 {
			unassigned = append(unassigned, t)
		}
		for _, a := range t.Assignees {
			loadByUser[a]++
		}
	}
	overload := make([]map[string]any, 0)
	for user, count := range loadByUser {
		if count >= 4 {
			overload = append(overload, map[string]any{"login": user, "active_tasks": count, "level": "ELEVATED"})
		}
	}
	return unassigned, overload
}

func (s *Server) handleListBottlenecks(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if !s.isProjectMember(r, projectID) {
		writeErr(w, http.StatusForbidden, "not a member of this project")
		return
	}
	storedPRs, _, _ := s.loadProjectGitHubEntities(r.Context(), projectID)
	s.store.mu.RLock()
	tasks := append([]domain.Task(nil), s.store.tasks[projectID]...)
	s.store.mu.RUnlock()
	unassigned, overload := analyzeTaskBottlenecks(tasks)
	writeJSON(w, http.StatusOK, map[string]any{
		"stalled_prs":      findStalledPRs(storedPRs, time.Now().UTC().Add(-72*time.Hour)),
		"unassigned_tasks": unassigned,
		"overload_alerts":  overload,
	})
}
