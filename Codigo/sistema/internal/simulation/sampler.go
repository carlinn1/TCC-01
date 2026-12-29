package simulation

import (
	"hash/fnv"
	"math"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

type splitMix64 struct{ state uint64 }

func mix64(z uint64) uint64 {
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (s *splitMix64) nextUint64() uint64 {
	s.state += 0x9e3779b97f4a7c15
	return mix64(s.state)
}

func (s *splitMix64) nextFloat64() float64 {
	return float64(s.nextUint64()>>11) / (1 << 53)
}

func (s *splitMix64) nextNorm() float64 {
	u1 := math.Max(s.nextFloat64(), 1e-12)
	return math.Sqrt(-2.0*math.Log(u1)) * math.Cos(2.0*math.Pi*s.nextFloat64())
}

func deriveEntityRNG(baseSeed uint64, iter int, key string) *splitMix64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	iterSeed := mix64(baseSeed ^ mix64(uint64(iter)+0x9e3779b97f4a7c15))
	return &splitMix64{state: mix64(iterSeed ^ h.Sum64())}
}

func sampleGamma(rng *splitMix64, alpha float64) float64 {
	if alpha < 1.0 {
		return sampleGamma(rng, alpha+1.0) * math.Pow(math.Max(rng.nextFloat64(), 1e-12), 1.0/alpha)
	}
	d := alpha - 1.0/3.0
	c := 1.0 / math.Sqrt(9.0*d)
	for {
		x := rng.nextNorm()
		v := 1.0 + c*x
		if v <= 0 {
			continue
		}
		v = v * v * v
		u := rng.nextFloat64()
		if u < 1.0-0.0331*(x*x)*(x*x) || math.Log(u) < 0.5*x*x+d*(1.0-v+math.Log(v)) {
			return d * v
		}
	}
}

func samplePERTBeta(rng *splitMix64, t domain.Task, lambda float64) float64 {
	if t.NeedsEstimate || t.Status == domain.StatusCancelled || t.Status == domain.StatusDone || t.ProgressC >= 1.0 {
		return 0
	}
	rem := 1.0 - t.ProgressC
	if t.TP == t.TO {
		return t.TO * rem
	}
	alpha := 1.0 + lambda*(t.TM-t.TO)/(t.TP-t.TO)
	beta := 1.0 + lambda*(t.TP-t.TM)/(t.TP-t.TO)
	g1, g2 := sampleGamma(rng, alpha), sampleGamma(rng, beta)
	return (t.TO + (t.TP-t.TO)*(g1/(g1+g2))) * rem
}

func kahanMean(vals []float64) float64 {
	var sum, c float64
	for _, v := range vals {
		y := v - c
		t := sum + y
		c = (t - sum) - y
		sum = t
	}
	return sum / float64(len(vals))
}

func computeMCSE(vals []float64, mean float64) float64 {
	if len(vals) <= 1 {
		return 0
	}
	var sumSq float64
	for _, v := range vals {
		d := v - mean
		sumSq += d * d
	}
	return math.Sqrt(sumSq/float64(len(vals)-1)) / math.Sqrt(float64(len(vals)))
}

func computeCritIndices(tasks []domain.Task, critMatrix [][]bool) map[string]float64 {
	counts := make([]int, len(tasks))
	for _, row := range critMatrix {
		accumulateCritRow(counts, row)
	}
	n := float64(len(critMatrix))
	out := make(map[string]float64, len(tasks))
	for i, t := range tasks {
		out[t.ID] = float64(counts[i]) / n
	}
	return out
}

func accumulateCritRow(counts []int, row []bool) {
	for i, isCrit := range row {
		if isCrit {
			counts[i]++
		}
	}
}

func percentile(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	pos := q * float64(len(sorted)-1)
	lo, hi := int(math.Floor(pos)), int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	return sorted[lo] + (pos-float64(lo))*(sorted[hi]-sorted[lo])
}
