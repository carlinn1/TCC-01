package main

import (
	"context"
	"errors"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/carlinn1/tcc-sistema/internal/simulation"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

const (
	workerPollInterval    = 2 * time.Second
	workerReclaimInterval = 30 * time.Second
	workerHeartbeatEvery  = 60 * time.Second
	workerShutdownTimeout = 25 * time.Second
)

type workerStore interface {
	simulation.JobStore
	simulation.AtomicJobStore
	ReclaimStaleRunningJobs(ctx context.Context, maxAge time.Duration) (int64, int64, error)
	HeartbeatJob(ctx context.Context, jobID string) error
}

type noopStore struct{}

func (noopStore) AcquireNextJob(_ context.Context) (*simulation.Job, error) {
	return nil, simulation.ErrNoQueuedJobs
}
func (noopStore) CurrentStateVersion(_ context.Context, _ string) (int64, error) { return 1, nil }
func (noopStore) SaveScenario(_ context.Context, _ simulation.ScenarioRecord) error { return nil }
func (noopStore) MarkJobStatus(_ context.Context, _ string, _ simulation.JobStatus) error {
	return nil
}
func (noopStore) ReclaimStaleRunningJobs(_ context.Context, _ time.Duration) (int64, int64, error) {
	return 0, 0, nil
}
func (noopStore) HeartbeatJob(_ context.Context, _ string) error { return nil }
func (noopStore) CompleteJobTx(_ context.Context, _ simulation.CompleteJobInput) error {
	return nil
}
func (noopStore) FailJob(_ context.Context, _, _ string) error { return nil }

type hydratingAdapter struct {
	*storage.PostgresRepository
}

func (h hydratingAdapter) AcquireNextJob(ctx context.Context) (*simulation.Job, error) {
	return h.AcquireAndHydrateJob(ctx)
}

func validateStartupCorrelationEnv() {
	raw := strings.TrimSpace(os.Getenv("SIM_CORRELATION_RHO"))
	if raw == "" {
		return
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || simulation.ValidateCorrelationRho(v) != nil {
		log.Fatalf("[sim-worker] invalid SIM_CORRELATION_RHO=%q (must be finite in [0, 0.99])", raw)
	}
}

func initJobStore(dbURL string) (workerStore, func()) {
	if dbURL == "" {
		log.Println("[sim-worker] DATABASE_URL not set; using noopStore (dev offline)")
		return noopStore{}, func() {}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		log.Fatalf("[sim-worker] pgxpool.New failed: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		log.Fatalf("[sim-worker] postgres ping failed: %v", err)
	}
	adapter, err := storage.NewPgxAdapter(pool)
	if err != nil {
		pool.Close()
		log.Fatalf("[sim-worker] pgx adapter failed: %v", err)
	}
	repo, err := storage.NewPostgresRepository(adapter)
	if err != nil {
		pool.Close()
		log.Fatalf("[sim-worker] postgres repository failed: %v", err)
	}
	log.Println("[sim-worker] connected to PostgreSQL 16 via restricted runtime role")
	return hydratingAdapter{repo}, pool.Close
}

func drainQueue(ctx context.Context, store *heartbeatStore, worker *simulation.Worker) {
	for ctx.Err() == nil {
		hbCtx, cancelHB := context.WithCancel(context.WithoutCancel(ctx))
		rec, err := worker.ProcessNext(hbCtx)
		cancelHB()
		if errors.Is(err, simulation.ErrNoQueuedJobs) {
			return
		}
		if err != nil {
			log.Printf("[sim-worker] job processing error: %v", err)
			return
		}
		log.Printf("[sim-worker] completed job=%s project=%s stale=%v p85=%.2f prob=%.3f",
			rec.JobID, rec.ProjectID, rec.IsStale, rec.Result.P85, rec.Result.ProbTarget)
	}
}

type heartbeatStore struct {
	workerStore
	wg sync.WaitGroup
}

func (h *heartbeatStore) AcquireNextJob(ctx context.Context) (*simulation.Job, error) {
	job, err := h.workerStore.AcquireNextJob(ctx)
	if err != nil {
		return nil, err
	}
	h.wg.Add(1)
	go h.sendHeartbeats(ctx, job.ID)
	return job, nil
}

func (h *heartbeatStore) sendHeartbeats(ctx context.Context, jobID string) {
	defer h.wg.Done()
	t := time.NewTicker(workerHeartbeatEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_ = h.workerStore.HeartbeatJob(bg, jobID)
			cancel()
		}
	}
}

func handleReclaimTick(ctx context.Context, store *heartbeatStore) {
	req, fail, err := store.ReclaimStaleRunningJobs(ctx, storage.DefaultStaleRunningAge)
	if err != nil {
		log.Printf("[sim-worker] reclaim error: %v", err)
		return
	}
	if req > 0 || fail > 0 {
		log.Printf("[sim-worker] reclaimed requeued=%d failed_poison=%d", req, fail)
	}
}

func runWorkerLoop(ctx context.Context, store *heartbeatStore, worker *simulation.Worker) {
	poll := time.NewTicker(workerPollInterval)
	reclaim := time.NewTicker(workerReclaimInterval)
	defer poll.Stop()
	defer reclaim.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-reclaim.C:
			handleReclaimTick(ctx, store)
		case <-poll.C:
			drainQueue(ctx, store, worker)
		}
	}
}

func main() {
	validateStartupCorrelationEnv()
	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	rawStore, cleanup := initJobStore(dbURL)
	defer cleanup()

	store := &heartbeatStore{workerStore: rawStore}
	worker, err := simulation.NewWorker(store)
	if err != nil {
		log.Fatalf("[sim-worker] init error: %v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	log.Println("[sim-worker] ready (SKIP LOCKED queue + reclaim + graceful shutdown)")
	runWorkerLoop(ctx, store, worker)

	done := make(chan struct{})
	go func() {
		store.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		log.Println("[sim-worker] graceful shutdown complete")
	case <-time.After(workerShutdownTimeout):
		log.Println("[sim-worker] graceful shutdown timeout reached")
	}
}
