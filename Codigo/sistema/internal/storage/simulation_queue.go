package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/simulation"
)

const (
	// MaxSimulationAttempts caps automatic retries before a stuck job transitions to FAILED (GF-02).
	MaxSimulationAttempts = 3
	// DefaultStaleRunningAge defines when a RUNNING job without heartbeat is reclaimed.
	DefaultStaleRunningAge = 5 * time.Minute
	maxJobErrorBytes       = 300
)

// EnqueueJobInput describes a simulation job queued by core-pm for sim-worker.
type EnqueueJobInput struct {
	ID               string
	ProjectID        string
	BaseStateVersion int64
	Seed             int64
	Iterations       int
	CorrelationRho   float64
}

// SimulationJobRecord represents a persisted simulation_jobs row with optional completed scenario.
type SimulationJobRecord struct {
	ID               string                  `json:"job_id"`
	ProjectID        string                  `json:"project_id"`
	BaseStateVersion int64                   `json:"base_state_version"`
	Seed             int64                   `json:"seed"`
	Iterations       int                     `json:"iterations"`
	CorrelationRho   float64                 `json:"correlation_rho"`
	Status           string                  `json:"status"`
	AttemptCount     int                     `json:"attempt_count"`
	ErrorMessage     string                  `json:"error_message,omitempty"`
	CreatedAt        time.Time               `json:"created_at"`
	StartedAt        *time.Time              `json:"started_at,omitempty"`
	HeartbeatAt      *time.Time              `json:"heartbeat_at,omitempty"`
	FinishedAt       *time.Time              `json:"finished_at,omitempty"`
	Scenario         *SimulationJobScenario  `json:"scenario,omitempty"`
}

// SimulationJobScenario carries the persisted BASELINE metrics returned once a job completes.
type SimulationJobScenario struct {
	ID string `json:"id"`
	ScenarioMetrics
	TargetDays   float64            `json:"target_days"`
	IsStale      bool               `json:"is_stale"`
	Distribution []int              `json:"distribution"`
	CritIndices  map[string]float64 `json:"crit_indices"`
}

const (
	sqlEnqueueSimulationJob = `
INSERT INTO simulation_jobs (id, project_id, base_state_version, seed, iterations, correlation_rho, status)
VALUES ($1, $2, $3, $4, $5, $6, 'QUEUED')
ON CONFLICT (project_id, base_state_version) WHERE status IN ('QUEUED', 'RUNNING') DO NOTHING
RETURNING id, project_id, base_state_version, seed, iterations, correlation_rho, status, attempt_count, error_message, created_at`

	sqlGetActiveJobForVersion = `
SELECT id, project_id, base_state_version, seed, iterations, correlation_rho, status, attempt_count, error_message, created_at
  FROM simulation_jobs
 WHERE project_id = $1 AND base_state_version = $2 AND status IN ('QUEUED', 'RUNNING')
 LIMIT 1`

	sqlGetSimulationJob = `
SELECT sj.id, sj.project_id, sj.base_state_version, sj.seed, sj.iterations, sj.correlation_rho,
       sj.status, sj.attempt_count, sj.error_message, sj.created_at, sj.started_at, sj.heartbeat_at, sj.finished_at,
       ss.id, ss.t_cpm, ss.mean_f, ss.mcse_mean, ss.p50, ss.p85, ss.p95, ss.prob_target, ss.correlation_rho,
       p.target_days, ss.is_stale, COALESCE(ss.distribution::text, '[]'), COALESCE(ss.crit_indices::text, '{}')
  FROM simulation_jobs sj
  JOIN projects p ON p.id = sj.project_id
  LEFT JOIN simulation_scenarios ss ON ss.job_id = sj.id AND ss.scenario_label = 'BASELINE'
 WHERE sj.project_id = $1 AND sj.id = $2`

	sqlHeartbeatJob = `UPDATE simulation_jobs SET heartbeat_at = now() WHERE id = $1 AND status = 'RUNNING'`
	sqlFailJob      = `UPDATE simulation_jobs SET status = 'FAILED', finished_at = now(), error_message = $2 WHERE id = $1`
	sqlRequeueJob   = `UPDATE simulation_jobs SET status = 'QUEUED', started_at = NULL, heartbeat_at = NULL, finished_at = NULL WHERE id = $1 AND status = 'RUNNING'`

	sqlReclaimPoisonJobs = `
UPDATE simulation_jobs
   SET status = 'FAILED', finished_at = now(), error_message = 'max attempts exceeded'
 WHERE status = 'RUNNING'
   AND COALESCE(heartbeat_at, started_at) < now() - ($1::bigint * interval '1 second')
   AND attempt_count >= $2`

	sqlReclaimRetryJobs = `
UPDATE simulation_jobs
   SET status = 'QUEUED', started_at = NULL, heartbeat_at = NULL, finished_at = NULL
 WHERE status = 'RUNNING'
   AND COALESCE(heartbeat_at, started_at) < now() - ($1::bigint * interval '1 second')
   AND attempt_count < $2`
)

// EnqueueSimulationJob inserts a QUEUED job or returns the existing active job atomically (GF-04).
// Retries briefly if an active job finishes between INSERT ON CONFLICT and SELECT (anti-500 race).
func (r *PostgresRepository) EnqueueSimulationJob(ctx context.Context, in EnqueueJobInput) (SimulationJobRecord, bool, error) {
	const maxEnqueueAttempts = 3
	for range maxEnqueueAttempts {
		var rec SimulationJobRecord
		err := r.db.QueryRowContext(ctx, sqlEnqueueSimulationJob,
			in.ID, in.ProjectID, in.BaseStateVersion, in.Seed, in.Iterations, in.CorrelationRho,
		).Scan(&rec.ID, &rec.ProjectID, &rec.BaseStateVersion, &rec.Seed, &rec.Iterations, &rec.CorrelationRho, &rec.Status, &rec.AttemptCount, &rec.ErrorMessage, &rec.CreatedAt)
		if err == nil {
			return rec, false, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return SimulationJobRecord{}, false, fmt.Errorf("enqueue simulation job: %w", err)
		}
		err = r.db.QueryRowContext(ctx, sqlGetActiveJobForVersion, in.ProjectID, in.BaseStateVersion).Scan(
			&rec.ID, &rec.ProjectID, &rec.BaseStateVersion, &rec.Seed, &rec.Iterations, &rec.CorrelationRho, &rec.Status, &rec.AttemptCount, &rec.ErrorMessage, &rec.CreatedAt,
		)
		if err == nil {
			return rec, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return SimulationJobRecord{}, false, fmt.Errorf("read active dedup job: %w", err)
		}
	}
	return SimulationJobRecord{}, false, errors.New("enqueue simulation job contention limit reached")
}

// GetSimulationJob reads a simulation job strictly scoped to projectID (anti-IDOR, GF-16).
func (r *PostgresRepository) GetSimulationJob(ctx context.Context, projectID, jobID string) (SimulationJobRecord, error) {
	var rec SimulationJobRecord
	var started, hb, finished sql.NullTime
	var scID, distRaw, critRaw sql.NullString
	var tcpm, meanF, mcse, p50, p85, p95, prob, scRho, target sql.NullFloat64
	var isStale sql.NullBool
	err := r.db.QueryRowContext(ctx, sqlGetSimulationJob, projectID, jobID).Scan(
		&rec.ID, &rec.ProjectID, &rec.BaseStateVersion, &rec.Seed, &rec.Iterations, &rec.CorrelationRho,
		&rec.Status, &rec.AttemptCount, &rec.ErrorMessage, &rec.CreatedAt, &started, &hb, &finished,
		&scID, &tcpm, &meanF, &mcse, &p50, &p85, &p95, &prob, &scRho, &target, &isStale, &distRaw, &critRaw,
	)
	if err != nil {
		return SimulationJobRecord{}, err
	}
	rec.StartedAt, rec.HeartbeatAt, rec.FinishedAt = nullTimePtr(started), nullTimePtr(hb), nullTimePtr(finished)
	if scID.Valid {
		rec.Scenario = &SimulationJobScenario{
			ID: scID.String,
			ScenarioMetrics: ScenarioMetrics{
				TCPM: tcpm.Float64, MeanF: meanF.Float64, MCSEMean: mcse.Float64,
				P50: p50.Float64, P85: p85.Float64, P95: p95.Float64, ProbTarget: prob.Float64,
				CorrelationRho: scRho.Float64,
			},
			TargetDays: target.Float64, IsStale: isStale.Bool,
			Distribution: unmarshalCompactBins(distRaw.String), CritIndices: unmarshalCritMap(critRaw.String),
		}
	}
	return rec, nil
}

func nullTimePtr(nt sql.NullTime) *time.Time {
	if !nt.Valid {
		return nil
	}
	t := nt.Time
	return &t
}

func unmarshalCritMap(raw string) map[string]float64 {
	out := make(map[string]float64)
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

// AcquireAndHydrateJob claims one queued job via SKIP LOCKED and hydrates project inputs outside queue lock.
func (r *PostgresRepository) AcquireAndHydrateJob(ctx context.Context) (*simulation.Job, error) {
	job, err := r.AcquireNextJob(ctx)
	if err != nil {
		return nil, err
	}
	if err := r.hydrateJobConfig(ctx, job); err != nil {
		r.releaseFailedHydration(ctx, job, err.Error())
		return nil, err
	}
	return job, nil
}

func (r *PostgresRepository) hydrateJobConfig(ctx context.Context, job *simulation.Job) error {
	proj, err := r.GetProject(ctx, job.ProjectID)
	if err != nil {
		return fmt.Errorf("hydrate project: %w", err)
	}
	tasks, err := r.ListTasks(ctx, job.ProjectID)
	if err != nil {
		return fmt.Errorf("hydrate tasks: %w", err)
	}
	deps, err := r.ListDependencies(ctx, job.ProjectID)
	if err != nil {
		return fmt.Errorf("hydrate dependencies: %w", err)
	}
	risks, err := r.ListActiveRisksByProject(ctx, job.ProjectID)
	if err != nil {
		return fmt.Errorf("hydrate risks: %w", err)
	}
	job.TargetDays, job.CritThreshold = proj.TargetDays, 0.70
	job.Config.Tasks, job.Config.Deps, job.Config.Risks = tasks, deps, risks
	job.Config.Lambda, job.Config.TargetDays = proj.Lambda, proj.TargetDays
	return nil
}

func (r *PostgresRepository) releaseFailedHydration(ctx context.Context, job *simulation.Job, reason string) {
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if job.AttemptCount >= MaxSimulationAttempts {
		_ = r.FailJob(bg, job.ID, reason)
		return
	}
	_, _ = r.db.ExecContext(bg, sqlRequeueJob, job.ID)
}

// CompleteJobTx checks state_version, saves scenario idempotently, and marks COMPLETED in one ACID tx (GF-03).
func (r *PostgresRepository) CompleteJobTx(ctx context.Context, in simulation.CompleteJobInput) error {
	rec := in.Rec
	return r.WithTx(ctx, func(tx *PostgresRepository) error {
		curVer, err := tx.CurrentStateVersion(ctx, rec.ProjectID)
		if err != nil {
			return err
		}
		rec.IsStale = rec.BaseStateVersion < curVer
		rec.Alerts = simulation.EvaluateAlerts(rec.Result, simulation.AlertPolicy{TargetDays: in.TargetDays, CritThreshold: in.CritThreshold, IsStale: rec.IsStale})
		if err := tx.SaveScenario(ctx, *rec); err != nil {
			return err
		}
		return tx.MarkJobStatus(ctx, rec.JobID, simulation.JobCompleted)
	})
}

// HeartbeatJob updates heartbeat_at while preserving started_at for execution duration telemetry.
func (r *PostgresRepository) HeartbeatJob(ctx context.Context, jobID string) error {
	_, err := r.db.ExecContext(ctx, sqlHeartbeatJob, jobID)
	return err
}

// FailJob marks a simulation job FAILED with a truncated error summary (zero PII).
func (r *PostgresRepository) FailJob(ctx context.Context, jobID, errMsg string) error {
	msg := domain.TruncateCodepoints(errMsg, maxJobErrorBytes)
	_, err := r.db.ExecContext(ctx, sqlFailJob, jobID, msg)
	return err
}

// ReclaimStaleRunningJobs requeues abandoned jobs or marks poison-pill jobs (>= MaxSimulationAttempts) FAILED.
func (r *PostgresRepository) ReclaimStaleRunningJobs(ctx context.Context, maxAge time.Duration) (int64, int64, error) {
	secs := int64(maxAge.Seconds())
	if secs < 1 {
		secs = int64(DefaultStaleRunningAge.Seconds())
	}
	resFail, err := r.db.ExecContext(ctx, sqlReclaimPoisonJobs, secs, MaxSimulationAttempts)
	if err != nil {
		return 0, 0, err
	}
	failed, _ := resFail.RowsAffected()
	resRetry, err := r.db.ExecContext(ctx, sqlReclaimRetryJobs, secs, MaxSimulationAttempts)
	if err != nil {
		return 0, failed, err
	}
	requeued, _ := resRetry.RowsAffected()
	return requeued, failed, nil
}
