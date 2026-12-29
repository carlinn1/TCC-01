package simulation

import (
	"testing"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

func TestNeedsEstimateChainPreservesPrecedence(t *testing.T) {
	tasks := []domain.Task{
		{ID: "A", ProjectID: "p1", ExternalKey: "#1", TO: 2, TM: 2, TP: 2, Status: domain.StatusTodo},
		{ID: "B", ProjectID: "p1", ExternalKey: "#2", TO: 5, TM: 5, TP: 5, Status: domain.StatusTodo, NeedsEstimate: true},
		{ID: "C", ProjectID: "p1", ExternalKey: "#3", TO: 3, TM: 3, TP: 3, Status: domain.StatusTodo},
	}
	deps := []domain.Dependency{
		{ProjectID: "p1", PredID: "A", SuccID: "B"},
		{ProjectID: "p1", PredID: "B", SuccID: "C"},
	}

	if got := CountUnestimatedActive(tasks); got != 1 {
		t.Fatalf("expected 1 unestimated active task, got %d", got)
	}

	res, err := Run(Config{ProjectID: "p1", Tasks: tasks, Deps: deps, Lambda: 4, Seed: 7, Iterations: 200, Workers: 2})
	if err != nil {
		t.Fatalf("simulation run failed: %v", err)
	}
	// Because B stays in the DAG with duration 0, A -> B -> C preserves precedence: total = 2 + 0 + 3 = 5.0
	if res.TCPM < 4.99 || res.TCPM > 5.01 {
		t.Fatalf("expected TCPM=5.0 preserving A->B->C with B=0, got %.4f", res.TCPM)
	}
	if res.P50 < 4.99 || res.P50 > 5.01 {
		t.Fatalf("expected P50=5.0, got %.4f", res.P50)
	}
}
