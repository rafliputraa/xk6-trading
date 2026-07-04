package data

import (
	"strconv"
	"testing"
)

// TestUniverseSize locks in the brief's "50+ symbols" requirement.
func TestUniverseSize(t *testing.T) {
	if SymbolCount < 50 {
		t.Fatalf("expected >= 50 instruments, got %d", SymbolCount)
	}
}

// TestOrderTypeMix asserts the generated mix lands near 50/40/10 over a large
// sample (±3% tolerance for RNG noise).
func TestOrderTypeMix(t *testing.T) {
	g := NewGenerator(1, "asia", 0)
	const n = 50000
	counts := map[string]int{}
	for i := 0; i < n; i++ {
		counts[g.NextOrder().Type]++
	}
	assertNear(t, "MARKET", float64(counts["MARKET"])/n, 0.50, 0.03)
	assertNear(t, "LIMIT", float64(counts["LIMIT"])/n, 0.40, 0.03)
	assertNear(t, "STOP_LOSS", float64(counts["STOP_LOSS"])/n, 0.10, 0.03)
}

// TestOrderInvariants checks every generated order is internally consistent.
func TestOrderInvariants(t *testing.T) {
	g := NewGenerator(7, "us", 42)
	for i := 0; i < 20000; i++ {
		o := g.NextOrder()
		if o.Symbol == "" || o.TraderID == "" || o.IdempotencyKey == "" {
			t.Fatalf("empty required field: %+v", o)
		}
		qty, err := strconv.ParseFloat(o.Quantity, 64)
		if err != nil || qty < 100 || qty > 10000 {
			t.Fatalf("quantity out of band: %q (%v)", o.Quantity, err)
		}
		switch o.Type {
		case "LIMIT":
			if o.Price == "" {
				t.Fatalf("limit order missing price: %+v", o)
			}
		case "STOP_LOSS":
			if o.StopPrice == "" {
				t.Fatalf("stop order missing stop price: %+v", o)
			}
		case "MARKET":
			if o.Price != "" {
				t.Fatalf("market order should not carry a price: %+v", o)
			}
		}
	}
}

// TestDeterminism ensures identical seeds reproduce identical streams — the
// property multi-region runners rely on for comparable results.
func TestDeterminism(t *testing.T) {
	a := NewGenerator(3, "europe", 99)
	b := NewGenerator(3, "europe", 99)
	for i := 0; i < 1000; i++ {
		oa, ob := a.NextOrder(), b.NextOrder()
		if oa != ob {
			t.Fatalf("streams diverged at %d:\n a=%+v\n b=%+v", i, oa, ob)
		}
	}
}

func assertNear(t *testing.T, label string, got, want, tol float64) {
	t.Helper()
	if d := got - want; d < -tol || d > tol {
		t.Errorf("%s share = %.3f, want %.3f ± %.3f", label, got, want, tol)
	}
}

// BenchmarkNextOrder guards against order-generation becoming a hot-path
// bottleneck at 10k+ orders/sec. Run with: go test -bench=. -benchmem
func BenchmarkNextOrder(b *testing.B) {
	g := NewGenerator(1, "asia", 0)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = g.NextOrder()
	}
}
