package simulation

import (
	"context"
	"math"
	"testing"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

func diamondNetwork() ([]domain.Task, []domain.Dependency, []domain.Risk) {
	tasks := []domain.Task{
		{ID: "T1", ProjectID: "p1", TO: 2, TM: 3, TP: 5, Status: domain.StatusTodo},
		{ID: "T2", ProjectID: "p1", TO: 4, TM: 5, TP: 9, Status: domain.StatusTodo},
		{ID: "T3", ProjectID: "p1", TO: 3, TM: 5, TP: 10, Status: domain.StatusTodo},
		{ID: "T4", ProjectID: "p1", TO: 1, TM: 2, TP: 4, Status: domain.StatusTodo},
	}
	deps := []domain.Dependency{
		{ProjectID: "p1", PredID: "T1", SuccID: "T2"},
		{ProjectID: "p1", PredID: "T1", SuccID: "T3"},
		{ProjectID: "p1", PredID: "T2", SuccID: "T4"},
		{ProjectID: "p1", PredID: "T3", SuccID: "T4"},
	}
	risks := []domain.Risk{
		{ID: "R1", ProjectID: "p1", TaskID: "T3", ProbP: 0.30, ImpactDays: 2.0, IsActive: true},
		{ID: "R_INACTIVE", ProjectID: "p1", TaskID: "T2", ProbP: 1.0, ImpactDays: 50.0, IsActive: false},
	}
	return tasks, deps, risks
}

func TestReproducibilityAcrossWorkersRNF08(t *testing.T) {
	tasks, deps, risks := diamondNetwork()
	base := Config{ProjectID: "p1", Tasks: tasks, Deps: deps, Risks: risks, Seed: 42, Iterations: 2000, Workers: 1}
	r1, err := Run(base)
	if err != nil {
		t.Fatalf("Run(1) failed: %v", err)
	}
	for _, w := range []int{4, 16} {
		cfg := base
		cfg.Workers = w
		rw, err := Run(cfg)
		if err != nil {
			t.Fatalf("Run(%d) failed: %v", w, err)
		}
		if rw.MeanF != r1.MeanF || rw.P50 != r1.P50 || rw.P85 != r1.P85 || rw.P95 != r1.P95 {
			t.Fatalf("RNF08 drift with %d workers: got (%v,%v,%v,%v) want (%v,%v,%v,%v)",
				w, rw.MeanF, rw.P50, rw.P85, rw.P95, r1.MeanF, r1.P50, r1.P85, r1.P95)
		}
	}
}

func TestDegeneratePERTAndCancelledTask(t *testing.T) {
	tasks := []domain.Task{
		{ID: "T1", ProjectID: "p1", TO: 5, TM: 5, TP: 5, Status: domain.StatusTodo},
		{ID: "T2", ProjectID: "p1", TO: 10, TM: 10, TP: 10, Status: domain.StatusCancelled},
	}
	res, err := Run(Config{ProjectID: "p1", Tasks: tasks, Seed: 7, Iterations: 100, Workers: 2})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if math.IsNaN(res.MeanF) || res.MeanF != 5.0 || res.MCSEMean != 0.0 {
		t.Fatalf("expected exact 5.0 with 0 MCSE, got mean=%v mcse=%v", res.MeanF, res.MCSEMean)
	}
}

func TestCRNOrderInvarianceAndRiskMitigation(t *testing.T) {
	tasks, deps, risks := diamondNetwork()
	baseCfg := Config{ProjectID: "p1", Tasks: tasks, Deps: deps, Risks: risks, Seed: 42, Iterations: 2000, Workers: 4}

	// Permuted slice order must yield zero delta (GF-03, GF-07)
	permuted := []domain.Task{tasks[3], tasks[1], tasks[0], tasks[2]}
	sameDiff, err := CompareCRN(baseCfg, Config{ProjectID: "p1", Tasks: permuted, Deps: deps, Risks: risks, Workers: 4})
	if err != nil {
		t.Fatalf("CompareCRN(permuted) failed: %v", err)
	}
	if sameDiff.DeltaMeanF != 0 || sameDiff.DeltaP85 != 0 || sameDiff.DeltaCritIndices["T3"] != 0 {
		t.Fatalf("CRN must be order-invariant, got %+v", sameDiff)
	}

	// Mitigating R1 must reduce MeanF, P85, and T3 criticality
	mitigatedCfg := baseCfg
	mitigatedCfg.Risks = nil
	diff, err := CompareCRN(baseCfg, mitigatedCfg)
	if err != nil {
		t.Fatalf("CompareCRN(mitigated) failed: %v", err)
	}
	if diff.DeltaMeanF >= 0 || diff.DeltaP85 >= 0 {
		t.Fatalf("expected negative deltas after mitigating R1, got %+v", diff)
	}
	if diff.DeltaCritIndices["T3"] >= 0 {
		t.Fatalf("expected negative DeltaCritIndices for T3 after mitigating R1, got %+v", diff.DeltaCritIndices)
	}
}

type fakeJobStore struct {
	job            *Job
	currentVersion int64
	saved          *ScenarioRecord
	lastStatus     JobStatus
}

func (f *fakeJobStore) AcquireNextJob(_ context.Context) (*Job, error) {
	if f.job == nil {
		return nil, ErrNoQueuedJobs
	}
	return f.job, nil
}
func (f *fakeJobStore) CurrentStateVersion(_ context.Context, _ string) (int64, error) {
	return f.currentVersion, nil
}
func (f *fakeJobStore) SaveScenario(_ context.Context, rec ScenarioRecord) error {
	f.saved = &rec
	return nil
}
func (f *fakeJobStore) MarkJobStatus(_ context.Context, _ string, status JobStatus) error {
	f.lastStatus = status
	return nil
}

func TestWorkerFreshAndStaleAlerts(t *testing.T) {
	tasks, deps, risks := diamondNetwork()
	cfg := Config{ProjectID: "p1", Tasks: tasks, Deps: deps, Risks: risks, Seed: 42, Iterations: 500, Workers: 2}
	store := &fakeJobStore{
		job:            &Job{ID: "j1", ProjectID: "p1", BaseStateVersion: 3, Config: cfg, TargetDays: 11.0, CritThreshold: 0.50},
		currentVersion: 3,
	}
	w, _ := NewWorker(store)
	rec, err := w.ProcessNext(context.Background())
	if err != nil || store.lastStatus != JobCompleted || rec.IsStale || len(rec.Alerts) == 0 {
		t.Fatalf("expected COMPLETED fresh scenario with RF12 alerts, got err=%v status=%s rec=%+v", err, store.lastStatus, rec)
	}

	store.currentVersion = 4
	recStale, err := w.ProcessNext(context.Background())
	if err != nil || !recStale.IsStale || len(recStale.Alerts) != 0 {
		t.Fatalf("expected stale scenario with suppressed alerts, got err=%v rec=%+v", err, recStale)
	}
}

func TestWorkerMarksFailedOnInvalidJob(t *testing.T) {
	store := &fakeJobStore{
		job:            &Job{ID: "j2", ProjectID: "p1", BaseStateVersion: 1, Config: Config{ProjectID: "p1", Iterations: 0}},
		currentVersion: 1,
	}
	w, _ := NewWorker(store)
	if _, err := w.ProcessNext(context.Background()); err == nil || store.lastStatus != JobFailed {
		t.Fatalf("expected FAILED status on invalid job, got err=%v status=%s", err, store.lastStatus)
	}
}
