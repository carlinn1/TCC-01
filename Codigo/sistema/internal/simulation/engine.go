package simulation

import (
	"errors"
	"sort"
	"sync"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

const critEpsilon = 1e-9

type Config struct {
	ProjectID  string
	Tasks      []domain.Task
	Deps       []domain.Dependency
	Risks      []domain.Risk
	Lambda     float64
	Seed       uint64
	Iterations int
	Workers    int
}

type Result struct {
	TCPM        float64
	MeanF       float64
	MCSEMean    float64
	P50         float64
	P85         float64
	P95         float64
	CritIndices map[string]float64
	Samples     []float64
}

type CRNDiff struct {
	DeltaMeanF float64
	DeltaP50   float64
	DeltaP85   float64
	DeltaP95   float64
	MCSEPaired float64
}

type compiledGraph struct {
	tasks     []domain.Task
	order     []int
	preds     [][]int
	succs     [][]int
	risksByID map[string][]domain.Risk
}

func compileGraph(cfg Config) (*compiledGraph, error) {
	if err := domain.ValidateDAG(cfg.ProjectID, cfg.Tasks, cfg.Deps); err != nil {
		return nil, err
	}
	tasks := append([]domain.Task(nil), cfg.Tasks...)
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].ID < tasks[j].ID })
	idxByID := make(map[string]int, len(tasks))
	for i, t := range tasks {
		idxByID[t.ID] = i
	}
	preds, succs := buildAdjacency(len(tasks), idxByID, cfg.Deps)
	return &compiledGraph{
		tasks:     tasks,
		order:     topoOrder(len(tasks), preds, succs),
		preds:     preds,
		succs:     succs,
		risksByID: groupActiveRisks(cfg.Risks),
	}, nil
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
		queue = append(queue[1:], decrementTopo(succs[u], inDeg)...)
		order = append(order, u)
	}
	return order
}

func decrementTopo(neighbors []int, inDeg []int) []int {
	var ready []int
	for _, v := range neighbors {
		inDeg[v]--
		if inDeg[v] == 0 {
			ready = append(ready, v)
		}
	}
	return ready
}

func groupActiveRisks(risks []domain.Risk) map[string][]domain.Risk {
	out := make(map[string][]domain.Risk)
	for _, r := range risks {
		if r.IsActive {
			out[r.TaskID] = append(out[r.TaskID], r)
		}
	}
	for k := range out {
		sort.Slice(out[k], func(i, j int) bool { return out[k][i].ID < out[k][j].ID })
	}
	return out
}

func runCPM(g *compiledGraph, durations []float64) (float64, []bool) {
	ef, total := forwardPass(g, durations)
	crit := g.backwardPass(durations, ef, total)
	return total, crit
}

func forwardPass(g *compiledGraph, durations []float64) ([]float64, float64) {
	ef := make([]float64, len(g.tasks))
	var total float64
	for _, u := range g.order {
		es := maxVal(ef, g.preds[u])
		ef[u] = es + durations[u]
		if ef[u] > total {
			total = ef[u]
		}
	}
	return ef, total
}

func (g *compiledGraph) backwardPass(durations, ef []float64, total float64) []bool {
	n := len(g.tasks)
	ls := make([]float64, n)
	crit := make([]bool, n)
	for i := n - 1; i >= 0; i-- {
		u := g.order[i]
		lf := minVal(ls, g.succs[u], total)
		ls[u] = lf - durations[u]
		crit[u] = (lf - ef[u]) <= critEpsilon
	}
	return crit
}

func maxVal(vals []float64, idxs []int) float64 {
	var m float64
	for _, idx := range idxs {
		if vals[idx] > m {
			m = vals[idx]
		}
	}
	return m
}

func minVal(vals []float64, idxs []int, fallback float64) float64 {
	m := fallback
	for _, idx := range idxs {
		if vals[idx] < m {
			m = vals[idx]
		}
	}
	return m
}

// Run executes deterministic concurrent Monte Carlo simulation (GF-01..GF-04, RNF08).
func Run(cfg Config) (Result, error) {
	if cfg.Iterations <= 0 {
		return Result{}, errors.New("iterations must be > 0")
	}
	if cfg.Lambda <= 0 {
		cfg.Lambda = domain.DefaultLambda
	}
	if cfg.Workers <= 0 {
		cfg.Workers = 1
	}
	g, err := compileGraph(cfg)
	if err != nil {
		return Result{}, err
	}
	tCPM := computeDeterministicCPM(g, cfg.Lambda)
	samples, critMatrix := runParallelIterations(g, cfg)
	return aggregateOrdered(aggInput{g: g, tCPM: tCPM, samples: samples, critMatrix: critMatrix}), nil
}

func computeDeterministicCPM(g *compiledGraph, lambda float64) float64 {
	durs := make([]float64, len(g.tasks))
	for i, t := range g.tasks {
		if !t.NeedsEstimate && t.Status != domain.StatusCancelled && t.Status != domain.StatusDone {
			durs[i] = ((t.TO + lambda*t.TM + t.TP) / (lambda + 2.0)) * (1.0 - t.ProgressC)
		}
	}
	total, _ := runCPM(g, durs)
	return total
}

// CountUnestimatedActive returns how many non-done/non-cancelled tasks still require estimation.
func CountUnestimatedActive(tasks []domain.Task) int {
	n := 0
	for _, t := range tasks {
		if t.NeedsEstimate && t.Status != domain.StatusDone && t.Status != domain.StatusCancelled {
			n++
		}
	}
	return n
}

type iterRangeJob struct {
	g          *compiledGraph
	cfg        Config
	lo, hi     int
	samples    []float64
	critMatrix [][]bool
}

func runParallelIterations(g *compiledGraph, cfg Config) ([]float64, [][]bool) {
	samples := make([]float64, cfg.Iterations)
	critMatrix := make([][]bool, cfg.Iterations)
	var wg sync.WaitGroup
	chunk := (cfg.Iterations + cfg.Workers - 1) / cfg.Workers

	for w := 0; w < cfg.Workers; w++ {
		lo := w * chunk
		if lo >= cfg.Iterations {
			break
		}
		hi := min(lo+chunk, cfg.Iterations)
		wg.Add(1)
		job := iterRangeJob{g: g, cfg: cfg, lo: lo, hi: hi, samples: samples, critMatrix: critMatrix}
		go func(j iterRangeJob) {
			defer wg.Done()
			runIterationRange(j)
		}(job)
	}
	wg.Wait()
	return samples, critMatrix
}

func runIterationRange(j iterRangeJob) {
	durs := make([]float64, len(j.g.tasks))
	for k := j.lo; k < j.hi; k++ {
		for i, t := range j.g.tasks {
			rng := deriveEntityRNG(j.cfg.Seed, k, "TASK:"+t.ID)
			d := samplePERTBeta(rng, t, j.cfg.Lambda)
			d += sampleTaskRisks(riskSampleCtx{baseSeed: j.cfg.Seed, iter: k, task: t, risks: j.g.risksByID[t.ID]})
			durs[i] = d
		}
		j.samples[k], j.critMatrix[k] = runCPM(j.g, durs)
	}
}

type riskSampleCtx struct {
	baseSeed uint64
	iter     int
	task     domain.Task
	risks    []domain.Risk
}

func sampleTaskRisks(ctx riskSampleCtx) float64 {
	if ctx.task.Status == domain.StatusCancelled || ctx.task.Status == domain.StatusDone {
		return 0
	}
	rem := 1.0 - ctx.task.ProgressC
	var extra float64
	for _, r := range ctx.risks {
		if deriveEntityRNG(ctx.baseSeed, ctx.iter, "RISK:"+r.ID).nextFloat64() < r.ProbP {
			extra += r.ImpactDays * rem
		}
	}
	return extra
}

type aggInput struct {
	g          *compiledGraph
	tCPM       float64
	samples    []float64
	critMatrix [][]bool
}

func aggregateOrdered(in aggInput) Result {
	meanF := kahanMean(in.samples)
	sorted := append([]float64(nil), in.samples...)
	sort.Float64s(sorted)
	return Result{
		TCPM:        in.tCPM,
		MeanF:       meanF,
		MCSEMean:    computeMCSE(in.samples, meanF),
		P50:         percentile(sorted, 0.50),
		P85:         percentile(sorted, 0.85),
		P95:         percentile(sorted, 0.95),
		CritIndices: computeCritIndices(in.g.tasks, in.critMatrix),
		Samples:     in.samples,
	}
}

// CompareCRN computes paired deltas (scenarioB - scenarioA) with Common Random Numbers.
func CompareCRN(baseCfg, altCfg Config) (CRNDiff, error) {
	altCfg.Seed, altCfg.Iterations = baseCfg.Seed, baseCfg.Iterations
	resA, err := Run(baseCfg)
	if err != nil {
		return CRNDiff{}, err
	}
	resB, err := Run(altCfg)
	if err != nil {
		return CRNDiff{}, err
	}
	diffs := make([]float64, len(resA.Samples))
	for k := range diffs {
		diffs[k] = resB.Samples[k] - resA.Samples[k]
	}
	deltaMean := kahanMean(diffs)
	return CRNDiff{
		DeltaMeanF: deltaMean,
		DeltaP50:   resB.P50 - resA.P50,
		DeltaP85:   resB.P85 - resA.P85,
		DeltaP95:   resB.P95 - resA.P95,
		MCSEPaired: computeMCSE(diffs, deltaMean),
	}, nil
}
