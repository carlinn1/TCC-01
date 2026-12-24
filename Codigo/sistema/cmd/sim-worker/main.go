package main

import (
	"context"
	"log"
	"os/signal"
	"syscall"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/simulation"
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

func main() {
	worker, err := simulation.NewWorker(noopStore{})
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
