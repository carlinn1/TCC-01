package api

import (
	"context"
	"database/sql"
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

type simExecuteInput struct {
	inputs      simInputs
	unestimated int
	params      simRequestParams
	queue       simulationQueuePersister
}

func (s *Server) handleRunSimulation(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	claims, ok := s.requireProjectRole(w, r, projectRoleCheck{projectID: projectID, allowed: []auth.Role{auth.RoleManager, auth.RoleDeveloper}})
	if !ok {
		return
	}
	params, errMsg := parseSimRequest(w, r)
	if errMsg != "" {
		writeErr(w, http.StatusBadRequest, errMsg)
		return
	}
	in, code, msg := s.loadSimulationInputs(r.Context(), projectID, claims.Sub)
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	unestimated := simulation.CountUnestimatedActive(in.tasks)
	if unestimated > 0 && !params.AllowPartial {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "existem tarefas ativas sem estimativa PERT", "message": "Existem tarefas importadas do GitHub sem estimativa PERT. Preencha-as em Fluxo GitHub → Estimativas para simular.",
			"incomplete_forecast": true, "unestimated_task_count": unestimated, "is_partial": false,
		})
		return
	}
	exec := simExecuteInput{inputs: in, unestimated: unestimated, params: params}
	if sq, async := s.shouldEnqueueAsync(unestimated > 0); async {
		exec.queue = sq
		s.enqueueSimulationAsync(w, r, exec)
		return
	}
	s.executeAndRespondSimulation(w, r.Context(), exec)
}

type syncSimPersistInput struct {
	exec simExecuteInput
	res  simulation.Result
	bins []int
}

func (s *Server) persistSyncSimIfFull(ctx context.Context, pin syncSimPersistInput) error {
	if pin.exec.unestimated > 0 {
		return nil
	}
	return s.recordSimulationHistory(ctx, simHistoryInput{
		projectID: pin.exec.inputs.proj.ID, proj: pin.exec.inputs.proj, res: pin.res,
		seed: pin.exec.params.Seed, iterations: pin.exec.params.Iterations, correlationRho: pin.exec.params.rhoValue,
		distribution: pin.bins, isPartial: false,
	})
}

func (s *Server) executeAndRespondSimulation(w http.ResponseWriter, ctx context.Context, exec simExecuteInput) {
	in := exec.inputs
	isPartial := exec.unestimated > 0
	iters := exec.params.Iterations
	if isPartial && iters > maxPartialIterations {
		iters = maxPartialIterations // CWE-400 synchronous preview cap (GF-06)
	}
	res, err := simulation.Run(simulation.Config{
		ProjectID: in.proj.ID, Tasks: in.tasks, Deps: in.deps, Risks: in.risks,
		Lambda: in.proj.Lambda, TargetDays: in.proj.TargetDays, CorrelationRho: exec.params.rhoValue,
		Seed: uint64(exec.params.Seed), Iterations: iters, Workers: 4,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	bins := simulation.ComputeHistogramBins(res.Samples, simulation.DefaultDistributionBins)
	if err := s.persistSyncSimIfFull(ctx, syncSimPersistInput{exec: exec, res: res, bins: bins}); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to persist simulation scenario")
		return
	}
	alerts := simulation.EvaluateAlerts(res, simulation.AlertPolicy{TargetDays: in.proj.TargetDays, CritThreshold: 0.70})
	writeJSON(w, http.StatusOK, map[string]any{
		"t_cpm": res.TCPM, "mean_f": res.MeanF, "mcse_mean": res.MCSEMean,
		"p50": res.P50, "p85": res.P85, "p95": res.P95, "prob_target": res.ProbTarget,
		"correlation_rho": exec.params.rhoValue, "seed": exec.params.Seed, "iterations": iters,
		"base_state_version": max(in.proj.StateVersion, 1),
		"crit_indices": res.CritIndices, "distribution": bins,
		"is_stale": false, "is_partial": isPartial, "incomplete_forecast": isPartial,
		"unestimated_task_count": exec.unestimated, "alerts": alerts,
	})
}
