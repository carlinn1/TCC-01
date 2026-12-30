package simulation

import (
	"hash/fnv"
	"math"

	"github.com/carlinn1/tcc-sistema/internal/domain"
)

const goldenGamma uint64 = 0x9e3779b97f4a7c15

type splitMix64 struct{ state uint64 }

func mix64(z uint64) uint64 {
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (s *splitMix64) nextUint64() uint64 {
	s.state += goldenGamma
	return mix64(s.state)
}

func (s *splitMix64) nextFloat64() float64 {
	return float64(s.nextUint64()>>11) / (1 << 53)
}

func (s *splitMix64) nextPositiveFloat64() float64 {
	for {
		f := s.nextFloat64()
		if f > 0 && f < 1 {
			return f
		}
	}
}

func (s *splitMix64) nextNorm() float64 {
	u1 := s.nextPositiveFloat64()
	return math.Sqrt(-2.0*math.Log(u1)) * math.Cos(2.0*math.Pi*s.nextFloat64())
}

// DeriveIterationSeed derives an independent 64-bit seed per iteration via non-commutative dual Mix64.
func DeriveIterationSeed(s0 uint64, k int) uint64 {
	base := mix64(s0 + goldenGamma)
	return mix64(base + uint64(k)*goldenGamma)
}

// EntitySeedKey precomputes a 64-bit FNV-1a key for an entity ID outside hot loops.
func EntitySeedKey(entityID string) uint64 {
	const fnvOffset64 uint64 = 14695981039346656037
	const fnvPrime64 uint64 = 1099511628211
	h := fnvOffset64
	for i := 0; i < len(entityID); i++ {
		h ^= uint64(entityID[i])
		h *= fnvPrime64
	}
	return mix64(h + 0xbf58476d1ce4e5b9)
}

// DeriveEntitySeedFromKey derives a per-entity CRN sub-stream seed with zero heap allocation.
func DeriveEntitySeedFromKey(iterSeed, entityKey uint64) uint64 {
	return mix64(iterSeed ^ entityKey)
}

func deriveEntityRNG(baseSeed uint64, iter int, key string) *splitMix64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	iterSeed := mix64(baseSeed ^ mix64(uint64(iter)+goldenGamma))
	return &splitMix64{state: mix64(iterSeed ^ h.Sum64())}
}

func (s *splitMix64) sampleGamma(alpha float64) float64 {
	if alpha < 1.0 {
		return s.sampleGamma(alpha+1.0) * math.Pow(s.nextPositiveFloat64(), 1.0/alpha)
	}
	d := alpha - 1.0/3.0
	c := 1.0 / math.Sqrt(9.0*d)
	for {
		x := s.nextNorm()
		v := 1.0 + c*x
		if v <= 0 {
			continue
		}
		v = v * v * v
		u := s.nextPositiveFloat64()
		if u < 1.0-0.0331*(x*x)*(x*x) || math.Log(u) < 0.5*x*x+d*(1.0-v+math.Log(v)) {
			return d * v
		}
	}
}

func (s *splitMix64) sampleBeta(alpha, beta float64) float64 {
	g1, g2 := s.sampleGamma(alpha), s.sampleGamma(beta)
	sum := g1 + g2
	if sum <= 0 {
		return 0.5
	}
	return math.Min(math.Max(g1/sum, 0.0), 1.0)
}

func buildTaskBetaParams(t domain.Task, lambda float64) taskBetaParams {
	diff := t.TP - t.TO
	if diff <= 1e-12 || t.TM < t.TO || t.TM > t.TP {
		return taskBetaParams{isConst: true}
	}
	a := 1.0 + lambda*(t.TM-t.TO)/diff
	b := 1.0 + lambda*(t.TP-t.TM)/diff
	return taskBetaParams{alpha: a, beta: b, lbeta: computeLBeta(a, b), rangeVal: diff}
}

func kahanMean(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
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
	var sumSq, c float64
	for _, v := range vals {
		d := v - mean
		y := (d * d) - c
		t := sumSq + y
		c = (t - sumSq) - y
		sumSq = t
	}
	return math.Sqrt(sumSq/float64(len(vals)-1)) / math.Sqrt(float64(len(vals)))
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

// ComputeHistogramBins summarizes raw samples into at most MaxDistributionBins normalized bins (0..100).
func ComputeHistogramBins(samples []float64, bins int) []int {
	if bins <= 0 {
		bins = DefaultDistributionBins
	}
	if bins > MaxDistributionBins {
		bins = MaxDistributionBins
	}
	out := make([]int, bins)
	if len(samples) == 0 {
		return out
	}
	minV, maxV := sampleMinMax(samples)
	span := maxV - minV
	if span <= 0 {
		out[bins/2] = 100
		return out
	}
	maxCount := fillHistogramCounts(histFillInput{out: out, samples: samples, minV: minV, span: span})
	for i := range out {
		out[i] = (out[i] * 100) / maxCount
	}
	return out
}

type histFillInput struct {
	out     []int
	samples []float64
	minV    float64
	span    float64
}

func sampleMinMax(samples []float64) (float64, float64) {
	minV, maxV := samples[0], samples[0]
	for _, v := range samples[1:] {
		minV = math.Min(minV, v)
		maxV = math.Max(maxV, v)
	}
	return minV, maxV
}

func fillHistogramCounts(in histFillInput) int {
	bins := len(in.out)
	maxCount := 1
	for _, v := range in.samples {
		idx := min(int(((v-in.minV)/in.span)*float64(bins)), bins-1)
		in.out[idx]++
		maxCount = max(maxCount, in.out[idx])
	}
	return maxCount
}
