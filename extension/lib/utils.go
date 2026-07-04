// Package lib holds cross-cutting helpers for the xk6-trading extension:
// backoff, UUID/idempotency generation and error classification. Nothing here
// touches k6 internals, so it is independently unit-testable and benchmarkable.
package lib

import (
	"math"
	"math/rand"
	"time"

	"github.com/google/uuid"
)

// NewRequestID returns a UUID v7 string. v7 is time-ordered, so request IDs
// sort chronologically — convenient for distributed tracing and for InfluxDB
// tag cardinality that clusters by time.
func NewRequestID() string {
	id, err := uuid.NewV7()
	if err != nil {
		// NewV7 only errors if the system RNG fails; fall back to v4 so a load
		// test never aborts on ID generation.
		return uuid.NewString()
	}
	return id.String()
}

// NewIdempotencyKey derives a stable key for a single logical intent. Callers
// reuse the SAME key across retries of that intent so the server can dedupe;
// a fresh RequestID is minted per physical attempt.
func NewIdempotencyKey(traderID, symbol string, nonce int64) string {
	// Namespaced UUID v5 keeps the key deterministic for identical inputs
	// without needing server round-trips.
	seed := traderID + "|" + symbol + "|" + itoa(nonce)
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(seed)).String()
}

// Backoff computes an exponential delay with full jitter, capped at max.
//
//	base * 2^attempt, clamped to [0, max], then randomised in [0, computed].
//
// Full jitter (AWS-style) minimises retry synchronisation across thousands of
// VUs hammering the same endpoint after a transient blip.
func Backoff(attempt int, base, max time.Duration, rng *rand.Rand) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	// Guard against shift overflow for large attempt counts.
	exp := math.Pow(2, math.Min(float64(attempt), 30))
	d := time.Duration(float64(base) * exp)
	if d > max || d <= 0 {
		d = max
	}
	if rng == nil {
		return d
	}
	return time.Duration(rng.Int63n(int64(d) + 1))
}

// NowNanos is the monotonic-safe wall clock in Unix nanoseconds. Centralised so
// tests can stub time and so every latency measurement uses one clock source.
func NowNanos() int64 { return time.Now().UnixNano() }

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
