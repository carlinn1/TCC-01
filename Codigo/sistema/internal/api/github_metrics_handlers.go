package api

import (
	"net/http"
	"sort"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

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
	tasks, err := s.loadProjectTasks(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load project tasks")
		return
	}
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
	storedPRs, _, _, err := s.loadProjectGitHubEntities(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load pull requests")
		return
	}
	tasks, err := s.loadProjectTasks(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load project tasks")
		return
	}
	unassigned, overload := analyzeTaskBottlenecks(tasks)
	writeJSON(w, http.StatusOK, map[string]any{
		"stalled_prs":      findStalledPRs(storedPRs, time.Now().UTC().Add(-72*time.Hour)),
		"unassigned_tasks": unassigned,
		"overload_alerts":  overload,
	})
}
