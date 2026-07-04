package main

import (
	"math/rand"
	"strconv"
	"sync"
	"time"

	"github.com/rs/zerolog"

	"github.com/rafliputraa/xk6-trading/extension/data"
	tradingpb "github.com/rafliputraa/xk6-trading/proto/generated"
)

// marketService streams synthetic market ticks. Prices follow a small
// random walk around each instrument's reference price so the tape looks alive
// and staleness/jitter metrics have real signal.
type marketService struct {
	tradingpb.UnimplementedMarketDataServiceServer

	cfg    Config
	logger zerolog.Logger

	refs map[string]float64
}

func newMarketService(cfg Config, logger zerolog.Logger) *marketService {
	refs := make(map[string]float64, len(data.Universe))
	for _, inst := range data.Universe {
		refs[inst.Symbol] = inst.RefPrice
	}
	return &marketService{cfg: cfg, logger: logger, refs: refs}
}

func (s *marketService) refPrice(symbol string) float64 {
	if p, ok := s.refs[symbol]; ok {
		return p
	}
	return 100.0
}

// StreamMarketData emits ticks for each requested symbol every cfg.TickInterval
// until the client cancels. A per-stream RNG keeps the walk independent across
// concurrent subscribers.
func (s *marketService) StreamMarketData(req *tradingpb.SubscribeRequest, stream tradingpb.MarketDataService_StreamMarketDataServer) error {
	symbols := req.GetSymbols()
	if len(symbols) == 0 {
		// Default to a small liquid basket if the caller subscribes to nothing.
		symbols = []string{"BBCA", "BTCUSDT", "ETHUSDT"}
	}

	// last-price state per symbol for the random walk.
	var mu sync.Mutex
	last := make(map[string]float64, len(symbols))
	for _, sym := range symbols {
		last[sym] = s.refPrice(sym)
	}
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))

	ticker := time.NewTicker(s.cfg.TickInterval)
	defer ticker.Stop()

	for {
		select {
		case <-stream.Context().Done():
			return nil
		case <-ticker.C:
			for _, sym := range symbols {
				mu.Lock()
				mid := last[sym]
				// ±0.05% step, mean-reverting toward the reference price.
				ref := s.refPrice(sym)
				mid += (rng.NormFloat64() * mid * 0.0005) + (ref-mid)*0.01
				last[sym] = mid
				mu.Unlock()

				spread := mid * 0.0002 // 2 bps spread
				now := time.Now().UnixNano()
				tick := &tradingpb.MarketTick{
					Symbol:            sym,
					BidPrice:          fmtPrice(mid - spread/2),
					AskPrice:          fmtPrice(mid + spread/2),
					LastPrice:         fmtPrice(mid),
					Volume:            strconv.Itoa(100 + rng.Intn(9900)),
					ExchangeUnixNanos: now - int64(time.Duration(rng.Intn(2000))*time.Microsecond), // slight exchange lag
					ServerEmitUnixNanos: now,
				}
				if err := stream.Send(tick); err != nil {
					return err
				}
			}
		}
	}
}

func fmtPrice(v float64) string {
	return strconv.FormatFloat(v, 'f', 4, 64)
}
