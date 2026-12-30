package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/simulation"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

const maxPartialIterations = 2000

var reUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

type simRequestParams struct {
	AllowPartial   bool     `json:"allow_partial"`
	Iterations     int      `json:"iterations"`
	Seed           int64    `json:"seed"`
	CorrelationRho *float64 `json:"correlation_rho"`
	rhoValue       float64
}

func defaultCorrelationRho() (float64, error) {
	raw := strings.TrimSpace(os.Getenv("SIM_CORRELATION_RHO"))
	if raw == "" {
		return 0, nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, errors.New("invalid SIM_CORRELATION_RHO")
	}
	if err := simulation.ValidateCorrelationRho(v); err != nil {
		return 0, err
	}
	return v, nil
}

// parseSimRequest reads r.Body once (supporting chunked encoding and empty bodies) and validates bounds (GF-06, GF-07).
func parseSimRequest(w http.ResponseWriter, r *http.Request) (simRequestParams, string) {
	params := simRequestParams{AllowPartial: r.URL.Query().Get("allow_partial") == "true"}
	if err := decodeOptionalSimBody(w, r, &params); err != nil {
		return simRequestParams{}, err.Error()
	}
	if err := normalizeSimParams(&params); err != nil {
		return simRequestParams{}, err.Error()
	}
	return params, ""
}

func decodeOptionalSimBody(w http.ResponseWriter, r *http.Request, out *simRequestParams) error {
	if r.Body == nil {
		return nil
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxRequestBodyBytes))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return errors.New("simulation request body too large")
		}
		return errors.New("invalid simulation request body")
	}
	if strings.TrimSpace(string(raw)) == "" {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil && !errors.Is(err, io.EOF) {
		return errors.New("invalid simulation parameters JSON")
	}
	return nil
}

func normalizeSimParams(p *simRequestParams) error {
	if p.Iterations == 0 {
		p.Iterations = simulation.DefaultIterations
	} else if p.Iterations < simulation.MinIterations || p.Iterations > simulation.MaxIterations {
		return fmt.Errorf("iterations must be between %d and %d", simulation.MinIterations, simulation.MaxIterations)
	}
	if p.Seed == 0 {
		p.Seed = int64(simulation.DefaultSeed)
	} else if p.Seed < 0 {
		return errors.New("seed must be non-negative")
	}
	if p.CorrelationRho != nil {
		if err := simulation.ValidateCorrelationRho(*p.CorrelationRho); err != nil {
			return err
		}
		p.rhoValue = *p.CorrelationRho
		return nil
	}
	defRho, err := defaultCorrelationRho()
	if err != nil {
		return err
	}
	p.rhoValue = defRho
	return nil
}

func (s *Server) shouldEnqueueAsync(isPartial bool) (simulationQueuePersister, bool) {
	if s.pg == nil || isPartial || strings.EqualFold(strings.TrimSpace(os.Getenv("SIM_EXECUTION_MODE")), "sync") {
		return nil, false
	}
	sq, ok := s.pg.(simulationQueuePersister)
	return sq, ok
}

func (s *Server) enqueueSimulationAsync(w http.ResponseWriter, r *http.Request, exec simExecuteInput) {
	in := exec.inputs
	job, dedup, err := exec.queue.EnqueueSimulationJob(r.Context(), storage.EnqueueJobInput{
		ID: newUUIDv4(), ProjectID: in.proj.ID, BaseStateVersion: max(in.proj.StateVersion, 1),
		Seed: exec.params.Seed, Iterations: exec.params.Iterations, CorrelationRho: exec.params.rhoValue,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to enqueue simulation job")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"job_id": job.ID, "status": job.Status, "base_state_version": job.BaseStateVersion,
		"seed": job.Seed, "iterations": job.Iterations, "correlation_rho": job.CorrelationRho,
		"deduplicated": dedup, "poll_url": fmt.Sprintf("/api/v1/projects/%s/simulations/jobs/%s", in.proj.ID, job.ID),
	})
}

func (s *Server) handleGetSimulationJob(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectID")
	if _, ok := s.requireProjectRole(w, r, projectRoleCheck{projectID: projectID, allowed: []auth.Role{auth.RoleManager, auth.RoleDeveloper, auth.RoleAuditor}}); !ok {
		return
	}
	jobID := r.PathValue("jobID")
	if !reUUID.MatchString(jobID) {
		writeErr(w, http.StatusBadRequest, "invalid job_id format")
		return
	}
	sq, ok := s.pg.(simulationQueuePersister)
	if !ok {
		writeErr(w, http.StatusNotFound, "simulation job not found")
		return
	}
	rec, err := sq.GetSimulationJob(r.Context(), projectID, jobID)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "simulation job not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to load simulation job")
		return
	}
	writeJSON(w, http.StatusOK, buildJobPollResponse(rec))
}

func buildJobPollResponse(rec storage.SimulationJobRecord) map[string]any {
	resp := map[string]any{
		"job_id": rec.ID, "project_id": rec.ProjectID, "status": rec.Status,
		"base_state_version": rec.BaseStateVersion, "seed": rec.Seed, "iterations": rec.Iterations,
		"correlation_rho": rec.CorrelationRho, "attempt_count": rec.AttemptCount,
		"error_message": rec.ErrorMessage, "created_at": rec.CreatedAt,
		"started_at": rec.StartedAt, "heartbeat_at": rec.HeartbeatAt, "finished_at": rec.FinishedAt,
	}
	if rec.Scenario != nil {
		sc := rec.Scenario
		alerts := make([]simulation.Alert, 0)
		if !sc.IsStale {
			alerts = simulation.EvaluateAlerts(simulation.Result{
				TCPM: sc.TCPM, MeanF: sc.MeanF, MCSEMean: sc.MCSEMean,
				P50: sc.P50, P85: sc.P85, P95: sc.P95,
				ProbTarget: sc.ProbTarget, CritIndices: sc.CritIndices,
			}, simulation.AlertPolicy{TargetDays: sc.TargetDays, CritThreshold: 0.70})
		}
		resp["scenario"] = map[string]any{
			"id": sc.ID, "t_cpm": sc.TCPM, "mean_f": sc.MeanF, "mcse_mean": sc.MCSEMean,
			"p50": sc.P50, "p85": sc.P85, "p95": sc.P95, "prob_target": sc.ProbTarget,
			"correlation_rho": sc.CorrelationRho, "target_days": sc.TargetDays,
			"base_state_version": rec.BaseStateVersion, "seed": rec.Seed, "iterations": rec.Iterations,
			"is_stale": sc.IsStale, "distribution": nonNilSlice(sc.Distribution),
			"crit_indices": sc.CritIndices, "alerts": alerts,
		}
	}
	return resp
}
