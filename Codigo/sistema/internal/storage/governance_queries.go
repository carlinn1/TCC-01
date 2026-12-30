package storage

import (
	"context"
	"encoding/json"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

// BaselineScenarioRecord carries the newest non-partial BASELINE metrics and simulation job parameters (GF-07).
type BaselineScenarioRecord struct {
	SimulationHistoryRow
	Seed             int64
	Iterations       int
	BaseStateVersion int64
	IsStale          bool
	MeanF            float64
	CritIndices      map[string]float64
}

// EmpiricalEventQuery groups parameters for HasRecentEmpiricalEvent (R15).
type EmpiricalEventQuery struct {
	ProjectID string
	TaskID    string
	Since     time.Time
}

const (
	sqlListActiveRisksByProject = `
SELECT r.id, t.project_id, r.task_id, r.prob_p, r.impact_days, r.is_active
  FROM risks r
  JOIN tasks t ON t.id = r.task_id
 WHERE t.project_id = $1
   AND r.is_active = TRUE
 ORDER BY r.id ASC`

	sqlListAllRisksByProject = `
SELECT r.id, t.project_id, r.task_id, r.prob_p, r.impact_days, r.is_active
  FROM risks r
  JOIN tasks t ON t.id = r.task_id
 WHERE t.project_id = $1
 ORDER BY r.id ASC`

	sqlLatestBaselineScenario = `
SELECT ss.id, ss.project_id, sj.seed, sj.iterations, p.target_days, ss.base_state_version, ss.is_stale,
       ss.t_cpm, ss.mean_f, ss.p50, ss.p85, ss.p95, COALESCE(ss.crit_indices::text, '{}')
  FROM simulation_scenarios ss
  JOIN simulation_jobs sj ON sj.id = ss.job_id
  JOIN projects p ON p.id = ss.project_id
 WHERE ss.project_id = $1
   AND ss.scenario_label = 'BASELINE'
   AND COALESCE(ss.is_partial, FALSE) = FALSE
 ORDER BY ss.created_at DESC
 LIMIT 1`

	sqlCountActiveDraftRisks = `
SELECT COUNT(*)
  FROM draft_risks
 WHERE project_id = $1
   AND base_state_version = $2
   AND status = 'DRAFT'`

	sqlHasRecentEmpiricalEvent = `
SELECT EXISTS (
    SELECT 1
      FROM project_events
     WHERE project_id = $1
       AND event_type IN ('CI_FAILURE', 'PR_ABANDONED', 'ISSUE_CANCELLED', 'PR_MERGED')
       AND observed_at >= $3
       AND ($2 = '' OR task_id::text = $2)
)`
)

// ListActiveRisksByProject returns only promoted active risks (draft_risks excluded by table separation — GF-07).
func (r *PostgresRepository) ListActiveRisksByProject(ctx context.Context, projectID string) ([]domain.Risk, error) {
	return r.queryRisks(ctx, sqlListActiveRisksByProject, projectID)
}

// ListAllRisksByProject returns both active and mitigated risks belonging to the project (for ownership checks/reactivation).
func (r *PostgresRepository) ListAllRisksByProject(ctx context.Context, projectID string) ([]domain.Risk, error) {
	return r.queryRisks(ctx, sqlListAllRisksByProject, projectID)
}

func (r *PostgresRepository) queryRisks(ctx context.Context, query, projectID string) ([]domain.Risk, error) {
	rows, err := r.db.QueryContext(ctx, query, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.Risk, 0)
	for rows.Next() {
		var item domain.Risk
		if err := rows.Scan(&item.ID, &item.ProjectID, &item.TaskID, &item.ProbP, &item.ImpactDays, &item.IsActive); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, ignoreNoRows(rows.Err())
}

// LatestBaselineScenario returns full baseline metrics and job seed/iterations, or sql.ErrNoRows.
func (r *PostgresRepository) LatestBaselineScenario(ctx context.Context, projectID string) (BaselineScenarioRecord, error) {
	var rec BaselineScenarioRecord
	var critRaw string
	err := r.db.QueryRowContext(ctx, sqlLatestBaselineScenario, projectID).Scan(
		&rec.ID, &rec.ProjectID, &rec.Seed, &rec.Iterations, &rec.TargetDays, &rec.BaseStateVersion,
		&rec.IsStale, &rec.TCPM, &rec.MeanF, &rec.P50, &rec.P85, &rec.P95, &critRaw,
	)
	if err != nil {
		return BaselineScenarioRecord{}, err
	}
	rec.CritIndices = make(map[string]float64)
	_ = json.Unmarshal([]byte(critRaw), &rec.CritIndices)
	return rec, nil
}

// CountActiveDraftRisks counts DRAFT rows for the specified state_version.
func (r *PostgresRepository) CountActiveDraftRisks(ctx context.Context, projectID string, baseStateVersion int64) (int, error) {
	var count int
	err := r.db.QueryRowContext(ctx, sqlCountActiveDraftRisks, projectID, baseStateVersion).Scan(&count)
	return count, err
}

// HasRecentEmpiricalEvent checks the strict allowlist of empirical events since a cutoff timestamp (GF-06).
func (r *PostgresRepository) HasRecentEmpiricalEvent(ctx context.Context, q EmpiricalEventQuery) (bool, error) {
	var exists bool
	err := r.db.QueryRowContext(ctx, sqlHasRecentEmpiricalEvent, q.ProjectID, q.TaskID, q.Since).Scan(&exists)
	return exists, err
}
