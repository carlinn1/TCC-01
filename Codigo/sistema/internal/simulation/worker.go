package simulation

import (
	"context"
	"errors"
	"time"
)

// JobStatus mirrors simulation_jobs.status in PostgreSQL 16.
type JobStatus string

const (
	JobQueued    JobStatus = "QUEUED"
	JobRunning   JobStatus = "RUNNING"
	JobCompleted JobStatus = "COMPLETED"
	JobFailed    JobStatus = "FAILED"
)

// Job represents a queued simulation task acquired via SELECT ... FOR UPDATE SKIP LOCKED.
type Job struct {
	ID               string
	ProjectID        string
	BaseStateVersion int64
	AttemptCount     int
	CorrelationRho   float64
	Config           Config
	TargetDays       float64
	CritThreshold    float64
}

// ScenarioRecord is persisted to simulation_scenarios.
type ScenarioRecord struct {
	JobID            string
	ProjectID        string
	BaseStateVersion int64
	IsStale          bool
	CorrelationRho   float64
	Result           Result
	Distribution     []int
	Alerts           []Alert
	FinishedAt       time.Time
}

// JobStore abstracts PostgreSQL SKIP LOCKED queue and scenario persistence (E06).
type JobStore interface {
	AcquireNextJob(ctx context.Context) (*Job, error)
	CurrentStateVersion(ctx context.Context, projectID string) (int64, error)
	SaveScenario(ctx context.Context, rec ScenarioRecord) error
	MarkJobStatus(ctx context.Context, jobID string, status JobStatus) error
}

// CompleteJobInput groups arguments for atomic completion persistence (R15).
type CompleteJobInput struct {
	Rec           *ScenarioRecord
	TargetDays    float64
	CritThreshold float64
}

// AtomicJobStore optionally persists scenario completion and job status inside one ACID tx (GF-03).
type AtomicJobStore interface {
	CompleteJobTx(ctx context.Context, in CompleteJobInput) error
	FailJob(ctx context.Context, jobID, errMsg string) error
}

// ErrNoQueuedJobs signals an empty queue.
var ErrNoQueuedJobs = errors.New("no queued simulation jobs")

// Worker executes queued Monte Carlo jobs and evaluates deterministic RF12 alerts (GF-06).
type Worker struct {
	store JobStore
}

// NewWorker constructs a Simulation Worker.
func NewWorker(store JobStore) (*Worker, error) {
	if store == nil {
		return nil, errors.New("job store is required")
	}
	return &Worker{store: store}, nil
}

// ProcessNext acquires one job, runs Monte Carlo, re-checks state_version for is_stale, and persists.
func (w *Worker) ProcessNext(ctx context.Context) (*ScenarioRecord, error) {
	job, err := w.store.AcquireNextJob(ctx)
	if err != nil {
		return nil, err
	}
	res, err := Run(job.Config)
	if err != nil {
		w.markFailed(ctx, job.ID, err.Error())
		return nil, err
	}
	return w.persistScenario(ctx, job, res)
}

func (w *Worker) markFailed(ctx context.Context, jobID, reason string) {
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if atomic, ok := w.store.(AtomicJobStore); ok {
		_ = atomic.FailJob(persistCtx, jobID, reason)
		return
	}
	_ = w.store.MarkJobStatus(persistCtx, jobID, JobFailed)
}

func (w *Worker) persistScenario(ctx context.Context, job *Job, res Result) (*ScenarioRecord, error) {
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	rec := ScenarioRecord{
		JobID: job.ID, ProjectID: job.ProjectID, BaseStateVersion: job.BaseStateVersion,
		CorrelationRho: job.CorrelationRho, Result: res,
		Distribution: ComputeHistogramBins(res.Samples, DefaultDistributionBins),
		FinishedAt:   time.Now().UTC(),
	}
	if atomic, ok := w.store.(AtomicJobStore); ok {
		if err := atomic.CompleteJobTx(persistCtx, CompleteJobInput{Rec: &rec, TargetDays: job.TargetDays, CritThreshold: job.CritThreshold}); err != nil {
			w.markFailed(ctx, job.ID, err.Error())
			return nil, err
		}
		return &rec, nil
	}
	return w.persistNonAtomic(persistCtx, job, rec)
}

func (w *Worker) persistNonAtomic(ctx context.Context, job *Job, rec ScenarioRecord) (*ScenarioRecord, error) {
	currentVersion, err := w.store.CurrentStateVersion(ctx, job.ProjectID)
	if err != nil {
		w.markFailed(ctx, job.ID, err.Error())
		return nil, err
	}
	rec.IsStale = job.BaseStateVersion < currentVersion
	rec.Alerts = EvaluateAlerts(rec.Result, AlertPolicy{TargetDays: job.TargetDays, CritThreshold: job.CritThreshold, IsStale: rec.IsStale})
	if err := w.store.SaveScenario(ctx, rec); err != nil {
		w.markFailed(ctx, job.ID, err.Error())
		return nil, err
	}
	if err := w.store.MarkJobStatus(ctx, job.ID, JobCompleted); err != nil {
		return nil, err
	}
	return &rec, nil
}
