package simulation

import (
	"github.com/carlinn1/tcc-sistema/internal/domain"
)

// CRNDiff stores paired simulation deltas (scenarioB - scenarioA) with Common Random Numbers.
type CRNDiff struct {
	DeltaMeanF       float64
	DeltaP50         float64
	DeltaP85         float64
	DeltaP95         float64
	DeltaProbTarget  float64
	MCSEPaired       float64
	DeltaCritIndices map[string]float64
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

// CompareCRN computes paired deltas (scenarioB - scenarioA) sharing seed, iterations, target, and copula.
func CompareCRN(baseCfg, altCfg Config) (CRNDiff, error) {
	altCfg.Seed = baseCfg.Seed
	altCfg.Iterations = baseCfg.Iterations
	altCfg.TargetDays = baseCfg.TargetDays
	altCfg.CorrelationRho = baseCfg.CorrelationRho
	altCfg.CorrMatrix = baseCfg.CorrMatrix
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
		DeltaMeanF:       deltaMean,
		DeltaP50:         resB.P50 - resA.P50,
		DeltaP85:         resB.P85 - resA.P85,
		DeltaP95:         resB.P95 - resA.P95,
		DeltaProbTarget:  resB.ProbTarget - resA.ProbTarget,
		MCSEPaired:       computeMCSE(diffs, deltaMean),
		DeltaCritIndices: diffCritIndices(resA.CritIndices, resB.CritIndices),
	}, nil
}

func diffCritIndices(base, alt map[string]float64) map[string]float64 {
	out := make(map[string]float64, len(base)+len(alt))
	for id, v := range base {
		out[id] = alt[id] - v
	}
	for id, v := range alt {
		if _, exists := base[id]; !exists {
			out[id] = v
		}
	}
	return out
}
