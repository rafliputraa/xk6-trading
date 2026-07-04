package trading

import (
	"context"
	"fmt"
	"io"
	"time"

	"google.golang.org/grpc"

	"github.com/rafliputraa/xk6-trading/extension/lib"
	xmetrics "github.com/rafliputraa/xk6-trading/extension/metrics"
	tradingpb "github.com/rafliputraa/xk6-trading/proto/generated"
)

// This file covers the two server-streaming paths:
//   1. StreamOrderUpdates — the async fill feed that lets us measure true
//      create->ACCEPTED fill latency (and doubles as the WebSocket fallback).
//   2. StreamMarketData    — a protobuf-framed market-data tape used to measure
//      tick staleness and cross-region jitter.

// connectMarket lazily dials the MarketDataService.
func (c *Client) connectMarket() error {
	c.dialMu.Lock()
	defer c.dialMu.Unlock()
	if c.marketConn != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.cfg.dialTimeout())
	defer cancel()
	conn, err := grpc.DialContext(ctx, c.cfg.MarketAddr, append(c.dialOpts(), grpc.WithBlock())...)
	if err != nil {
		return fmt.Errorf("dial market service %s: %w", c.cfg.MarketAddr, err)
	}
	c.marketConn = conn
	c.marketCli = tradingpb.NewMarketDataServiceClient(conn)
	return nil
}

// StartOrderUpdateStream opens the async order-update feed once per VU and
// pumps events into a buffered channel that DrainOrderUpdates consumes. Idempotent.
func (c *Client) StartOrderUpdateStream() map[string]interface{} {
	if err := c.ensureVU(); err != nil {
		return errResult(err)
	}
	if c.updates != nil {
		return map[string]interface{}{"ok": true, "already": true}
	}
	if _, err := c.login(); err != nil {
		return errResult(err)
	}

	streamCtx, cancel := context.WithCancel(c.vu.Context())
	c.streamCancel = cancel
	requestID := lib.NewRequestID()
	stream, err := c.orderCli.StreamOrderUpdates(c.session.authContext(streamCtx, requestID),
		&tradingpb.StreamOrderUpdatesRequest{Ctx: c.reqCtx(requestID)})
	if err != nil {
		cancel()
		return errResult(fmt.Errorf("open order-update stream: %w", err))
	}

	c.updates = make(chan *tradingpb.OrderUpdate, 4096)
	go func() {
		defer close(c.updates)
		for {
			upd, err := stream.Recv()
			if err != nil {
				return // EOF or context cancel on ramp-down
			}
			select {
			case c.updates <- upd:
			default:
				// Drop on backpressure rather than block the reader — a slow
				// consumer must not stall the fill feed.
			}
		}
	}()
	return map[string]interface{}{"ok": true}
}

// DrainOrderUpdates consumes buffered order updates for up to budgetMs, matching
// ACCEPTED/terminal transitions back to the placing request to emit accurate
// order_fill_latency. Returns how many updates were processed.
func (c *Client) DrainOrderUpdates(budgetMs int) map[string]interface{} {
	if c.updates == nil {
		return map[string]interface{}{"ok": false, "error": "stream not started", "processed": 0}
	}
	em := c.m.NewEmitter(c.vu.Context(), c.vu.State().Samples)
	deadline := time.After(time.Duration(budgetMs) * time.Millisecond)
	processed := 0
	for {
		select {
		case upd, open := <-c.updates:
			if !open {
				return map[string]interface{}{"ok": true, "processed": processed, "closed": true}
			}
			c.handleUpdate(em, upd)
			processed++
		case <-deadline:
			return map[string]interface{}{"ok": true, "processed": processed}
		case <-c.vu.Context().Done():
			return map[string]interface{}{"ok": true, "processed": processed, "canceled": true}
		}
	}
}

func (c *Client) handleUpdate(em *xmetrics.Emitter, upd *tradingpb.OrderUpdate) {
	o := upd.GetOrder()
	tags := c.m.Tags("symbol", o.GetSymbol(), "zone", c.cfg.Zone, "status", statusName(o.GetStatus()))
	if isAccepted(o.GetStatus()) {
		if lat := c.corr.MarkAccepted(o.GetOrderId(), o.GetUpdatedAtUnixNanos()); lat > 0 {
			em.Trend(c.m.OrderFillLatency, time.Duration(lat), tags)
		}
	}
	switch o.GetStatus() {
	case tradingpb.OrderStatus_ORDER_STATUS_FILLED,
		tradingpb.OrderStatus_ORDER_STATUS_CANCELED,
		tradingpb.OrderStatus_ORDER_STATUS_REJECTED:
		c.corr.MarkTerminal(o.GetOrderId(), int32(o.GetStatus()), o.GetUpdatedAtUnixNanos())
	}
}

// SubscribeMarketData streams ticks for the given symbols for durationMs,
// recording tick staleness (now - exchange ts) and a one-way cross-region
// latency estimate (recv - server_emit). Returns the tick count observed.
func (c *Client) SubscribeMarketData(symbols []string, durationMs int) map[string]interface{} {
	if err := c.ensureVU(); err != nil {
		return errResult(err)
	}
	if err := c.connectMarket(); err != nil {
		return errResult(err)
	}
	em := c.m.NewEmitter(c.vu.Context(), c.vu.State().Samples)

	streamCtx, cancel := context.WithTimeout(c.vu.Context(), time.Duration(durationMs)*time.Millisecond)
	defer cancel()
	requestID := lib.NewRequestID()
	stream, err := c.marketCli.StreamMarketData(c.session.authContext(streamCtx, requestID),
		&tradingpb.SubscribeRequest{Ctx: c.reqCtx(requestID), Symbols: symbols})
	if err != nil {
		return errResult(fmt.Errorf("subscribe market data: %w", err))
	}

	count := 0
	for {
		tick, err := stream.Recv()
		if err == io.EOF || streamCtx.Err() != nil {
			break
		}
		if err != nil {
			return map[string]interface{}{"ok": false, "error": err.Error(), "ticks": count}
		}
		now := lib.NowNanos()
		tags := c.m.Tags("symbol", tick.GetSymbol(), "zone", c.cfg.Zone)
		if tick.GetExchangeUnixNanos() > 0 {
			em.Trend(c.m.MarketTickStaleness, time.Duration(now-tick.GetExchangeUnixNanos()), tags)
		}
		if tick.GetServerEmitUnixNanos() > 0 {
			em.Trend(c.m.CrossRegionLatency, time.Duration(now-tick.GetServerEmitUnixNanos()), tags)
		}
		count++
	}
	return map[string]interface{}{"ok": true, "ticks": count}
}
