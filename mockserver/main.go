// Command mockserver is a self-contained, in-memory implementation of the
// trading OrderService and MarketDataService. It exists so the entire load-test
// stack (custom k6 + InfluxDB + Grafana) runs end-to-end with `docker compose
// up` and no real trading API. It deliberately injects small, tunable latency
// and a configurable reject rate so the metrics and thresholds exercise real code paths.
package main

import (
	"context"
	"flag"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"

	tradingpb "github.com/rafliputraa/xk6-trading/proto/generated"
)

// Config holds the tunable behaviour of the mock, all overridable via flags so
// the same binary can model a fast healthy venue or a degraded one.
type Config struct {
	OrderAddr    string
	MarketAddr   string
	BaseLatency  time.Duration // artificial service time floor
	JitterMax    time.Duration // added uniform jitter
	FillDelay    time.Duration // create -> async FILLED delay
	RejectRate   float64       // fraction of orders the risk engine rejects
	TickInterval time.Duration // market-data cadence per symbol
}

func main() {
	cfg := Config{}
	var baseMs, jitterMs, fillMs, tickMs int
	flag.StringVar(&cfg.OrderAddr, "order-addr", ":9090", "listen addr for OrderService")
	flag.StringVar(&cfg.MarketAddr, "market-addr", ":9091", "listen addr for MarketDataService")
	flag.IntVar(&baseMs, "base-latency-ms", 3, "artificial service-time floor (ms)")
	flag.IntVar(&jitterMs, "jitter-ms", 8, "max added jitter (ms)")
	flag.IntVar(&fillMs, "fill-delay-ms", 25, "async create->FILLED delay (ms)")
	flag.Float64Var(&cfg.RejectRate, "reject-rate", 0.003, "risk-engine reject fraction")
	flag.IntVar(&tickMs, "tick-ms", 100, "market data tick interval per symbol (ms)")
	flag.Parse()

	cfg.BaseLatency = time.Duration(baseMs) * time.Millisecond
	cfg.JitterMax = time.Duration(jitterMs) * time.Millisecond
	cfg.FillDelay = time.Duration(fillMs) * time.Millisecond
	cfg.TickInterval = time.Duration(tickMs) * time.Millisecond

	logger := zerolog.New(os.Stderr).With().Timestamp().Str("svc", "mock").Logger()

	// Generous keepalive + high concurrent-stream ceiling so a single VU's
	// multiplexed connection can carry thousands of orders/sec.
	serverOpts := []grpc.ServerOption{
		grpc.MaxConcurrentStreams(1 << 16),
		grpc.KeepaliveParams(keepalive.ServerParameters{
			MaxConnectionIdle: 15 * time.Minute,
			Time:              30 * time.Second,
			Timeout:           10 * time.Second,
		}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             5 * time.Second,
			PermitWithoutStream: true,
		}),
	}

	orderSrv := newOrderService(cfg, logger)
	marketSrv := newMarketService(cfg, logger)

	orderGRPC := grpc.NewServer(serverOpts...)
	marketGRPC := grpc.NewServer(serverOpts...)
	tradingpb.RegisterOrderServiceServer(orderGRPC, orderSrv)
	tradingpb.RegisterMarketDataServiceServer(marketGRPC, marketSrv)

	serve := func(name, addr string, s *grpc.Server) {
		lis, err := net.Listen("tcp", addr)
		if err != nil {
			logger.Fatal().Err(err).Str("addr", addr).Msgf("%s listen failed", name)
		}
		logger.Info().Str("addr", addr).Msgf("%s listening", name)
		if err := s.Serve(lis); err != nil {
			logger.Error().Err(err).Msgf("%s serve stopped", name)
		}
	}

	go serve("OrderService", cfg.OrderAddr, orderGRPC)
	go serve("MarketDataService", cfg.MarketAddr, marketGRPC)

	logger.Info().
		Dur("base_latency", cfg.BaseLatency).
		Dur("jitter", cfg.JitterMax).
		Float64("reject_rate", cfg.RejectRate).
		Msg("mock trading backend ready")

	// Graceful shutdown on SIGINT/SIGTERM.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	logger.Info().Msg("shutting down")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		orderGRPC.GracefulStop()
		marketGRPC.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		orderGRPC.Stop()
		marketGRPC.Stop()
	}
}
