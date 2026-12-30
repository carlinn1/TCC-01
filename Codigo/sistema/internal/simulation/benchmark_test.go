package simulation

import (
	"fmt"
	"testing"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

func buildSynthetic200Network() ([]domain.Task, []domain.Dependency) {
	const numTasks = 200
	tasks := make([]domain.Task, numTasks)
	for i := range numTasks {
		tasks[i] = domain.Task{
			ID: fmt.Sprintf("task-%03d", i+1), ProjectID: "bench",
			ExternalKey: fmt.Sprintf("#%d", i+1),
			TO: 1.0 + float64(i%4), TM: 3.0 + float64(i%5), TP: 7.0 + float64(i%6),
			Status: domain.StatusTodo,
		}
	}
	deps := make([]domain.Dependency, 0, 300)
	for i := range numTasks - 1 {
		deps = append(deps, domain.Dependency{ProjectID: "bench", PredID: tasks[i].ID, SuccID: tasks[i+1].ID})
	}
	for i := 0; len(deps) < 300; i++ {
		deps = append(deps, domain.Dependency{ProjectID: "bench", PredID: tasks[i].ID, SuccID: tasks[i+2].ID})
	}
	return tasks, deps
}

func corrEntry(i, j int, rho float64) float64 {
	if i == j {
		return 1.0
	}
	return rho
}

func buildEquicorrMatrix(n int, rho float64) [][]float64 {
	m := make([][]float64, n)
	for i := range n {
		m[i] = make([]float64, n)
		for j := range n {
			m[i][j] = corrEntry(i, j, rho)
		}
	}
	return m
}

func BenchmarkMonteCarlo200Tasks10k(b *testing.B) {
	tasks, deps := buildSynthetic200Network()
	cfg := Config{ProjectID: "bench", Tasks: tasks, Deps: deps, Lambda: 4.0, TargetDays: 600, Seed: DefaultSeed, Iterations: DefaultIterations, Workers: 4}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Run(cfg); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMonteCarlo200Tasks10kCopulaRho05(b *testing.B) {
	tasks, deps := buildSynthetic200Network()
	cfg := Config{ProjectID: "bench", Tasks: tasks, Deps: deps, Lambda: 4.0, TargetDays: 600, CorrelationRho: 0.50, Seed: DefaultSeed, Iterations: DefaultIterations, Workers: 4}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Run(cfg); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMonteCarloCholesky(b *testing.B) {
	tasks, deps := buildSynthetic200Network()
	corr := buildEquicorrMatrix(len(tasks), 0.30)
	cfg := Config{ProjectID: "bench", Tasks: tasks, Deps: deps, Lambda: 4.0, TargetDays: 600, CorrMatrix: corr, Seed: DefaultSeed, Iterations: DefaultIterations, Workers: 4}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Run(cfg); err != nil {
			b.Fatal(err)
		}
	}
}
