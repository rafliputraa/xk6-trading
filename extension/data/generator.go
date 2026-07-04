package data

import (
	"fmt"
	"math/rand"
	"strconv"
	"sync/atomic"

	"github.com/rafliputraa/xk6-trading/extension/lib"
)

// OrderSpec is a transport-agnostic description of an order to place. The gRPC
// client translates it into a protobuf PlaceOrderRequest. Keeping it free of
// protobuf types makes the generator trivially unit-testable and reusable by a
// future REST fallback path.
type OrderSpec struct {
	TraderID       string
	Symbol         string
	Side           string // "BUY" | "SELL"
	Type           string // "MARKET" | "LIMIT" | "STOP_LOSS"
	TimeInForce    string // "GTC" | "IOC" | "FOK" | "DAY"
	Price          string // "" for market
	StopPrice      string // set only for STOP_LOSS
	Quantity       string
	IdempotencyKey string
}

// Order-type mix from the brief: 50% market, 40% limit, 10% stop-loss.
var orderTypeWeights = []float64{0.50, 0.40, 0.10}
var orderTypeNames = []string{"MARKET", "LIMIT", "STOP_LOSS"}

// Generator produces a deterministic-yet-realistic order stream for one VU.
// Determinism (seeded rng) lets multi-region runners reproduce identical flows
// for apples-to-apples cross-zone latency comparison.
type Generator struct {
	rng      *rand.Rand
	traderID string
	zone     string
	nonce    int64 // monotonically increments to vary idempotency keys
}

// TraderPoolSize is the fixed universe of distinct trader identities. VUs are
// mapped into this pool so a 5000-VU run still models 1000 real accounts.
const TraderPoolSize = 1000

// NewGenerator builds a per-VU generator. `vuID` is k6's globally-unique VU id;
// `seed` lets a runner shift the whole stream deterministically per zone.
func NewGenerator(vuID int64, zone string, seed int64) *Generator {
	// Fold vuID into the trader pool so identities repeat realistically.
	traderNum := ((vuID - 1 + seed) % TraderPoolSize)
	if traderNum < 0 {
		traderNum += TraderPoolSize
	}
	return &Generator{
		rng:      rand.New(rand.NewSource(vuID*2862933555777941757 + seed)),
		traderID: fmt.Sprintf("TRADER-%s-%04d", zone, traderNum),
		zone:     zone,
	}
}

// TraderID exposes the deterministic identity assigned to this VU.
func (g *Generator) TraderID() string { return g.traderID }

// Zone exposes the assigned region.
func (g *Generator) Zone() string { return g.zone }

// NextOrder builds one realistic OrderSpec.
func (g *Generator) NextOrder() OrderSpec {
	inst := Universe[g.rng.Intn(len(Universe))]

	side := "BUY"
	if g.rng.Float64() < 0.5 {
		side = "SELL"
	}

	typ := orderTypeNames[WeightedPick(g.rng, orderTypeWeights)]

	// Quantity: lognormal, median ~ 40 lots, p99 ~ 100x median, snapped to lot
	// size and clamped to the 100..10,000 share band from the brief.
	rawQty := Lognormal(g.rng, 40*inst.LotSize, 100)
	qty := SnapDown(Clamp(rawQty, 100, 10000), inst.LotSize)
	if qty < inst.LotSize {
		qty = inst.LotSize
	}

	spec := OrderSpec{
		TraderID:       g.traderID,
		Symbol:         inst.Symbol,
		Side:           side,
		Type:           typ,
		TimeInForce:    "GTC",
		Quantity:       formatNum(qty, inst.LotSize),
		IdempotencyKey: lib.NewIdempotencyKey(g.traderID, inst.Symbol, atomic.AddInt64(&g.nonce, 1)),
	}

	switch typ {
	case "MARKET":
		spec.TimeInForce = "IOC" // market orders don't rest on the book
	case "LIMIT":
		// Limit price within ±0.5% of mid (a realistic passive spread), snapped
		// to tick. Buys sit slightly below mid, sells slightly above.
		px := NormalAround(g.rng, inst.RefPrice, 0.002, 0.005)
		if side == "BUY" {
			px = Clamp(px, inst.RefPrice*0.995, inst.RefPrice)
		} else {
			px = Clamp(px, inst.RefPrice, inst.RefPrice*1.005)
		}
		spec.Price = formatNum(SnapDown(px, inst.TickSize), inst.TickSize)
	case "STOP_LOSS":
		// Protective stop placed ~2% away from mid in the losing direction.
		var stop float64
		if side == "SELL" {
			stop = inst.RefPrice * 0.98
		} else {
			stop = inst.RefPrice * 1.02
		}
		spec.StopPrice = formatNum(SnapDown(stop, inst.TickSize), inst.TickSize)
	}

	return spec
}

// formatNum renders a value with just enough decimals to represent the tick/lot
// step, avoiding noisy trailing zeros while never losing precision.
func formatNum(v, step float64) string {
	prec := 0
	for s := step; s < 1 && prec < 8; s *= 10 {
		prec++
	}
	return strconv.FormatFloat(v, 'f', prec, 64)
}
