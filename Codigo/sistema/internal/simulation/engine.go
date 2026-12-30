package simulation

import (
	"errors"
	"math"
	"sort"
	"sync"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

const (
	// DefaultSeed is the canonical reproducible master seed across core-pm, sim-worker, and CRN.
	DefaultSeed uint64 = 420042
	// DefaultIterations is the standard Monte Carlo sample size (RF05 / RNF06).
	DefaultIterations = 10000
	// MinIterations and MaxIterations bound user-supplied iteration requests (CWE-400).
	MinIterations = 100
	MaxIterations = 100000
	// DefaultDistributionBins and MaxDistributionBins keep JSONB payloads compact for mobile.
	DefaultDistributionBins = 12
	MaxDistributionBins     = 100
	critEpsilon             = 1e-9
)

type Config struct {
	ProjectID      string
	Tasks          []domain.Task
	Deps           []domain.Dependency
	Risks          []domain.Risk
	Lambda         float64
	TargetDays     float64
	CorrelationRho float64
	CorrMatrix     [][]float64
	Seed           uint64
	Iterations     int
	Workers        int
}

type Result struct {
	TCPM        float64
	MeanF       float64
	MCSEMean    float64
	P50         float64
	P85         float64
	P95         float64
	ProbTarget  float64
	CritIndices map[string]float64
	Samples     []float64
}

// Run executes deterministic concurrent Monte Carlo simulation with optional Gaussian copula.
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
	samples, critCounts := runParallelIterations(g, cfg)
	return aggregateOrdered(aggInput{g: g, tCPM: tCPM, targetDays: cfg.TargetDays, samples: samples, critCounts: critCounts}), nil
}

type iterRangeJob struct {
	g         *compiledGraph
	cfg       Config
	lo, hi    int
	samples   []float64
	localCrit []int
}

func runParallelIterations(g *compiledGraph, cfg Config) ([]float64, []int) {
	samples := make([]float64, cfg.Iterations)
	workerCrit := make([][]int, cfg.Workers)
	var wg sync.WaitGroup
	chunk := (cfg.Iterations + cfg.Workers - 1) / cfg.Workers
	for w := 0; w < cfg.Workers; w++ {
		lo := w * chunk
		if lo >= cfg.Iterations {
			break
		}
		workerCrit[w] = make([]int, len(g.tasks))
		wg.Add(1)
		go func(j iterRangeJob) {
			defer wg.Done()
			runIterationRange(j)
		}(iterRangeJob{g: g, cfg: cfg, lo: lo, hi: min(lo+chunk, cfg.Iterations), samples: samples, localCrit: workerCrit[w]})
	}
	wg.Wait()
	return samples, mergeCritCounts(len(g.tasks), workerCrit)
}

func mergeCritCounts(n int, workerCrit [][]int) []int {
	total := make([]int, n)
	for _, wc := range workerCrit {
		for i, c := range wc {
			total[i] += c
		}
	}
	return total
}

type workerBuf struct {
	durs, eps []float64
	sc        cpmScratch
	rng       splitMix64
}

type sampleIterInput struct {
	g           *compiledGraph
	wb          *workerBuf
	iterSeed    uint64
	useEquicorr bool
	factors     [2]float64
}

func recordCriticalFlags(g *compiledGraph, crit []bool, counts []int) {
	for i := range g.tasks {
		if g.isActive[i] && crit[i] {
			counts[i]++
		}
	}
}

func runIterationRange(j iterRangeJob) {
	n := len(j.g.tasks)
	wb := workerBuf{
		durs: make([]float64, n),
		eps:  make([]float64, n),
		sc:   cpmScratch{ef: make([]float64, n), ls: make([]float64, n), crit: make([]bool, n)},
	}
	useEquicorr := !j.g.useCholesky && j.cfg.CorrelationRho > 0
	factors := [2]float64{math.Sqrt(j.cfg.CorrelationRho), math.Sqrt(1.0 - j.cfg.CorrelationRho)}
	for k := j.lo; k < j.hi; k++ {
		iterSeed := DeriveIterationSeed(j.cfg.Seed, k)
		sampleTaskDurations(sampleIterInput{g: j.g, wb: &wb, iterSeed: iterSeed, useEquicorr: useEquicorr, factors: factors})
		sampleIterationRisks(j.g, &wb, iterSeed)
		j.samples[k] = runCPMInto(j.g, wb.durs, &wb.sc)
		recordCriticalFlags(j.g, wb.sc.crit, j.localCrit)
	}
}

type drawTaskCtx struct {
	in drawTaskBase
	z0 float64
}

type drawTaskBase = sampleIterInput

func sampleTaskDurations(in sampleIterInput) {
	if in.g.useCholesky {
		for i := range in.g.tasks {
			in.wb.rng.state = DeriveEntitySeedFromKey(in.iterSeed, in.g.taskKeys[i])
			in.wb.eps[i] = in.wb.rng.nextNorm()
		}
		applyCholeskyDurations(in.g, in.wb)
		return
	}
	var z0 float64
	if in.useEquicorr {
		in.wb.rng.state = DeriveEntitySeedFromKey(in.iterSeed, in.g.latentKey)
		z0 = in.wb.rng.nextNorm()
	}
	dc := drawTaskCtx{in: in, z0: z0}
	for i, t := range in.g.tasks {
		in.wb.durs[i] = dc.drawOne(i, t)
	}
}

func applyCholeskyDurations(g *compiledGraph, wb *workerBuf) {
	for i, t := range g.tasks {
		if !g.isActive[i] {
			wb.durs[i] = 0
			continue
		}
		bp := g.params[i]
		if bp.isConst {
			wb.durs[i] = t.TO * (1.0 - t.ProgressC)
			continue
		}
		var z float64
		for k := 0; k <= i; k++ {
			z += g.choleskyL[i][k] * wb.eps[k]
		}
		x := inverseBetaWithLBeta(invBetaInput{u: standardNormalCDF(z), a: bp.alpha, b: bp.beta, lbeta: bp.lbeta})
		wb.durs[i] = (t.TO + x*bp.rangeVal) * (1.0 - t.ProgressC)
	}
}

func (dc drawTaskCtx) drawOne(i int, t domain.Task) float64 {
	if !dc.in.g.isActive[i] {
		return 0
	}
	bp := dc.in.g.params[i]
	if bp.isConst {
		return t.TO * (1.0 - t.ProgressC)
	}
	dc.in.wb.rng.state = DeriveEntitySeedFromKey(dc.in.iterSeed, dc.in.g.taskKeys[i])
	var x float64
	if dc.in.useEquicorr {
		z := dc.in.factors[0]*dc.z0 + dc.in.factors[1]*dc.in.wb.rng.nextNorm()
		x = inverseBetaWithLBeta(invBetaInput{u: standardNormalCDF(z), a: bp.alpha, b: bp.beta, lbeta: bp.lbeta})
	} else {
		x = dc.in.wb.rng.sampleBeta(bp.alpha, bp.beta)
	}
	return (t.TO + x*bp.rangeVal) * (1.0 - t.ProgressC)
}

func sampleIterationRisks(g *compiledGraph, wb *workerBuf, iterSeed uint64) {
	for _, r := range g.risks {
		if !g.isActive[r.taskIdx] {
			continue
		}
		wb.rng.state = DeriveEntitySeedFromKey(iterSeed, r.seedKey)
		if wb.rng.nextFloat64() < r.prob {
			wb.durs[r.taskIdx] += r.impact * (1.0 - g.tasks[r.taskIdx].ProgressC)
		}
	}
}

type aggInput struct {
	g          *compiledGraph
	tCPM       float64
	targetDays float64
	samples    []float64
	critCounts []int
}

func aggregateOrdered(in aggInput) Result {
	n := len(in.samples)
	meanF := kahanMean(in.samples)
	sorted := append([]float64(nil), in.samples...)
	sort.Float64s(sorted)
	crit := make(map[string]float64, len(in.g.tasks))
	for i, t := range in.g.tasks {
		crit[t.ID] = float64(in.critCounts[i]) / float64(n)
	}
	return Result{
		TCPM: in.tCPM, MeanF: meanF, MCSEMean: computeMCSE(in.samples, meanF),
		P50: percentile(sorted, 0.50), P85: percentile(sorted, 0.85), P95: percentile(sorted, 0.95),
		ProbTarget: computeProbTarget(in.samples, in.targetDays), CritIndices: crit, Samples: in.samples,
	}
}

func computeProbTarget(samples []float64, targetDays float64) float64 {
	if len(samples) == 0 || !isFiniteFloat(targetDays) || targetDays <= 0 {
		return 0
	}
	hits := 0
	for _, v := range samples {
		if v <= targetDays+critEpsilon {
			hits++
		}
	}
	return float64(hits) / float64(len(samples))
}
