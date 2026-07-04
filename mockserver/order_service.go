package main

import (
	"context"
	"math/rand"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	tradingpb "github.com/rafliputraa/xk6-trading/proto/generated"
)

// subscriber is one active StreamOrderUpdates consumer.
type subscriber struct {
	traderID string
	ch       chan *tradingpb.OrderUpdate
}

// orderService is an in-memory OrderService. It is safe for high-concurrency
// access: a RWMutex guards the order book, and a separate mutex guards the
// subscriber registry so the fill feed never contends with the order path.
type orderService struct {
	tradingpb.UnimplementedOrderServiceServer

	cfg    Config
	logger zerolog.Logger

	mu     sync.RWMutex
	orders map[string]*tradingpb.Order

	subMu sync.RWMutex
	subs  map[string][]*subscriber

	// Per-goroutine RNG is not shared; a mutex-guarded source keeps reject
	// decisions reproducible-ish without a global lock hot path.
	rngMu sync.Mutex
	rng   *rand.Rand
}

func newOrderService(cfg Config, logger zerolog.Logger) *orderService {
	return &orderService{
		cfg:    cfg,
		logger: logger,
		orders: make(map[string]*tradingpb.Order, 1<<16),
		subs:   make(map[string][]*subscriber),
		rng:    rand.New(rand.NewSource(time.Now().UnixNano())),
	}
}

// simulateLatency models service time: a fixed floor plus uniform jitter. This
// is what makes the latency percentiles in Grafana meaningful.
func (s *orderService) simulateLatency() {
	d := s.cfg.BaseLatency
	if s.cfg.JitterMax > 0 {
		s.rngMu.Lock()
		j := time.Duration(s.rng.Int63n(int64(s.cfg.JitterMax)))
		s.rngMu.Unlock()
		d += j
	}
	time.Sleep(d)
}

func (s *orderService) chance(p float64) bool {
	s.rngMu.Lock()
	defer s.rngMu.Unlock()
	return s.rng.Float64() < p
}

func traderFrom(ctx context.Context, fallback string) string {
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if v := md.Get("x-trader-id"); len(v) > 0 && v[0] != "" {
			return v[0]
		}
	}
	return fallback
}

// Login issues a short-lived session token. Any api key is accepted.
func (s *orderService) Login(ctx context.Context, req *tradingpb.LoginRequest) (*tradingpb.LoginResponse, error) {
	return &tradingpb.LoginResponse{
		SessionToken:       "sess-" + uuid.NewString(),
		ExpiresAtUnixNanos: time.Now().Add(1 * time.Hour).UnixNano(),
	}, nil
}

// PlaceOrder validates, risk-checks and books an order. Deterministic rejects
// (bad qty/price) surface as a REJECTED order; transient backpressure surfaces
// as a gRPC ResourceExhausted so the client's error classifier is exercised.
func (s *orderService) PlaceOrder(ctx context.Context, req *tradingpb.PlaceOrderRequest) (*tradingpb.PlaceOrderResponse, error) {
	recv := time.Now().UnixNano()

	// Rare rate-limit backpressure (transient, retriable on the client).
	if s.chance(0.001) {
		return nil, status.Error(codes.ResourceExhausted, "risk gateway throttled: rate limit")
	}

	s.simulateLatency()

	trader := traderFrom(ctx, req.GetCtx().GetTraderId())
	now := time.Now().UnixNano()
	order := &tradingpb.Order{
		OrderId:            uuid.NewString(),
		ClientOrderId:      req.GetCtx().GetIdempotencyKey(),
		TraderId:           trader,
		Symbol:             req.GetSymbol(),
		Side:               req.GetSide(),
		OrderType:          req.GetOrderType(),
		TimeInForce:        req.GetTimeInForce(),
		Price:              req.GetPrice(),
		StopPrice:          req.GetStopPrice(),
		Quantity:           req.GetQuantity(),
		CreatedAtUnixNanos: now,
		UpdatedAtUnixNanos: now,
	}

	if reason := s.validate(req); reason != tradingpb.RejectReason_REJECT_REASON_UNSPECIFIED {
		order.Status = tradingpb.OrderStatus_ORDER_STATUS_REJECTED
		order.RejectReason = reason
	} else if s.chance(s.cfg.RejectRate) {
		order.Status = tradingpb.OrderStatus_ORDER_STATUS_REJECTED
		order.RejectReason = tradingpb.RejectReason_REJECT_REASON_RISK_ENGINE_REJECT
	} else {
		order.Status = tradingpb.OrderStatus_ORDER_STATUS_ACCEPTED
	}

	s.mu.Lock()
	s.orders[order.OrderId] = order
	s.mu.Unlock()

	// Accepted orders progress to FILLED asynchronously and are pushed to any
	// StreamOrderUpdates subscriber, modelling a real async fill feed.
	if order.Status == tradingpb.OrderStatus_ORDER_STATUS_ACCEPTED {
		s.broadcast(order)
		go s.scheduleFill(order.OrderId, trader)
	} else {
		s.broadcast(order)
	}

	return &tradingpb.PlaceOrderResponse{
		Order:               order,
		ServerRecvUnixNanos: recv,
		ServerAckUnixNanos:  time.Now().UnixNano(),
	}, nil
}

func (s *orderService) validate(req *tradingpb.PlaceOrderRequest) tradingpb.RejectReason {
	if req.GetSymbol() == "" {
		return tradingpb.RejectReason_REJECT_REASON_INVALID_SYMBOL
	}
	qty, err := strconv.ParseFloat(req.GetQuantity(), 64)
	if err != nil || qty <= 0 {
		return tradingpb.RejectReason_REJECT_REASON_QUANTITY_TOO_LARGE
	}
	if qty > 10000 {
		return tradingpb.RejectReason_REJECT_REASON_QUANTITY_TOO_LARGE
	}
	if req.GetOrderType() == tradingpb.OrderType_ORDER_TYPE_LIMIT {
		if p, err := strconv.ParseFloat(req.GetPrice(), 64); err != nil || p <= 0 {
			return tradingpb.RejectReason_REJECT_REASON_PRICE_OUT_OF_RANGE
		}
	}
	return tradingpb.RejectReason_REJECT_REASON_UNSPECIFIED
}

// scheduleFill transitions an accepted order to FILLED after cfg.FillDelay and
// notifies subscribers, unless it was canceled/replaced in the meantime.
func (s *orderService) scheduleFill(orderID, trader string) {
	time.Sleep(s.cfg.FillDelay)
	s.mu.Lock()
	o, ok := s.orders[orderID]
	if !ok || o.Status != tradingpb.OrderStatus_ORDER_STATUS_ACCEPTED {
		s.mu.Unlock()
		return
	}
	o.Status = tradingpb.OrderStatus_ORDER_STATUS_FILLED
	o.FilledQuantity = o.Quantity
	o.AvgFillPrice = o.Price
	o.UpdatedAtUnixNanos = time.Now().UnixNano()
	filled := cloneOrder(o)
	s.mu.Unlock()
	s.broadcast(filled)
}

func (s *orderService) CancelOrder(ctx context.Context, req *tradingpb.CancelOrderRequest) (*tradingpb.CancelOrderResponse, error) {
	s.simulateLatency()
	s.mu.Lock()
	o, ok := s.orders[req.GetOrderId()]
	if !ok {
		s.mu.Unlock()
		return nil, status.Error(codes.NotFound, "unknown order")
	}
	canceled := false
	if o.Status == tradingpb.OrderStatus_ORDER_STATUS_ACCEPTED ||
		o.Status == tradingpb.OrderStatus_ORDER_STATUS_PARTIALLY_FILLED {
		o.Status = tradingpb.OrderStatus_ORDER_STATUS_CANCELED
		o.UpdatedAtUnixNanos = time.Now().UnixNano()
		canceled = true
	}
	out := cloneOrder(o)
	s.mu.Unlock()
	if canceled {
		s.broadcast(out)
	}
	return &tradingpb.CancelOrderResponse{Order: out, Canceled: canceled}, nil
}

func (s *orderService) ReplaceOrder(ctx context.Context, req *tradingpb.ReplaceOrderRequest) (*tradingpb.ReplaceOrderResponse, error) {
	s.simulateLatency()
	s.mu.Lock()
	old, ok := s.orders[req.GetOrderId()]
	if !ok {
		s.mu.Unlock()
		return nil, status.Error(codes.NotFound, "unknown order")
	}
	if old.Status != tradingpb.OrderStatus_ORDER_STATUS_ACCEPTED {
		out := cloneOrder(old)
		s.mu.Unlock()
		return &tradingpb.ReplaceOrderResponse{Order: out, Replaced: false}, nil
	}
	// Cancel-replace semantics: retire the old id, mint a new order.
	old.Status = tradingpb.OrderStatus_ORDER_STATUS_REPLACED
	old.UpdatedAtUnixNanos = time.Now().UnixNano()

	now := time.Now().UnixNano()
	repl := cloneOrder(old)
	repl.OrderId = uuid.NewString()
	repl.Status = tradingpb.OrderStatus_ORDER_STATUS_ACCEPTED
	if req.GetNewPrice() != "" {
		repl.Price = req.GetNewPrice()
	}
	if req.GetNewQuantity() != "" {
		repl.Quantity = req.GetNewQuantity()
	}
	repl.CreatedAtUnixNanos = now
	repl.UpdatedAtUnixNanos = now
	s.orders[repl.OrderId] = repl
	s.mu.Unlock()

	s.broadcast(repl)
	go s.scheduleFill(repl.OrderId, repl.TraderId)
	return &tradingpb.ReplaceOrderResponse{Order: repl, Replaced: true}, nil
}

func (s *orderService) GetOrderStatus(ctx context.Context, req *tradingpb.GetOrderStatusRequest) (*tradingpb.GetOrderStatusResponse, error) {
	s.mu.RLock()
	o, ok := s.orders[req.GetOrderId()]
	if !ok {
		s.mu.RUnlock()
		return nil, status.Error(codes.NotFound, "unknown order")
	}
	out := cloneOrder(o)
	s.mu.RUnlock()
	return &tradingpb.GetOrderStatusResponse{Order: out}, nil
}

// StreamOrderUpdates registers a subscriber and streams lifecycle events until
// the client disconnects or the context is canceled.
func (s *orderService) StreamOrderUpdates(req *tradingpb.StreamOrderUpdatesRequest, stream tradingpb.OrderService_StreamOrderUpdatesServer) error {
	trader := traderFrom(stream.Context(), req.GetCtx().GetTraderId())
	sub := &subscriber{traderID: trader, ch: make(chan *tradingpb.OrderUpdate, 1024)}

	s.subMu.Lock()
	s.subs[trader] = append(s.subs[trader], sub)
	s.subMu.Unlock()
	defer s.removeSub(trader, sub)

	for {
		select {
		case upd := <-sub.ch:
			if err := stream.Send(upd); err != nil {
				return err
			}
		case <-stream.Context().Done():
			return nil
		}
	}
}

// broadcast fans an order update out to every subscriber for that trader,
// dropping on backpressure so a slow consumer can't stall the order path.
func (s *orderService) broadcast(o *tradingpb.Order) {
	upd := &tradingpb.OrderUpdate{Order: cloneOrder(o), ServerEmitUnixNanos: time.Now().UnixNano()}
	s.subMu.RLock()
	subs := s.subs[o.GetTraderId()]
	s.subMu.RUnlock()
	for _, sub := range subs {
		select {
		case sub.ch <- upd:
		default:
		}
	}
}

func (s *orderService) removeSub(trader string, target *subscriber) {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	list := s.subs[trader]
	for i, sub := range list {
		if sub == target {
			s.subs[trader] = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(s.subs[trader]) == 0 {
		delete(s.subs, trader)
	}
}

// cloneOrder deep-copies via proto.Clone so callers never mutate the stored
// order under a released lock (and so `go vet` copylocks stays quiet — protobuf
// messages must not be copied by value).
func cloneOrder(o *tradingpb.Order) *tradingpb.Order {
	return proto.Clone(o).(*tradingpb.Order)
}
