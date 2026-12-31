package api

import (
	"context"
	"log"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/simulation"
	"github.com/carlinn1/tcc-sistema/internal/storage"
	"github.com/carlinn1/tcc-sistema/internal/webhook"
)

const webhookEnqueueTimeout = 10 * time.Second

func (s *Server) initWebhookDebouncer(parent context.Context, window time.Duration) {
	if window <= 0 {
		window = webhook.DefaultDebounceWindow
	}
	s.webhookDebouncer = webhook.NewDebouncer(parent, window, s.fireDebouncedSimulation)
}

// StartWebhookDebouncer binds the 30s simulation debouncer and CI AI worker to a shutdown context (GF-06, GF-15).
func (s *Server) StartWebhookDebouncer(parent context.Context) {
	s.initWebhookDebouncer(parent, webhook.DefaultDebounceWindow)
	if s.ciAITrigger != nil {
		s.ciAITrigger.start(parent)
	}
}

// StopWebhookDebouncer cancels pending timers and drains active debounce/AI callbacks before pool.Close (GF-06, GF-15).
func (s *Server) StopWebhookDebouncer() {
	s.webhookDebouncer.Stop()
	if s.ciAITrigger != nil {
		s.ciAITrigger.stop()
	}
}

func (s *Server) scheduleDebouncedRecalc(projectID string) {
	if s.webhookDebouncer == nil || projectID == "" {
		return
	}
	s.webhookDebouncer.Schedule(projectID)
}

func (s *Server) fireDebouncedSimulation(rootCtx context.Context, projectID string) {
	if s.pg == nil {
		return
	}
	sq, ok := s.pg.(simulationQueuePersister)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(rootCtx, webhookEnqueueTimeout)
	defer cancel()
	proj, ok := s.lookupProjectByID(ctx, projectID)
	if !ok {
		return
	}
	rho, err := defaultCorrelationRho()
	if err != nil {
		log.Printf("[webhook-debounce] invalid SIM_CORRELATION_RHO project=%s: %v", projectID, err)
		return
	}
	_, _, err = sq.EnqueueSimulationJob(ctx, newDebouncedJobInput(projectID, proj.StateVersion, rho))
	if err != nil {
		log.Printf("[webhook-debounce] enqueue failed project=%s: %v", projectID, err)
	}
}

func (s *Server) lookupProjectByID(ctx context.Context, projectID string) (projectStateMeta, bool) {
	pp, ok := s.pg.(projectByIDPersister)
	if !ok {
		return projectStateMeta{}, false
	}
	p, err := pp.GetProject(ctx, projectID)
	if err != nil {
		return projectStateMeta{}, false
	}
	return projectStateMeta{StateVersion: max(p.StateVersion, 1)}, true
}

type projectStateMeta struct {
	StateVersion int64
}

func newDebouncedJobInput(projectID string, stateVersion int64, rho float64) storage.EnqueueJobInput {
	return storage.EnqueueJobInput{
		ID: newUUIDv4(), ProjectID: projectID, BaseStateVersion: stateVersion,
		Seed: int64(simulation.DefaultSeed), Iterations: simulation.DefaultIterations, CorrelationRho: rho,
	}
}
