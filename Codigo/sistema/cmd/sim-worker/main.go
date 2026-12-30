package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/carlinn1/tcc-sistema/internal/simulation"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

type noopStore struct{}

func (noopStore) AcquireNextJob(_ context.Context) (*simulation.Job, error) {
	return nil, simulation.ErrNoQueuedJobs
}
func (noopStore) CurrentStateVersion(_ context.Context, _ string) (int64, error) { return 1, nil }
func (noopStore) SaveScenario(_ context.Context, _ simulation.ScenarioRecord) error { return nil }
func (noopStore) MarkJobStatus(_ context.Context, _ string, _ simulation.JobStatus) error {
	return nil
}

func initJobStore(dbURL string) (simulation.JobStore, func()) {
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
	return repo, pool.Close
}

func main() {
	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	jobStore, cleanup := initJobStore(dbURL)
	defer cleanup()

	worker, err := simulation.NewWorker(jobStore)
	if err != nil {
		log.Fatalf("[sim-worker] init error: %v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	log.Println("[sim-worker] ready (waiting for queued simulation jobs)")

	for {
		select {
		case <-ctx.Done():
			log.Println("[sim-worker] graceful shutdown complete")
			return
		case <-ticker.C:
			_, _ = worker.ProcessNext(ctx)
		}
	}
}
