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
	Result           Result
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
		_ = w.store.MarkJobStatus(ctx, job.ID, JobFailed)
		return nil, err
	}
	return w.persistScenario(ctx, job, res)
}

func (w *Worker) persistScenario(ctx context.Context, job *Job, res Result) (*ScenarioRecord, error) {
	currentVersion, err := w.store.CurrentStateVersion(ctx, job.ProjectID)
	if err != nil {
		_ = w.store.MarkJobStatus(ctx, job.ID, JobFailed)
		return nil, err
	}
	isStale := job.BaseStateVersion < currentVersion
	rec := ScenarioRecord{
		JobID:            job.ID,
		ProjectID:        job.ProjectID,
		BaseStateVersion: job.BaseStateVersion,
		IsStale:          isStale,
		Result:           res,
		Alerts:           EvaluateAlerts(res, AlertPolicy{TargetDays: job.TargetDays, CritThreshold: job.CritThreshold, IsStale: isStale}),
		FinishedAt:       time.Now().UTC(),
	}
	if err := w.store.SaveScenario(ctx, rec); err != nil {
		_ = w.store.MarkJobStatus(ctx, job.ID, JobFailed)
		return nil, err
	}
	_ = w.store.MarkJobStatus(ctx, job.ID, JobCompleted)
	return &rec, nil
}
