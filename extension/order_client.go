package trading

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/rafliputraa/xk6-trading/extension/data"
	"github.com/rafliputraa/xk6-trading/extension/lib"
	xmetrics "github.com/rafliputraa/xk6-trading/extension/metrics"
	tradingpb "github.com/rafliputraa/xk6-trading/proto/generated"

	"go.k6.io/k6/js/modules"
	k6m "go.k6.io/k6/metrics"
)

// nominalPoolSize models the in-flight-call budget of a single multiplexed
// HTTP/2 connection for the connection_pool_utilization gauge. It is a display
// convention, not a hard limit.
const nominalPoolSize = 100

// Client is the per-VU gRPC trading client exposed to JS as the object returned
// by `trading.newClient(cfg)`. One Client == one VU == one authenticated
// session == one pooled HTTP/2 connection (per service).
type Client struct {
	vu     modules.VU
	cfg    Config
	m      *xmetrics.Metrics
	logger zerolog.Logger

	dialMu     sync.Mutex
	orderConn  *grpc.ClientConn
	orderCli   tradingpb.OrderServiceClient
	marketConn *grpc.ClientConn
	marketCli  tradingpb.MarketDataServiceClient

	session *SessionManager
	corr    *lib.Correlation
	gen     *data.Generator
	rng     *rand.Rand

	activeCalls int64  // atomic; feeds connection_pool_utilization
	lastHeap    uint64 // for memory_heap_delta

	streamCancel context.CancelFunc
	updates      chan *tradingpb.OrderUpdate
}

// ---------------------------------------------------------------------------
// Enum translation helpers (JS strings <-> protobuf enums)
// ---------------------------------------------------------------------------

var sideByName = map[string]tradingpb.Side{
	"BUY": tradingpb.Side_SIDE_BUY, "SELL": tradingpb.Side_SIDE_SELL,
}
var typeByName = map[string]tradingpb.OrderType{
	"MARKET":    tradingpb.OrderType_ORDER_TYPE_MARKET,
	"LIMIT":     tradingpb.OrderType_ORDER_TYPE_LIMIT,
	"STOP_LOSS": tradingpb.OrderType_ORDER_TYPE_STOP_LOSS,
}
var tifByName = map[string]tradingpb.TimeInForce{
	"GTC": tradingpb.TimeInForce_TIME_IN_FORCE_GTC,
	"IOC": tradingpb.TimeInForce_TIME_IN_FORCE_IOC,
	"FOK": tradingpb.TimeInForce_TIME_IN_FORCE_FOK,
	"DAY": tradingpb.TimeInForce_TIME_IN_FORCE_DAY,
}

// statusName renders an OrderStatus as a short, dashboard-friendly token.
func statusName(s tradingpb.OrderStatus) string {
	switch s {
	case tradingpb.OrderStatus_ORDER_STATUS_NEW:
		return "NEW"
	case tradingpb.OrderStatus_ORDER_STATUS_ACCEPTED:
		return "ACCEPTED"
	case tradingpb.OrderStatus_ORDER_STATUS_PARTIALLY_FILLED:
		return "PARTIALLY_FILLED"
	case tradingpb.OrderStatus_ORDER_STATUS_FILLED:
		return "FILLED"
	case tradingpb.OrderStatus_ORDER_STATUS_CANCELED:
		return "CANCELED"
	case tradingpb.OrderStatus_ORDER_STATUS_REPLACED:
		return "REPLACED"
	case tradingpb.OrderStatus_ORDER_STATUS_REJECTED:
		return "REJECTED"
	default:
		return "UNSPECIFIED"
	}
}

func isAccepted(s tradingpb.OrderStatus) bool {
	return s == tradingpb.OrderStatus_ORDER_STATUS_ACCEPTED ||
		s == tradingpb.OrderStatus_ORDER_STATUS_PARTIALLY_FILLED ||
		s == tradingpb.OrderStatus_ORDER_STATUS_FILLED
}

// ---------------------------------------------------------------------------
// Lifecycle: connect / login / close
// ---------------------------------------------------------------------------

// ensureVU binds the per-VU generator/session/correlation on first use, once
// k6 has entered VU (not init) context and a stable global VU id exists.
func (c *Client) ensureVU() error {
	state := c.vu.State()
	if state == nil {
		return errors.New("trading: RPCs must be called from the default function, not init context")
	}
	if c.gen == nil {
		vuID := int64(state.VUIDGlobal)
		c.gen = data.NewGenerator(vuID, c.cfg.Zone, c.cfg.Seed)
		c.session = NewSessionManager(c.gen.TraderID(), c.cfg.Zone)
		c.corr = lib.NewCorrelation()
		c.rng = rand.New(rand.NewSource(vuID*6364136223846793005 + c.cfg.Seed + 1))
	}
	return nil
}

func (c *Client) dialOpts() []grpc.DialOption {
	var creds credentials.TransportCredentials
	if c.cfg.TLS {
		creds = credentials.NewTLS(nil) // system roots; skip-verify handled server-side in prod
	} else {
		creds = insecure.NewCredentials()
	}
	return []grpc.DialOption{grpc.WithTransportCredentials(creds)}
}

// connectOrder lazily dials the OrderService. Safe under concurrent first-use.
func (c *Client) connectOrder() error {
	c.dialMu.Lock()
	defer c.dialMu.Unlock()
	if c.orderConn != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.cfg.dialTimeout())
	defer cancel()
	conn, err := grpc.DialContext(ctx, c.cfg.OrderAddr,
		append(c.dialOpts(), grpc.WithBlock())...)
	if err != nil {
		return fmt.Errorf("dial order service %s: %w", c.cfg.OrderAddr, err)
	}
	c.orderConn = conn
	c.orderCli = tradingpb.NewOrderServiceClient(conn)
	return nil
}

// login authenticates the trader (idempotent — SessionManager caches the token).
// Exposed to JS as `client.login()`; returns the session token string.
func (c *Client) login() (string, error) {
	if err := c.ensureVU(); err != nil {
		return "", err
	}
	if err := c.connectOrder(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(c.vu.Context(), c.cfg.rpcTimeout())
	defer cancel()
	return c.session.Ensure(ctx, c.cfg.APIKey, func(ctx context.Context, req *tradingpb.LoginRequest) (*tradingpb.LoginResponse, error) {
		return c.orderCli.Login(ctx, req)
	})
}

// Login is the JS-facing wrapper; it throws on failure so scripts can `try`.
func (c *Client) Login() map[string]interface{} {
	tok, err := c.login()
	if err != nil {
		return map[string]interface{}{"ok": false, "error": err.Error(), "traderId": c.traderID()}
	}
	return map[string]interface{}{"ok": true, "token": tok, "traderId": c.traderID()}
}

func (c *Client) traderID() string {
	if c.gen != nil {
		return c.gen.TraderID()
	}
	return ""
}

// Close releases the pooled connections and stops any update stream.
func (c *Client) Close() {
	if c.streamCancel != nil {
		c.streamCancel()
	}
	c.dialMu.Lock()
	defer c.dialMu.Unlock()
	if c.orderConn != nil {
		_ = c.orderConn.Close()
		c.orderConn = nil
	}
	if c.marketConn != nil {
		_ = c.marketConn.Close()
		c.marketConn = nil
	}
}

// ---------------------------------------------------------------------------
// Data generation exposed to JS
// ---------------------------------------------------------------------------

// GenerateOrder returns a realistic order spec as a plain JS object without
// placing it, so scripts can inspect or override fields before submission.
func (c *Client) GenerateOrder() map[string]interface{} {
	if err := c.ensureVU(); err != nil {
		return map[string]interface{}{"error": err.Error()}
	}
	return specToMap(c.gen.NextOrder())
}

func specToMap(s data.OrderSpec) map[string]interface{} {
	return map[string]interface{}{
		"traderId":       s.TraderID,
		"symbol":         s.Symbol,
		"side":           s.Side,
		"type":           s.Type,
		"timeInForce":    s.TimeInForce,
		"price":          s.Price,
		"stopPrice":      s.StopPrice,
		"quantity":       s.Quantity,
		"idempotencyKey": s.IdempotencyKey,
	}
}

func specFromMap(m map[string]interface{}) data.OrderSpec {
	get := func(k string) string {
		if v, ok := m[k]; ok && v != nil {
			return fmt.Sprintf("%v", v)
		}
		return ""
	}
	return data.OrderSpec{
		TraderID:       get("traderId"),
		Symbol:         get("symbol"),
		Side:           get("side"),
		Type:           get("type"),
		TimeInForce:    get("timeInForce"),
		Price:          get("price"),
		StopPrice:      get("stopPrice"),
		Quantity:       get("quantity"),
		IdempotencyKey: get("idempotencyKey"),
	}
}

// ---------------------------------------------------------------------------
// PlaceOrder
// ---------------------------------------------------------------------------

// PlaceOrder submits an order (retrying transient failures with jittered
// backoff) and records the full metric suite. It returns a result object rather
// than throwing, so business rejects are recorded as data, not script errors.
func (c *Client) PlaceOrder(spec map[string]interface{}) map[string]interface{} {
	if err := c.ensureVU(); err != nil {
		return errResult(err)
	}
	if _, err := c.login(); err != nil {
		return errResult(fmt.Errorf("login: %w", err))
	}

	s := specFromMap(spec)
	em := c.m.NewEmitter(c.vu.Context(), c.vu.State().Samples)
	baseTags := c.m.Tags("order_type", s.Type, "symbol", s.Symbol, "zone", c.cfg.Zone)

	req := &tradingpb.PlaceOrderRequest{
		Symbol:      s.Symbol,
		Side:        sideByName[s.Side],
		OrderType:   typeByName[s.Type],
		TimeInForce: tifByName[s.TimeInForce],
		Price:       s.Price,
		StopPrice:   s.StopPrice,
		Quantity:    s.Quantity,
	}

	var (
		resp    *tradingpb.PlaceOrderResponse
		lastErr error
		class   = lib.ClassNone
	)
	createNanos := lib.NowNanos()

	for attempt := 0; attempt <= c.cfg.MaxRetries; attempt++ {
		requestID := lib.NewRequestID()
		req.Ctx = &tradingpb.RequestContext{
			RequestId:           requestID,
			IdempotencyKey:      s.IdempotencyKey,
			TraderId:            s.TraderID,
			SessionToken:        c.session.Token(),
			ClientSendUnixNanos: lib.NowNanos(),
			Zone:                c.cfg.Zone,
		}

		ctx, cancel := context.WithTimeout(c.vu.Context(), c.cfg.rpcTimeout())
		atomic.AddInt64(&c.activeCalls, 1)
		start := time.Now()
		r, err := c.orderCli.PlaceOrder(c.session.authContext(ctx, requestID), req)
		rtt := time.Since(start)
		atomic.AddInt64(&c.activeCalls, -1)
		cancel()

		// Client-observed RTT is recorded for every physical attempt.
		em.Trend(c.m.OrderPlaceLatency, rtt, baseTags.With("attempt", itoaSmall(attempt)))

		if err == nil {
			resp = r
			class = lib.ClassNone
			break
		}
		class = lib.Classify(err)
		lastErr = err
		em.Count(c.m.ErrorsByClass, 1, c.m.Tags("error_class", string(class), "op", "place"))
		if !class.Retriable() || attempt == c.cfg.MaxRetries {
			break
		}
		time.Sleep(lib.Backoff(attempt, c.cfg.backoffBase(), c.cfg.backoffMax(), c.rng))
	}

	// Utilisation + counters emitted regardless of outcome.
	em.Gauge(c.m.ConnectionPoolUtilization,
		float64(atomic.LoadInt64(&c.activeCalls))/float64(nominalPoolSize),
		c.m.Tags("zone", c.cfg.Zone))
	em.Count(c.m.OrdersPlaced, 1, baseTags)
	em.Count(c.m.OrdersByType, 1, c.m.Tags("order_type", s.Type))

	if resp == nil {
		// Transport / retriable exhaustion — REST fallback if configured.
		if c.cfg.EnableRESTFallback && class == lib.ClassNetwork {
			if fb := c.restFallbackPlace(s, em, baseTags); fb != nil {
				return fb
			}
		}
		em.Rate(c.m.OrderErrorRate, true, baseTags)
		em.Rate(c.m.GRPCOrderAccepted, false, baseTags)
		return map[string]interface{}{
			"ok": false, "error": errStr(lastErr), "errorClass": string(class),
			"symbol": s.Symbol, "type": s.Type,
		}
	}

	order := resp.GetOrder()
	accepted := isAccepted(order.GetStatus())

	// Server-side service time (independent of network RTT).
	if resp.GetServerAckUnixNanos() > 0 && resp.GetServerRecvUnixNanos() > 0 {
		em.Trend(c.m.OrderPlaceServerLatency,
			time.Duration(resp.GetServerAckUnixNanos()-resp.GetServerRecvUnixNanos()), baseTags)
	}
	em.Rate(c.m.GRPCOrderAccepted, accepted, baseTags)
	em.Rate(c.m.OrderErrorRate, order.GetStatus() == tradingpb.OrderStatus_ORDER_STATUS_REJECTED, baseTags)

	// Track for lifecycle follow-ups (cancel/replace) and fill-latency matching.
	c.corr.Track(&lib.OrderRecord{
		RequestID:      req.Ctx.GetRequestId(),
		IdempotencyKey: s.IdempotencyKey,
		OrderID:        order.GetOrderId(),
		Symbol:         s.Symbol,
		CreatedNanos:   createNanos,
		LastStatus:     int32(order.GetStatus()),
	})
	// Synchronous ACCEPTED counts immediately toward fill latency; async fills
	// are captured by DrainOrderUpdates.
	if accepted {
		if lat := c.corr.MarkAccepted(order.GetOrderId(), lib.NowNanos()); lat > 0 {
			em.Trend(c.m.OrderFillLatency, time.Duration(lat), baseTags)
		}
	}

	return map[string]interface{}{
		"ok":         accepted,
		"orderId":    order.GetOrderId(),
		"status":     statusName(order.GetStatus()),
		"symbol":     s.Symbol,
		"type":       s.Type,
		"side":       s.Side,
		"quantity":   s.Quantity,
		"price":      s.Price,
		"rejectCode": int(order.GetRejectReason()),
	}
}

// restFallbackPlace is a stub for the graceful-degradation path. A real
// implementation would POST to c.cfg.RESTBaseURL; here it records that the
// fallback fired so dashboards can surface degradation events.
func (c *Client) restFallbackPlace(s data.OrderSpec, em *xmetrics.Emitter, tags *k6m.TagSet) map[string]interface{} {
	em.Count(c.m.ErrorsByClass, 1, c.m.Tags("error_class", "network", "op", "place_rest_fallback"))
	c.logger.Warn().Str("symbol", s.Symbol).Msg("gRPC unavailable — REST fallback engaged")
	// Not wired to a live REST endpoint in the mock stack; return nil so the
	// caller records the original failure honestly rather than a fake success.
	return nil
}

// ---------------------------------------------------------------------------
// CancelOrder / ReplaceOrder / GetOrderStatus
// ---------------------------------------------------------------------------

// CancelOrder cancels a resting order by id (idempotent via RequestContext).
func (c *Client) CancelOrder(orderID string) map[string]interface{} {
	if err := c.ensureVU(); err != nil {
		return errResult(err)
	}
	em := c.m.NewEmitter(c.vu.Context(), c.vu.State().Samples)
	tags := c.m.Tags("zone", c.cfg.Zone, "op", "cancel")

	requestID := lib.NewRequestID()
	ctx, cancel := context.WithTimeout(c.vu.Context(), c.cfg.rpcTimeout())
	defer cancel()
	start := time.Now()
	resp, err := c.orderCli.CancelOrder(c.session.authContext(ctx, requestID), &tradingpb.CancelOrderRequest{
		OrderId: orderID,
		Ctx:     c.reqCtx(requestID),
	})
	em.Trend(c.m.CancellationLatency, time.Since(start), tags)

	if err != nil {
		class := lib.Classify(err)
		em.Count(c.m.ErrorsByClass, 1, c.m.Tags("error_class", string(class), "op", "cancel"))
		em.Rate(c.m.CancellationSuccessRate, false, tags)
		return map[string]interface{}{"ok": false, "error": err.Error(), "errorClass": string(class)}
	}
	ok := resp.GetCanceled()
	em.Rate(c.m.CancellationSuccessRate, ok, tags)
	if ok {
		c.corr.MarkTerminal(orderID, int32(tradingpb.OrderStatus_ORDER_STATUS_CANCELED), lib.NowNanos())
	}
	return map[string]interface{}{"ok": ok, "orderId": orderID, "status": statusName(resp.GetOrder().GetStatus())}
}

// ReplaceOrder modifies price and/or quantity of a resting order.
func (c *Client) ReplaceOrder(orderID, newPrice, newQuantity string) map[string]interface{} {
	if err := c.ensureVU(); err != nil {
		return errResult(err)
	}
	em := c.m.NewEmitter(c.vu.Context(), c.vu.State().Samples)
	tags := c.m.Tags("zone", c.cfg.Zone, "op", "replace")

	requestID := lib.NewRequestID()
	ctx, cancel := context.WithTimeout(c.vu.Context(), c.cfg.rpcTimeout())
	defer cancel()
	start := time.Now()
	resp, err := c.orderCli.ReplaceOrder(c.session.authContext(ctx, requestID), &tradingpb.ReplaceOrderRequest{
		OrderId:     orderID,
		NewPrice:    newPrice,
		NewQuantity: newQuantity,
		Ctx:         c.reqCtx(requestID),
	})
	em.Trend(c.m.ReplacementLatency, time.Since(start), tags)

	if err != nil {
		class := lib.Classify(err)
		em.Count(c.m.ErrorsByClass, 1, c.m.Tags("error_class", string(class), "op", "replace"))
		em.Rate(c.m.ReplacementSuccessRate, false, tags)
		return map[string]interface{}{"ok": false, "error": err.Error(), "errorClass": string(class)}
	}
	ok := resp.GetReplaced()
	em.Rate(c.m.ReplacementSuccessRate, ok, tags)
	return map[string]interface{}{"ok": ok, "orderId": resp.GetOrder().GetOrderId(), "status": statusName(resp.GetOrder().GetStatus())}
}

// GetOrderStatus polls the current state of an order.
func (c *Client) GetOrderStatus(orderID string) map[string]interface{} {
	if err := c.ensureVU(); err != nil {
		return errResult(err)
	}
	requestID := lib.NewRequestID()
	ctx, cancel := context.WithTimeout(c.vu.Context(), c.cfg.rpcTimeout())
	defer cancel()
	resp, err := c.orderCli.GetOrderStatus(c.session.authContext(ctx, requestID), &tradingpb.GetOrderStatusRequest{
		OrderId: orderID,
		Ctx:     c.reqCtx(requestID),
	})
	if err != nil {
		return map[string]interface{}{"ok": false, "error": err.Error()}
	}
	o := resp.GetOrder()
	return map[string]interface{}{
		"ok": true, "orderId": o.GetOrderId(), "status": statusName(o.GetStatus()),
		"filledQuantity": o.GetFilledQuantity(), "avgFillPrice": o.GetAvgFillPrice(),
	}
}

// RecordRuntimeStats samples Go runtime memory + emits memory_heap_delta. Call
// it sparingly (e.g. once per soak iteration) — ReadMemStats stops the world.
func (c *Client) RecordRuntimeStats() {
	if c.vu.State() == nil {
		return
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	em := c.m.NewEmitter(c.vu.Context(), c.vu.State().Samples)
	tags := c.m.Tags("zone", c.cfg.Zone)
	delta := float64(0)
	if c.lastHeap > 0 {
		delta = float64(int64(ms.HeapAlloc) - int64(c.lastHeap))
	}
	c.lastHeap = ms.HeapAlloc
	em.Gauge(c.m.MemoryHeapDelta, delta, tags)
}

func (c *Client) reqCtx(requestID string) *tradingpb.RequestContext {
	return &tradingpb.RequestContext{
		RequestId:           requestID,
		TraderId:            c.traderID(),
		SessionToken:        c.session.Token(),
		ClientSendUnixNanos: lib.NowNanos(),
		Zone:                c.cfg.Zone,
	}
}

// ---------------------------------------------------------------------------
// small helpers
// ---------------------------------------------------------------------------

func errResult(err error) map[string]interface{} {
	return map[string]interface{}{"ok": false, "error": err.Error()}
}

func errStr(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func itoaSmall(v int) string {
	if v >= 0 && v < 10 {
		return string(rune('0' + v))
	}
	return fmt.Sprintf("%d", v)
}
