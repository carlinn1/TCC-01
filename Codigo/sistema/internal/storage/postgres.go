package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/carlinn1/tcc-sistema/internal/audit"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/simulation"
)

// ErrConflict signals a PostgreSQL unique constraint violation (23505 — GF-07).
var ErrConflict = errors.New("resource already exists")

// RowScanner abstracts *sql.Row / pgx.Row for offline-safe TDD.
type RowScanner interface {
	Scan(dest ...any) error
}

// RowsScanner abstracts *sql.Rows / pgx.Rows for multi-row queries (GF-07).
type RowsScanner interface {
	Next() bool
	Scan(dest ...any) error
	Close()
	Err() error
}

// DBExecutor abstracts *sql.DB / *sql.Tx / pgxpool.Pool (CWE-89 parameterized queries only).
type DBExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) RowScanner
	QueryContext(ctx context.Context, query string, args ...any) (RowsScanner, error)
}

// TxExecutor is an optional extension implemented by adapters that support ACID transactions (GF-06).
type TxExecutor interface {
	WithTx(ctx context.Context, fn func(tx DBExecutor) error) error
}

const (
	sqlInsertProject = `
INSERT INTO projects (id, name, target_days, state_version, baseline_version, c_rev, lambda)
VALUES ($1, $2, $3, $4, $5, $6, $7)`

	sqlInsertTask = `
INSERT INTO tasks (id, project_id, external_key, title_sanitized, t_o, t_m, t_p, progress_c, status)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`

	sqlAcquireNextJob = `
UPDATE simulation_jobs
   SET status = 'RUNNING', started_at = now(), heartbeat_at = now(), attempt_count = attempt_count + 1
 WHERE id = (
     SELECT id FROM simulation_jobs
      WHERE status = 'QUEUED'
      ORDER BY created_at ASC
      LIMIT 1
        FOR UPDATE SKIP LOCKED
 )
RETURNING id, project_id, base_state_version, seed, iterations, correlation_rho, attempt_count`

	sqlCurrentStateVersion = `SELECT state_version FROM projects WHERE id = $1`

	sqlInsertScenario = `
INSERT INTO simulation_scenarios
    (job_id, project_id, scenario_label, base_state_version, is_stale, t_cpm, mean_f, mcse_mean, p50, p85, p95, prob_target, correlation_rho, distribution, crit_indices)
VALUES ($1, $2, 'BASELINE', $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13::jsonb, $14::jsonb)
ON CONFLICT (job_id, scenario_label) DO NOTHING`

	sqlMarkJobStatus = `UPDATE simulation_jobs SET status = $2, finished_at = now() WHERE id = $1`

	sqlInsertAuditLog = `
INSERT INTO audit_logs (project_id, actor_id, action_type, payload_canonical)
VALUES ($1, $2, $3, $4)
RETURNING seq, hash`
)

// PostgresRepository implements ACID persistence and SKIP LOCKED queue operations for PG16.
type PostgresRepository struct {
	db DBExecutor
}

// NewPostgresRepository constructs a repository backed by any DBExecutor.
func NewPostgresRepository(db DBExecutor) (*PostgresRepository, error) {
	if db == nil {
		return nil, errors.New("db executor is required")
	}
	return &PostgresRepository{db: db}, nil
}

// WithTx executes fn inside an ACID database transaction when the underlying DBExecutor supports it (GF-06).
func (r *PostgresRepository) WithTx(ctx context.Context, fn func(tx *PostgresRepository) error) error {
	if txDB, ok := r.db.(TxExecutor); ok {
		return txDB.WithTx(ctx, func(tx DBExecutor) error {
			return fn(&PostgresRepository{db: tx})
		})
	}
	return fn(r)
}

// CreateProject persists a validated project using parameterized SQL.
func (r *PostgresRepository) CreateProject(ctx context.Context, p domain.Project) error {
	if err := domain.ValidateProject(p); err != nil {
		return err
	}
	_, err := r.db.ExecContext(ctx, sqlInsertProject,
		p.ID, p.Name, p.TargetDays, p.StateVersion, p.BaselineVersion, p.CRev, p.Lambda)
	return err
}

// CreateTask persists a validated task using parameterized SQL.
func (r *PostgresRepository) CreateTask(ctx context.Context, t domain.Task) error {
	if err := domain.ValidateTask(t); err != nil {
		return err
	}
	_, err := r.db.ExecContext(ctx, sqlInsertTask,
		t.ID, t.ProjectID, t.ExternalKey, t.TitleSanitized, t.TO, t.TM, t.TP, t.ProgressC, string(t.Status))
	return err
}

// AcquireNextJob claims one queued simulation job atomically via FOR UPDATE SKIP LOCKED (E06).
func (r *PostgresRepository) AcquireNextJob(ctx context.Context) (*simulation.Job, error) {
	var job simulation.Job
	var seed int64
	var iters int
	err := r.db.QueryRowContext(ctx, sqlAcquireNextJob).Scan(
		&job.ID, &job.ProjectID, &job.BaseStateVersion, &seed, &iters, &job.CorrelationRho, &job.AttemptCount,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, simulation.ErrNoQueuedJobs
	}
	if err != nil {
		return nil, fmt.Errorf("acquire simulation job: %w", err)
	}
	job.Config = simulation.Config{
		ProjectID: job.ProjectID, Seed: uint64(seed), Iterations: iters,
		CorrelationRho: job.CorrelationRho, Workers: 4,
	}
	return &job, nil
}

// CurrentStateVersion fetches the monotonic state_version for is_stale validation.
func (r *PostgresRepository) CurrentStateVersion(ctx context.Context, projectID string) (int64, error) {
	var version int64
	if err := r.db.QueryRowContext(ctx, sqlCurrentStateVersion, projectID).Scan(&version); err != nil {
		return 0, fmt.Errorf("read project state_version: %w", err)
	}
	return version, nil
}

// SaveScenario persists Monte Carlo results, compact histogram bins, and criticality indices in JSONB.
func (r *PostgresRepository) SaveScenario(ctx context.Context, rec simulation.ScenarioRecord) error {
	critJSON, err := json.Marshal(rec.Result.CritIndices)
	if err != nil {
		return fmt.Errorf("marshal crit_indices: %w", err)
	}
	distJSON := marshalCompactBins(rec.Distribution)
	_, err = r.db.ExecContext(ctx, sqlInsertScenario,
		rec.JobID, rec.ProjectID, rec.BaseStateVersion, rec.IsStale,
		rec.Result.TCPM, rec.Result.MeanF, rec.Result.MCSEMean,
		rec.Result.P50, rec.Result.P85, rec.Result.P95,
		rec.Result.ProbTarget, rec.CorrelationRho, distJSON, string(critJSON))
	return err
}

func marshalCompactBins(bins []int) string {
	if len(bins) > simulation.MaxDistributionBins {
		bins = bins[:simulation.MaxDistributionBins]
	}
	if len(bins) == 0 {
		return "[]"
	}
	b, err := json.Marshal(bins)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// MarkJobStatus transitions a simulation job to COMPLETED or FAILED.
func (r *PostgresRepository) MarkJobStatus(ctx context.Context, jobID string, status simulation.JobStatus) error {
	_, err := r.db.ExecContext(ctx, sqlMarkJobStatus, jobID, string(status))
	return err
}

// AppendAuditLog inserts an immutable audit entry (hash and seq computed by PG16 trigger).
func (r *PostgresRepository) AppendAuditLog(ctx context.Context, entry audit.LogEntry) (int64, string, error) {
	var seq int64
	var hash string
	err := r.db.QueryRowContext(ctx, sqlInsertAuditLog,
		entry.ProjectID, entry.ActorID, entry.ActionType, entry.PayloadCanonical).Scan(&seq, &hash)
	if err != nil {
		return 0, "", fmt.Errorf("append audit_log: %w", err)
	}
	return seq, hash, nil
}
