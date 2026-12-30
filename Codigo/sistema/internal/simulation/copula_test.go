package simulation

import (
	"math"
	"testing"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

type betaInverseCase struct {
	a, b float64
	us   []float64
}

func assertBetaInverseCase(t *testing.T, tc betaInverseCase) {
	t.Helper()
	for _, u := range tc.us {
		x := InverseRegularizedIncompleteBeta(u, tc.a, tc.b)
		got := RegularizedIncompleteBeta(x, tc.a, tc.b)
		if math.IsNaN(x) || x < 0 || x > 1 || math.Abs(got-u) > 1e-9 {
			t.Fatalf("a=%.1f b=%.1f u=%g: x=%g I_x=%.12f", tc.a, tc.b, u, x, got)
		}
	}
}

func TestInverseRegularizedIncompleteBetaHybridAccuracy(t *testing.T) {
	cases := []struct{ a, b float64 }{
		{1.0, 5.0}, {2.0, 4.0}, {4.0, 2.0}, {0.5, 5.0}, {10.0, 1.2},
	}
	us := []float64{1e-9, 0.001, 0.05, 0.25, 0.5, 0.75, 0.95, 0.999, 1.0 - 1e-9}
	for _, c := range cases {
		assertBetaInverseCase(t, betaInverseCase{a: c.a, b: c.b, us: us})
	}
}

func TestCholeskyRejectsNonPSDAndOversizedMatrices(t *testing.T) {
	nonPSD := [][]float64{
		{1.0, 0.9, 0.9},
		{0.9, 1.0, -0.9},
		{0.9, -0.9, 1.0},
	}
	if _, err := CholeskyLower(nonPSD); err == nil {
		t.Fatal("expected error for non-PSD correlation matrix")
	}
	asym := [][]float64{{1.0, 0.4}, {0.1, 1.0}}
	if _, err := CholeskyLower(asym); err == nil {
		t.Fatal("expected error for asymmetric correlation matrix")
	}
	big := make([][]float64, MaxCholeskyDim+1)
	if _, err := CholeskyLower(big); err == nil {
		t.Fatal("expected error for matrix exceeding MaxCholeskyDim")
	}
	if err := ValidateCorrelationRho(math.NaN()); err == nil {
		t.Fatal("expected error for NaN rho")
	}
	if err := ValidateCorrelationRho(1.0); err == nil {
		t.Fatal("expected error for rho=1.0")
	}
}

type choleskyPermCase struct {
	tasksA []domain.Task
	tasksB []domain.Task
	corrA  [][]float64
	corrB  [][]float64
	deps   []domain.Dependency
}

func assertCholeskyPermInvariant(t *testing.T, tc choleskyPermCase) {
	t.Helper()
	cA, err := Run(Config{ProjectID: "p1", Tasks: tc.tasksA, Deps: tc.deps, Lambda: 4.0, TargetDays: 12.0, Seed: DefaultSeed, Iterations: 2000, CorrMatrix: tc.corrA, Workers: 4})
	if err != nil {
		t.Fatalf("cholesky A failed: %v", err)
	}
	cB, err := Run(Config{ProjectID: "p1", Tasks: tc.tasksB, Deps: tc.deps, Lambda: 4.0, TargetDays: 12.0, Seed: DefaultSeed, Iterations: 2000, CorrMatrix: tc.corrB, Workers: 4})
	if err != nil {
		t.Fatalf("cholesky B failed: %v", err)
	}
	if cA.MeanF != cB.MeanF || cA.P85 != cB.P85 {
		t.Fatalf("permuted task slice changed Cholesky result: A=%v B=%v", cA.P85, cB.P85)
	}
}

func TestCopulaDeterminismAcrossWorkersAndPermutedMatrix(t *testing.T) {
	tasksA := []domain.Task{
		{ID: "t2", ProjectID: "p1", ExternalKey: "#2", TO: 2, TM: 4, TP: 8, Status: domain.StatusTodo},
		{ID: "t1", ProjectID: "p1", ExternalKey: "#1", TO: 1, TM: 3, TP: 7, Status: domain.StatusTodo},
	}
	deps := []domain.Dependency{{ProjectID: "p1", PredID: "t1", SuccID: "t2"}}
	base := Config{ProjectID: "p1", Tasks: tasksA, Deps: deps, Lambda: 4.0, TargetDays: 9.0, Seed: DefaultSeed, Iterations: DefaultIterations, CorrelationRho: 0.50}
	r1, err := Run(withWorkers(base, 1))
	if err != nil {
		t.Fatalf("1 worker failed: %v", err)
	}
	r4, _ := Run(withWorkers(base, 4))
	r16, _ := Run(withWorkers(base, 16))
	if r1.MeanF != r4.MeanF || r1.P85 != r16.P85 || r1.ProbTarget != r16.ProbTarget {
		t.Fatalf("non-deterministic copula across workers: r1=%v r4=%v r16=%v", r1.P85, r4.P85, r16.P85)
	}
	if r1.ProbTarget <= 0 || r1.ProbTarget >= 1 {
		t.Fatalf("expected non-trivial ProbTarget in (0,1), got %v", r1.ProbTarget)
	}
	tasks3A := []domain.Task{
		tasksA[0], // index 0 = t2
		tasksA[1], // index 1 = t1
		{ID: "t3", ProjectID: "p1", ExternalKey: "#3", TO: 1, TM: 2, TP: 9, Status: domain.StatusTodo}, // index 2 = t3
	}
	corr3A := [][]float64{
		{1.0, 0.75, 0.20},
		{0.75, 1.0, 0.45},
		{0.20, 0.45, 1.0},
	}
	// tasks3B = [t3(2), t2(0), t1(1)] with matching permuted corr3B (distinct off-diagonals prove permuteCorrMatrix).
	tasks3B := []domain.Task{tasks3A[2], tasks3A[0], tasks3A[1]}
	corr3B := [][]float64{
		{1.0, 0.20, 0.45},
		{0.20, 1.0, 0.75},
		{0.45, 0.75, 1.0},
	}
	deps3 := []domain.Dependency{
		{ProjectID: "p1", PredID: "t1", SuccID: "t2"},
		{ProjectID: "p1", PredID: "t2", SuccID: "t3"},
	}
	assertCholeskyPermInvariant(t, choleskyPermCase{tasksA: tasks3A, tasksB: tasks3B, corrA: corr3A, corrB: corr3B, deps: deps3})
}

func withWorkers(cfg Config, w int) Config {
	cfg.Workers = w
	return cfg
}

func TestCopulaEmpiricalPositiveCorrelation(t *testing.T) {
	t1 := domain.Task{ID: "t1", ProjectID: "p1", ExternalKey: "#1", TO: 2, TM: 4, TP: 8, Status: domain.StatusTodo}
	t2 := domain.Task{ID: "t2", ProjectID: "p1", ExternalKey: "#2", TO: 2, TM: 4, TP: 8, Status: domain.StatusTodo}
	g, err := compileGraph(Config{ProjectID: "p1", Tasks: []domain.Task{t1, t2}, CorrelationRho: 0.50, Lambda: 4.0})
	if err != nil {
		t.Fatal(err)
	}
	const n = 4000
	xs, ys := make([]float64, n), make([]float64, n)
	wb := workerBuf{durs: make([]float64, 2), eps: make([]float64, 2)}
	factors := [2]float64{math.Sqrt(0.50), math.Sqrt(0.50)}
	for k := range n {
		sampleTaskDurations(sampleIterInput{g: g, wb: &wb, iterSeed: DeriveIterationSeed(DefaultSeed, k), useEquicorr: true, factors: factors})
		xs[k], ys[k] = wb.durs[0], wb.durs[1]
	}
	r := pearsonCorr(xs, ys)
	if r <= 0.35 {
		t.Fatalf("expected empirical copula correlation > 0.35, got %.3f", r)
	}
}

func pearsonCorr(xs, ys []float64) float64 {
	mx, my := kahanMean(xs), kahanMean(ys)
	var num, dx2, dy2 float64
	for i := range xs {
		dx, dy := xs[i]-mx, ys[i]-my
		num += dx * dy
		dx2 += dx * dx
		dy2 += dy * dy
	}
	return num / math.Sqrt(dx2*dy2)
}

func TestCompareCRNPreservesCopulaAndProbTarget(t *testing.T) {
	tasks := []domain.Task{
		{ID: "t1", ProjectID: "p1", ExternalKey: "#1", TO: 2, TM: 4, TP: 6, Status: domain.StatusTodo},
		{ID: "t2", ProjectID: "p1", ExternalKey: "#2", TO: 3, TM: 5, TP: 9, Status: domain.StatusTodo},
	}
	alt := append([]domain.Task(nil), tasks...)
	alt[1].TO, alt[1].TM, alt[1].TP = 6, 9, 14
	baseCfg := Config{ProjectID: "p1", Tasks: tasks, Deps: []domain.Dependency{{ProjectID: "p1", PredID: "t1", SuccID: "t2"}}, Lambda: 4.0, TargetDays: 12.0, CorrelationRho: 0.30, Seed: DefaultSeed, Iterations: 2000, Workers: 4}
	altCfg := Config{ProjectID: "p1", Tasks: alt, Deps: baseCfg.Deps, Lambda: 4.0, Workers: 4}
	diff, err := CompareCRN(baseCfg, altCfg)
	if err != nil {
		t.Fatalf("CompareCRN failed: %v", err)
	}
	if diff.DeltaP85 <= 0 || diff.DeltaProbTarget >= 0 {
		t.Fatalf("expected worse P85 and lower ProbTarget, got %+v", diff)
	}
}
