// Package metrics declares and emits the custom k6 metrics that make trading
// SLAs observable. Metrics are registered exactly once against the k6 registry
// (shared across all VUs) and emitted per-operation with low-cardinality tags
// so InfluxDB/Grafana aggregations stay cheap.
package metrics

import (
	"context"
	"time"

	k6m "go.k6.io/k6/metrics"
)

// Metrics holds pointers to every registered custom metric plus the root tag
// set used to build per-sample tags. One instance is shared process-wide.
type Metrics struct {
	root *k6m.TagSet

	// Latency trends (all in milliseconds; ValueType=Time).
	OrderPlaceLatency       *k6m.Metric // client-observed PlaceOrder RTT
	OrderPlaceServerLatency *k6m.Metric // server ack - server recv (service time)
	OrderFillLatency        *k6m.Metric // create -> ACCEPTED confirmation
	ReplacementLatency      *k6m.Metric // ReplaceOrder RTT
	CancellationLatency     *k6m.Metric // CancelOrder RTT
	MarketTickStaleness     *k6m.Metric // now - exchange_ts on market ticks
	CrossRegionLatency      *k6m.Metric // one-way client->server estimate

	// Business rates (proportion of true observations).
	GRPCOrderAccepted       *k6m.Metric // threshold: >= 0.995
	CancellationSuccessRate *k6m.Metric
	ReplacementSuccessRate  *k6m.Metric
	OrderErrorRate          *k6m.Metric // threshold: < 0.001

	// Gauges (last-value snapshots).
	OrderAcceptanceRate      *k6m.Metric // periodic % snapshot (0..100)
	ConnectionPoolUtilization *k6m.Metric // active/max in [0,1]
	MemoryHeapDelta           *k6m.Metric // heap growth per iteration (bytes)

	// Counters.
	OrdersPlaced  *k6m.Metric
	OrdersByType  *k6m.Metric // tagged order_type
	ErrorsByClass *k6m.Metric // tagged error_class
}

// Register creates every metric on the supplied registry. MustNewMetric panics
// on a duplicate name, so callers must guard with sync.Once (see the module).
func Register(r *k6m.Registry) *Metrics {
	return &Metrics{
		root: r.RootTagSet(),

		OrderPlaceLatency:       r.MustNewMetric("order_place_latency", k6m.Trend, k6m.Time),
		OrderPlaceServerLatency: r.MustNewMetric("order_place_server_latency", k6m.Trend, k6m.Time),
		OrderFillLatency:        r.MustNewMetric("order_fill_latency", k6m.Trend, k6m.Time),
		ReplacementLatency:      r.MustNewMetric("replacement_latency", k6m.Trend, k6m.Time),
		CancellationLatency:     r.MustNewMetric("cancellation_latency", k6m.Trend, k6m.Time),
		MarketTickStaleness:     r.MustNewMetric("market_tick_staleness", k6m.Trend, k6m.Time),
		CrossRegionLatency:      r.MustNewMetric("cross_region_latency", k6m.Trend, k6m.Time),

		GRPCOrderAccepted:       r.MustNewMetric("grpc_order_accepted", k6m.Rate),
		CancellationSuccessRate: r.MustNewMetric("cancellation_success_rate", k6m.Rate),
		ReplacementSuccessRate:  r.MustNewMetric("replacement_success_rate", k6m.Rate),
		OrderErrorRate:          r.MustNewMetric("order_error_rate", k6m.Rate),

		OrderAcceptanceRate:       r.MustNewMetric("order_acceptance_rate", k6m.Gauge),
		ConnectionPoolUtilization: r.MustNewMetric("connection_pool_utilization", k6m.Gauge),
		MemoryHeapDelta:           r.MustNewMetric("memory_heap_delta", k6m.Gauge, k6m.Data),

		OrdersPlaced:  r.MustNewMetric("orders_placed", k6m.Counter),
		OrdersByType:  r.MustNewMetric("orders_by_type", k6m.Counter),
		ErrorsByClass: r.MustNewMetric("errors_by_class", k6m.Counter),
	}
}

// Tags builds a per-sample tag set from key/value pairs on top of the root set.
// Pairs must be even-length; odd trailing keys are ignored.
func (m *Metrics) Tags(pairs ...string) *k6m.TagSet {
	ts := m.root
	for i := 0; i+1 < len(pairs); i += 2 {
		ts = ts.With(pairs[i], pairs[i+1])
	}
	return ts
}

// push is the single choke point for emitting a sample. It is a no-op once the
// VU context is done, preventing "send on closed channel" during ramp-down.
func push(ctx context.Context, out chan<- k6m.SampleContainer, metric *k6m.Metric, tags *k6m.TagSet, v float64) {
	if metric == nil || out == nil {
		return
	}
	k6m.PushIfNotDone(ctx, out, k6m.Sample{
		TimeSeries: k6m.TimeSeries{Metric: metric, Tags: tags},
		Time:       time.Now(),
		Value:      v,
	})
}

// Emitter binds the metric set to a specific VU's context and sample channel so
// call sites don't repeat plumbing. Create one per operation batch.
type Emitter struct {
	M    *Metrics
	ctx  context.Context
	out  chan<- k6m.SampleContainer
}

// NewEmitter binds context + output channel.
func (m *Metrics) NewEmitter(ctx context.Context, out chan<- k6m.SampleContainer) *Emitter {
	return &Emitter{M: m, ctx: ctx, out: out}
}

// Trend emits a duration onto a trend metric (converted to milliseconds, the
// unit k6 uses for Time-typed metrics).
func (e *Emitter) Trend(metric *k6m.Metric, d time.Duration, tags *k6m.TagSet) {
	push(e.ctx, e.out, metric, tags, float64(d)/float64(time.Millisecond))
}

// Rate emits a boolean observation (true=1) onto a rate metric.
func (e *Emitter) Rate(metric *k6m.Metric, ok bool, tags *k6m.TagSet) {
	v := 0.0
	if ok {
		v = 1.0
	}
	push(e.ctx, e.out, metric, tags, v)
}

// Gauge emits a last-value snapshot.
func (e *Emitter) Gauge(metric *k6m.Metric, v float64, tags *k6m.TagSet) {
	push(e.ctx, e.out, metric, tags, v)
}

// Count adds `n` to a counter metric.
func (e *Emitter) Count(metric *k6m.Metric, n float64, tags *k6m.TagSet) {
	push(e.ctx, e.out, metric, tags, n)
}
