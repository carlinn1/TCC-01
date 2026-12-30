package simulation

import (
	"errors"
	"fmt"
	"math"
)

const (
	// MaxCholeskyDim bounds O(M^3) Cholesky decomposition cost against CWE-400 CPU exhaustion.
	MaxCholeskyDim    = 500
	DefaultMaxCorrRho = 0.99
	copulaClampEps    = 1e-15
	newtonTol         = 1e-12
	maxNewtonIters    = 32
	bisectFallbackMax = 52
	betaCFMaxIter     = 200
	betaCFEps         = 3e-14
	betaCFFpMin       = 1e-30
	latentFactorKey   = "LATENT:COMMON"
)

type taskBetaParams struct {
	alpha    float64
	beta     float64
	lbeta    float64
	rangeVal float64
	isConst  bool
}

func computeLBeta(a, b float64) float64 {
	lgA, _ := math.Lgamma(a)
	lgB, _ := math.Lgamma(b)
	lgAB, _ := math.Lgamma(a + b)
	return lgA + lgB - lgAB
}

type betaEvalInput struct {
	x, a, b, lbeta float64
}

// RegularizedIncompleteBeta computes I_x(a, b) via Lentz's continued fraction (~1e-14 precision).
func RegularizedIncompleteBeta(x, a, b float64) float64 {
	return regularizedIncompleteBetaWithLBeta(betaEvalInput{x: x, a: a, b: b, lbeta: computeLBeta(a, b)})
}

func regularizedIncompleteBetaWithLBeta(in betaEvalInput) float64 {
	if in.x <= 0.0 {
		return 0.0
	}
	if in.x >= 1.0 {
		return 1.0
	}
	bt := math.Exp(-in.lbeta + in.a*math.Log(in.x) + in.b*math.Log(1.0-in.x))
	if in.x < (in.a+1.0)/(in.a+in.b+2.0) {
		return bt * betaContinuedFraction(in.x, in.a, in.b) / in.a
	}
	return 1.0 - bt*betaContinuedFraction(1.0-in.x, in.b, in.a)/in.b
}

type cfState struct {
	c, d, h float64
}

func (s *cfState) step(aa float64) {
	s.d = 1.0 + aa*s.d
	if math.Abs(s.d) < betaCFFpMin {
		s.d = betaCFFpMin
	}
	s.c = 1.0 + aa/s.c
	if math.Abs(s.c) < betaCFFpMin {
		s.c = betaCFFpMin
	}
	s.d = 1.0 / s.d
	s.h *= s.d * s.c
}

func betaContinuedFraction(x, a, b float64) float64 {
	qab, qap, qam := a+b, a+1.0, a-1.0
	st := cfState{c: 1.0, d: 1.0 - qab*x/qap}
	if math.Abs(st.d) < betaCFFpMin {
		st.d = betaCFFpMin
	}
	st.d = 1.0 / st.d
	st.h = st.d
	for m := 1; m <= betaCFMaxIter; m++ {
		mf := float64(m)
		m2 := 2.0 * mf
		st.step(mf * (b - mf) * x / ((qam + m2) * (a + m2)))
		prev := st.h
		st.step(-(a + mf) * (qab + mf) * x / ((a + m2) * (qap + m2)))
		if math.Abs(st.h-prev) < betaCFEps*math.Abs(prev) {
			break
		}
	}
	return st.h
}

type invBetaInput struct {
	u, a, b, lbeta float64
}

// InverseRegularizedIncompleteBeta inverts I_x(a, b) = u via safeguarded hybrid Newton-Bisection.
func InverseRegularizedIncompleteBeta(u, a, b float64) float64 {
	return inverseBetaWithLBeta(invBetaInput{u: u, a: a, b: b, lbeta: computeLBeta(a, b)})
}

type newtonStepInput struct {
	beta    invBetaInput
	x, f    float64
	bracket [2]float64
}

func inverseBetaWithLBeta(in invBetaInput) float64 {
	if in.u <= 0.0 {
		return 0.0
	}
	if in.u >= 1.0 {
		return 1.0
	}
	lo, hi := 0.0, 1.0
	x := math.Min(math.Max(in.a/(in.a+in.b), 1e-6), 1.0-1e-6)
	for i := 0; i < maxNewtonIters; i++ {
		f := regularizedIncompleteBetaWithLBeta(betaEvalInput{x: x, a: in.a, b: in.b, lbeta: in.lbeta}) - in.u
		if math.Abs(f) <= newtonTol || (hi-lo) <= newtonTol*math.Max(x, 1e-24) {
			return x
		}
		if f < 0 {
			lo = x
		} else {
			hi = x
		}
		x = nextSafeNewtonStep(newtonStepInput{beta: in, x: x, f: f, bracket: [2]float64{lo, hi}})
	}
	return bisectBetaRemaining(in, lo, hi)
}

func computeBetaPDF(in invBetaInput, x float64) float64 {
	if x <= 0 || x >= 1 {
		return 0
	}
	return math.Exp((in.a-1.0)*math.Log(x) + (in.b-1.0)*math.Log(1.0-x) - in.lbeta)
}

func nextSafeNewtonStep(in newtonStepInput) float64 {
	lo, hi := in.bracket[0], in.bracket[1]
	mid := 0.5 * (lo + hi)
	pdf := computeBetaPDF(in.beta, in.x)
	if !isFiniteFloat(pdf) || pdf <= betaCFFpMin {
		return mid
	}
	cand := in.x - in.f/pdf
	if !isFiniteFloat(cand) || cand <= lo || cand >= hi {
		return mid
	}
	return cand
}

func bisectBetaRemaining(in invBetaInput, lo, hi float64) float64 {
	for i := 0; i < bisectFallbackMax*2; i++ {
		mid := 0.5 * (lo + hi)
		f := regularizedIncompleteBetaWithLBeta(betaEvalInput{x: mid, a: in.a, b: in.b, lbeta: in.lbeta}) - in.u
		if math.Abs(f) <= newtonTol || (hi-lo) <= newtonTol*math.Max(mid, 1e-24) {
			return mid
		}
		if f < 0 {
			lo = mid
		} else {
			hi = mid
		}
	}
	return 0.5 * (lo + hi)
}

func standardNormalCDF(z float64) float64 {
	u := 0.5 * (1.0 + math.Erf(z/math.Sqrt2))
	if u < copulaClampEps {
		return copulaClampEps
	}
	if u > 1.0-copulaClampEps {
		return 1.0 - copulaClampEps
	}
	return u
}

func validateCorrelationMatrix(corr [][]float64) error {
	n := len(corr)
	if n == 0 {
		return errors.New("correlation matrix cannot be empty")
	}
	if n > MaxCholeskyDim {
		return fmt.Errorf("correlation matrix dimension %d exceeds limit %d", n, MaxCholeskyDim)
	}
	for i := 0; i < n; i++ {
		if err := validateCorrRow(corr, i, n); err != nil {
			return err
		}
	}
	return nil
}

func validateCorrRow(corr [][]float64, i, n int) error {
	if len(corr[i]) != n {
		return errors.New("correlation matrix must be square")
	}
	if !isFiniteFloat(corr[i][i]) || math.Abs(corr[i][i]-1.0) > 1e-9 {
		return fmt.Errorf("correlation matrix diagonal[%d] must be 1.0", i)
	}
	for j := i + 1; j < n; j++ {
		a, b := corr[i][j], corr[j][i]
		if !isFiniteFloat(a) || !isFiniteFloat(b) || math.Abs(a-b) > 1e-9 || math.Abs(a) >= 1.0 {
			return fmt.Errorf("invalid correlation entry (%d,%d)", i, j)
		}
	}
	return nil
}

// CholeskyLower computes the lower-triangular factor L with L*L^T = corr (fail-closed on non-PSD).
func CholeskyLower(corr [][]float64) ([][]float64, error) {
	if err := validateCorrelationMatrix(corr); err != nil {
		return nil, err
	}
	n := len(corr)
	lower := make([][]float64, n)
	for i := 0; i < n; i++ {
		lower[i] = make([]float64, n)
		if err := fillCholeskyRow(lower, corr, i); err != nil {
			return nil, err
		}
	}
	return lower, nil
}

func choleskyDot(rowA, rowB []float64, limit int) float64 {
	var sum float64
	for k := 0; k < limit; k++ {
		sum += rowA[k] * rowB[k]
	}
	return sum
}

func fillCholeskyRow(lower, corr [][]float64, i int) error {
	for j := 0; j <= i; j++ {
		sum := corr[i][j] - choleskyDot(lower[i], lower[j], j)
		if i != j {
			lower[i][j] = sum / lower[j][j]
			continue
		}
		if sum <= 1e-12 || math.IsNaN(sum) {
			return fmt.Errorf("correlation matrix is not positive definite at index %d", i)
		}
		lower[i][j] = math.Sqrt(sum)
	}
	return nil
}

func permuteCorrMatrix(corr [][]float64, perm []int) [][]float64 {
	n := len(perm)
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			out[i][j] = corr[perm[i]][perm[j]]
		}
	}
	return out
}

func isFiniteFloat(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// ValidateCorrelationRho checks that scalar rho is finite in [0, 0.99].
func ValidateCorrelationRho(rho float64) error {
	if !isFiniteFloat(rho) || rho < 0 || rho > DefaultMaxCorrRho {
		return fmt.Errorf("correlation_rho must be finite in [0, %.2f]", DefaultMaxCorrRho)
	}
	return nil
}
