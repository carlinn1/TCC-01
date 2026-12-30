package simulation

import (
	"errors"
	"sort"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

type compiledRisk struct {
	taskIdx int
	prob    float64
	impact  float64
	seedKey uint64
}

type compiledGraph struct {
	tasks       []domain.Task
	order       []int
	preds       [][]int
	succs       [][]int
	isActive    []bool
	params      []taskBetaParams
	taskKeys    []uint64
	latentKey   uint64
	risks       []compiledRisk
	choleskyL   [][]float64
	useCholesky bool
}

func sortTasksWithPerm(src []domain.Task) ([]domain.Task, []int) {
	perm := make([]int, len(src))
	for i := range perm {
		perm[i] = i
	}
	sort.Slice(perm, func(i, j int) bool { return src[perm[i]].ID < src[perm[j]].ID })
	sorted := make([]domain.Task, len(src))
	for i, orig := range perm {
		sorted[i] = src[orig]
	}
	return sorted, perm
}

func compileGraph(cfg Config) (*compiledGraph, error) {
	if err := domain.ValidateDAG(cfg.ProjectID, cfg.Tasks, cfg.Deps); err != nil {
		return nil, err
	}
	if err := ValidateCorrelationRho(cfg.CorrelationRho); err != nil {
		return nil, err
	}
	tasks, perm := sortTasksWithPerm(cfg.Tasks)
	choleskyL, err := buildSortedCholesky(cfg.CorrMatrix, perm, len(tasks))
	if err != nil {
		return nil, err
	}
	idxByID := make(map[string]int, len(tasks))
	for i, t := range tasks {
		idxByID[t.ID] = i
	}
	preds, succs := buildAdjacency(len(tasks), idxByID, cfg.Deps)
	isActive, params, taskKeys := precomputeTaskArrays(tasks, cfg.Lambda)
	return &compiledGraph{
		tasks: tasks, order: topoOrder(len(tasks), preds, succs),
		preds: preds, succs: succs, isActive: isActive, params: params,
		taskKeys: taskKeys, latentKey: EntitySeedKey(latentFactorKey),
		risks: compileRisks(cfg.Risks, idxByID), choleskyL: choleskyL, useCholesky: len(choleskyL) > 0,
	}, nil
}

func buildSortedCholesky(corr [][]float64, perm []int, n int) ([][]float64, error) {
	if len(corr) == 0 {
		return nil, nil
	}
	if len(corr) != n {
		return nil, errors.New("correlation matrix dimension must match task count")
	}
	if err := validateCorrelationMatrix(corr); err != nil {
		return nil, err
	}
	return CholeskyLower(permuteCorrMatrix(corr, perm))
}

func precomputeTaskArrays(tasks []domain.Task, lambda float64) ([]bool, []taskBetaParams, []uint64) {
	n := len(tasks)
	isActive := make([]bool, n)
	params := make([]taskBetaParams, n)
	keys := make([]uint64, n)
	for i, t := range tasks {
		isActive[i] = !t.NeedsEstimate && t.Status != domain.StatusCancelled && t.Status != domain.StatusDone && t.ProgressC < 1.0
		params[i] = buildTaskBetaParams(t, lambda)
		keys[i] = EntitySeedKey("TASK:" + t.ID)
	}
	return isActive, params, keys
}

func compileRisks(risks []domain.Risk, idxByID map[string]int) []compiledRisk {
	sorted := append([]domain.Risk(nil), risks...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	out := make([]compiledRisk, 0, len(sorted))
	for _, r := range sorted {
		if !r.IsActive {
			continue
		}
		if idx, ok := idxByID[r.TaskID]; ok {
			out = append(out, compiledRisk{taskIdx: idx, prob: r.ProbP, impact: r.ImpactDays, seedKey: EntitySeedKey("RISK:" + r.ID)})
		}
	}
	return out
}

func buildAdjacency(n int, idxByID map[string]int, deps []domain.Dependency) ([][]int, [][]int) {
	preds, succs := make([][]int, n), make([][]int, n)
	seen := make(map[[2]int]struct{}, len(deps))
	for _, d := range deps {
		edge := [2]int{idxByID[d.PredID], idxByID[d.SuccID]}
		if _, ok := seen[edge]; ok {
			continue
		}
		seen[edge] = struct{}{}
		succs[edge[0]] = append(succs[edge[0]], edge[1])
		preds[edge[1]] = append(preds[edge[1]], edge[0])
	}
	return preds, succs
}

func topoOrder(n int, preds, succs [][]int) []int {
	inDeg := make([]int, n)
	queue := make([]int, 0, n)
	for i := 0; i < n; i++ {
		inDeg[i] = len(preds[i])
		if inDeg[i] == 0 {
			queue = append(queue, i)
		}
	}
	order := make([]int, 0, n)
	for len(queue) > 0 {
		u := queue[0]
		queue = append(queue[1:], readySuccessors(succs[u], inDeg)...)
		order = append(order, u)
	}
	return order
}

func readySuccessors(neighbors, inDeg []int) []int {
	var ready []int
	for _, v := range neighbors {
		inDeg[v]--
		if inDeg[v] == 0 {
			ready = append(ready, v)
		}
	}
	return ready
}

type cpmScratch struct {
	ef, ls []float64
	crit   []bool
}

func forwardPassInto(g *compiledGraph, durations []float64, ef []float64) float64 {
	var total float64
	for _, u := range g.order {
		ef[u] = maxIndexed(ef, g.preds[u]) + durations[u]
		if ef[u] > total {
			total = ef[u]
		}
	}
	return total
}

func maxIndexed(vals []float64, idxs []int) float64 {
	var m float64
	for _, p := range idxs {
		if vals[p] > m {
			m = vals[p]
		}
	}
	return m
}

func minIndexed(vals []float64, idxs []int, fallback float64) float64 {
	m := fallback
	for _, s := range idxs {
		if vals[s] < m {
			m = vals[s]
		}
	}
	return m
}

func runCPMInto(g *compiledGraph, durations []float64, sc *cpmScratch) float64 {
	total := forwardPassInto(g, durations, sc.ef)
	for i := len(g.order) - 1; i >= 0; i-- {
		u := g.order[i]
		lf := minIndexed(sc.ls, g.succs[u], total)
		sc.ls[u] = lf - durations[u]
		sc.crit[u] = (lf - sc.ef[u]) <= critEpsilon
	}
	return total
}

func computeDeterministicCPM(g *compiledGraph, lambda float64) float64 {
	n := len(g.tasks)
	durs := make([]float64, n)
	for i, t := range g.tasks {
		if g.isActive[i] {
			durs[i] = ((t.TO + lambda*t.TM + t.TP) / (lambda + 2.0)) * (1.0 - t.ProgressC)
		}
	}
	sc := cpmScratch{ef: make([]float64, n), ls: make([]float64, n), crit: make([]bool, n)}
	return runCPMInto(g, durs, &sc)
}
