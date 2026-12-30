package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// ScenarioMetrics groups the persisted Monte Carlo summary statistics shared across storage records.
type ScenarioMetrics struct {
	TCPM           float64 `json:"t_cpm"`
	MeanF          float64 `json:"mean_f"`
	MCSEMean       float64 `json:"mcse_mean"`
	P50            float64 `json:"p50"`
	P85            float64 `json:"p85"`
	P95            float64 `json:"p95"`
	ProbTarget     float64 `json:"prob_target"`
	CorrelationRho float64 `json:"correlation_rho"`
}

// SimulationHistoryRow mirrors non-partial BASELINE rows joined from simulation_scenarios + simulation_jobs + projects.
type SimulationHistoryRow struct {
	ID               string `json:"id"`
	JobID            string `json:"job_id,omitempty"`
	ProjectID        string `json:"project_id"`
	BaseStateVersion int64  `json:"base_state_version"`
	Seed             int64  `json:"seed"`
	Iterations       int    `json:"iterations"`
	TargetDays       float64 `json:"target_days"`
	ScenarioMetrics
	Distribution []int     `json:"distribution,omitempty"`
	IsStale      bool      `json:"is_stale"`
	IsPartial    bool      `json:"is_partial"`
	CreatedAt    time.Time `json:"created_at"`
}

// SimulationPersistInput holds a completed Monte Carlo run persisted atomically in a short transaction.
type SimulationPersistInput struct {
	JobID            string
	ScenarioID       string
	ProjectID        string
	BaseStateVersion int64
	Seed             int64
	Iterations       int
	IsPartial        bool
	ScenarioMetrics
	Distribution []int
	CritIndices  map[string]float64
}

const (
	sqlBaselineScenarioFrom = `
  FROM simulation_scenarios ss
  JOIN simulation_jobs sj ON sj.id = ss.job_id
  JOIN projects p ON p.id = ss.project_id
 WHERE ss.project_id = $1
   AND ss.scenario_label = 'BASELINE'
   AND COALESCE(ss.is_partial, FALSE) = FALSE`

	sqlInsertCompletedJob = `
INSERT INTO simulation_jobs (id, project_id, base_state_version, seed, iterations, correlation_rho, status, attempt_count, started_at, finished_at)
VALUES ($1, $2, $3, $4, $5, $6, 'COMPLETED', 1, now(), now())`

	sqlInsertCompletedScenario = `
INSERT INTO simulation_scenarios
    (id, job_id, project_id, scenario_label, base_state_version, is_stale, is_partial, t_cpm, mean_f, mcse_mean, p50, p85, p95, prob_target, correlation_rho, distribution, crit_indices)
VALUES ($1, $2, $3, 'BASELINE', $4, FALSE, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14::jsonb, $15::jsonb)
ON CONFLICT (job_id, scenario_label) DO NOTHING`

	sqlListSimulationHistory = `
SELECT id, job_id, project_id, base_state_version, seed, iterations, target_days,
       t_cpm, mean_f, mcse_mean, p50, p85, p95, prob_target, correlation_rho,
       distribution_text, is_stale, is_partial, created_at
  FROM (
    SELECT ss.id, ss.job_id, ss.project_id, ss.base_state_version, sj.seed, sj.iterations, p.target_days,
           ss.t_cpm, ss.mean_f, ss.mcse_mean, ss.p50, ss.p85, ss.p95, ss.prob_target, ss.correlation_rho,
           COALESCE(ss.distribution::text, '[]') AS distribution_text, ss.is_stale, COALESCE(ss.is_partial, FALSE) AS is_partial, ss.created_at` + sqlBaselineScenarioFrom + `
     ORDER BY ss.created_at DESC
     LIMIT 100
  ) recent
 ORDER BY created_at ASC`

	sqlLatestBaselineScenarioID = `
SELECT id
  FROM simulation_scenarios
 WHERE project_id = $1
   AND scenario_label = 'BASELINE'
 ORDER BY base_state_version DESC, created_at DESC
 LIMIT 1`
)

// RecordSimulationResult persists simulation_jobs + simulation_scenarios inside a short ACID transaction.
func (r *PostgresRepository) RecordSimulationResult(ctx context.Context, in SimulationPersistInput) error {
	critJSON, err := json.Marshal(in.CritIndices)
	if err != nil {
		return fmt.Errorf("marshal crit_indices: %w", err)
	}
	if len(critJSON) == 0 || string(critJSON) == "null" {
		critJSON = []byte("{}")
	}
	return r.WithTx(ctx, func(tx *PostgresRepository) error {
		if _, err := tx.db.ExecContext(ctx, sqlInsertCompletedJob,
			in.JobID, in.ProjectID, in.BaseStateVersion, in.Seed, in.Iterations, in.CorrelationRho); err != nil {
			return fmt.Errorf("insert simulation_job: %w", err)
		}
		if _, err := tx.db.ExecContext(ctx, sqlInsertCompletedScenario,
			in.ScenarioID, in.JobID, in.ProjectID, in.BaseStateVersion, in.IsPartial,
			in.TCPM, in.MeanF, in.MCSEMean, in.P50, in.P85, in.P95,
			in.ProbTarget, in.CorrelationRho, marshalCompactBins(in.Distribution), string(critJSON)); err != nil {
			return fmt.Errorf("insert simulation_scenario: %w", err)
		}
		return nil
	})
}

// ListSimulationHistory returns non-partial BASELINE simulation history rows for Previsto x Real and UI history.
func (r *PostgresRepository) ListSimulationHistory(ctx context.Context, projectID string) ([]SimulationHistoryRow, error) {
	rows, err := r.db.QueryContext(ctx, sqlListSimulationHistory, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SimulationHistoryRow, 0)
	for rows.Next() {
		row, err := scanSimulationHistoryRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, ignoreNoRows(rows.Err())
}

// LatestBaselineScenarioID returns the newest BASELINE scenario ID for a project, or sql.ErrNoRows.
func (r *PostgresRepository) LatestBaselineScenarioID(ctx context.Context, projectID string) (string, error) {
	var id string
	err := r.db.QueryRowContext(ctx, sqlLatestBaselineScenarioID, projectID).Scan(&id)
	return id, err
}

func scanSimulationHistoryRow(row RowScanner) (SimulationHistoryRow, error) {
	var out SimulationHistoryRow
	var distRaw string
	err := row.Scan(
		&out.ID, &out.JobID, &out.ProjectID, &out.BaseStateVersion, &out.Seed, &out.Iterations, &out.TargetDays,
		&out.TCPM, &out.MeanF, &out.MCSEMean, &out.P50, &out.P85, &out.P95, &out.ProbTarget, &out.CorrelationRho,
		&distRaw, &out.IsStale, &out.IsPartial, &out.CreatedAt,
	)
	if err != nil {
		return SimulationHistoryRow{}, err
	}
	out.Distribution = unmarshalCompactBins(distRaw)
	return out, nil
}

func unmarshalCompactBins(raw string) []int {
	out := make([]int, 0)
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}
