package data

import (
	"math"
	"math/rand"
)

// This file centralises the statistical shape of generated traffic. Real order
// flow is not uniform: prices cluster around the mid, and sizes are heavily
// right-skewed (many small clips, a few large blocks). We model prices with a
// truncated normal and quantities with a lognormal.

// NormalAround draws from a normal distribution centred on `mid` with standard
// deviation `mid * relStdDev`, truncated to ±maxRel of the mid so a fat tail
// never produces a negative or absurd price.
func NormalAround(rng *rand.Rand, mid, relStdDev, maxRel float64) float64 {
	std := mid * relStdDev
	// rng.NormFloat64 is a standard normal; scale and shift.
	v := mid + rng.NormFloat64()*std
	lo := mid * (1 - maxRel)
	hi := mid * (1 + maxRel)
	if v < lo {
		v = lo
	}
	if v > hi {
		v = hi
	}
	return v
}

// Lognormal draws a positive, right-skewed value. Parameters are chosen so the
// median is `medianQty` and the p99 is roughly `medianQty * spread`.
func Lognormal(rng *rand.Rand, medianQty, spread float64) float64 {
	// For a lognormal, median = e^mu. A p99/median ratio of `spread` implies
	// sigma = ln(spread) / z99, with z99 ≈ 2.326.
	mu := math.Log(medianQty)
	sigma := math.Log(spread) / 2.326
	if sigma <= 0 {
		sigma = 0.5
	}
	return math.Exp(mu + rng.NormFloat64()*sigma)
}

// SnapDown rounds `v` DOWN to the nearest multiple of `step` (tick/lot snap).
// Rounding down avoids ever exceeding a max-quantity or crossing a price band.
func SnapDown(v, step float64) float64 {
	if step <= 0 {
		return v
	}
	return math.Floor(v/step) * step
}

// Clamp bounds v to [lo, hi].
func Clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// WeightedPick returns an index into `weights` chosen proportionally. Used to
// select order type (50% market / 40% limit / 10% stop-loss) and side.
func WeightedPick(rng *rand.Rand, weights []float64) int {
	var total float64
	for _, w := range weights {
		total += w
	}
	if total <= 0 {
		return 0
	}
	r := rng.Float64() * total
	var acc float64
	for i, w := range weights {
		acc += w
		if r < acc {
			return i
		}
	}
	return len(weights) - 1
}
