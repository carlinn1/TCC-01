package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/simulation"
)

func (s *Server) findPGProjectForSim(ctx context.Context, projectID, userID string) (domain.Project, bool, error) {
	if pg, ok := s.pg.(projectByIDPersister); ok {
		p, err := pg.GetProject(ctx, projectID)
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Project{}, false, nil
		}
		return p, err == nil, err
	}
	list, err := s.pg.ListProjectsByUser(ctx, userID)
	if err != nil {
		return domain.Project{}, false, err
	}
	for _, p := range list {
		if p.ID == projectID {
			return p, true, nil
		}
	}
	return domain.Project{}, false, nil
}

type simInputs struct {
	proj  domain.Project
	tasks []domain.Task
	deps  []domain.Dependency
	risks []domain.Risk
}

func (s *Server) loadSimulationInputs(ctx context.Context, projectID, userID string) (simInputs, int, string) {
	if s.pg == nil {
		s.store.mu.RLock()
		proj, ok := s.store.projects[projectID]
		tasks := append([]domain.Task(nil), s.store.tasks[projectID]...)
		deps := append([]domain.Dependency(nil), s.store.deps[projectID]...)
		risks := filterActiveRisks(s.store.risks[projectID])
		s.store.mu.RUnlock()
		if !ok {
			return simInputs{}, http.StatusNotFound, "project not found"
		}
		return simInputs{proj: proj, tasks: tasks, deps: deps, risks: risks}, 0, ""
	}
	return s.loadSimulationInputsPG(ctx, projectID, userID)
}

func (s *Server) loadSimulationInputsPG(ctx context.Context, projectID, userID string) (simInputs, int, string) {
	proj, found, err := s.findPGProjectForSim(ctx, projectID, userID)
	if err != nil {
		return simInputs{}, http.StatusInternalServerError, "failed to load project"
	}
	if !found {
		return simInputs{}, http.StatusNotFound, "project not found"
	}
	tasks, err := s.pg.ListTasks(ctx, projectID)
	if err != nil {
		return simInputs{}, http.StatusInternalServerError, "failed to load project tasks"
	}
	deps, err := s.pg.ListDependencies(ctx, projectID)
	if err != nil {
		return simInputs{}, http.StatusInternalServerError, "failed to load project dependencies"
	}
	var risks []domain.Risk
	if gp, ok := s.govStore(); ok {
		risks, err = gp.ListActiveRisksByProject(ctx, projectID)
		if err != nil {
			return simInputs{}, http.StatusInternalServerError, "failed to load project risks"
		}
	}
	return simInputs{proj: proj, tasks: tasks, deps: deps, risks: risks}, 0, ""
}

func filterActiveRisks(in []domain.Risk) []domain.Risk {
	out := make([]domain.Risk, 0, len(in))
	for _, r := range in {
		if r.IsActive {
			out = append(out, r)
		}
	}
	return out
}

func parseAllowPartial(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Query().Get("allow_partial") == "true" {
		return true
	}
	if r.Body == nil || r.ContentLength <= 0 {
		return false
	}
	var body struct {
		AllowPartial bool `json:"allow_partial"`
	}
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxRequestBodyBytes)).Decode(&body) == nil && body.AllowPartial
}

type simExecuteInput struct {
	inputs      simInputs
	unestimated int
}

func (s *Server) handleRunSimulation(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, ok := s.requireProjectRole(w, r, projectRoleCheck{projectID: projectID, allowed: []auth.Role{auth.RoleManager, auth.RoleDeveloper}})
	if !ok {
		return
	}
	// Read strictly outside any write transaction; Monte Carlo executes CPU-bound in memory (no open DB tx).
	in, code, msg := s.loadSimulationInputs(r.Context(), projectID, claims.Sub)
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	unestimated := simulation.CountUnestimatedActive(in.tasks)
	if unestimated > 0 && !parseAllowPartial(w, r) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "existem tarefas ativas sem estimativa PERT", "message": "Existem tarefas importadas do GitHub sem estimativa PERT. Preencha-as em Fluxo GitHub → Estimativas para simular.",
			"incomplete_forecast": true, "unestimated_task_count": unestimated, "is_partial": false,
		})
		return
	}
	s.executeAndRespondSimulation(w, r.Context(), simExecuteInput{inputs: in, unestimated: unestimated})
}

func (s *Server) executeAndRespondSimulation(w http.ResponseWriter, ctx context.Context, exec simExecuteInput) {
	in := exec.inputs
	res, err := simulation.Run(simulation.Config{
		ProjectID: in.proj.ID, Tasks: in.tasks, Deps: in.deps, Risks: in.risks, Lambda: in.proj.Lambda, Seed: 42, Iterations: 2000, Workers: 4,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	isPartial := exec.unestimated > 0
	if !isPartial {
		if err := s.recordSimulationHistory(ctx, simHistoryInput{projectID: in.proj.ID, proj: in.proj, res: res, seed: 42, iterations: 2000, isPartial: false}); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to persist simulation scenario")
			return
		}
	}
	alerts := simulation.EvaluateAlerts(res, simulation.AlertPolicy{TargetDays: in.proj.TargetDays, CritThreshold: 0.70})
	writeJSON(w, http.StatusOK, map[string]any{
		"t_cpm": res.TCPM, "mean_f": res.MeanF, "mcse_mean": res.MCSEMean, "p50": res.P50, "p85": res.P85, "p95": res.P95,
		"crit_indices": res.CritIndices, "distribution": computeHistogramBins(res.Samples, 12),
		"is_stale": false, "is_partial": isPartial, "incomplete_forecast": exec.unestimated > 0,
		"unestimated_task_count": exec.unestimated, "alerts": alerts,
	})
}

func sampleBounds(samples []float64) (float64, float64) {
	minV, maxV := samples[0], samples[0]
	for _, v := range samples[1:] {
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
	}
	return minV, maxV
}

func computeHistogramBins(samples []float64, bins int) []int {
	out := make([]int, bins)
	if len(samples) == 0 || bins <= 0 {
		return out
	}
	minV, maxV := sampleBounds(samples)
	span := maxV - minV
	if span <= 0 {
		out[bins/2] = 100
		return out
	}
	maxCount := 0
	for _, v := range samples {
		idx := min(int(((v-minV)/span)*float64(bins)), bins-1)
		out[idx]++
		maxCount = max(maxCount, out[idx])
	}
	for i := range out {
		out[i] = (out[i] * 100) / maxCount
	}
	return out
}
