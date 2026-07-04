// SLA thresholds, expressed against the extension's CUSTOM metrics.
//
// A note on metric names: because order placement goes over gRPC inside the Go
// extension (not k6's built-in http/grpc modules), the canonical latency metric
// is `order_place_latency` and the canonical error metric is
// `order_error_rate`. They play the roles the brief assigns to
// http_req_duration and http_req_failed respectively. See PERFORMANCE_INSIGHTS.md.

// Common SLA applied to the steady-state scenarios (load/soak).
const steadyState = {
  // Latency percentiles (milliseconds).
  order_place_latency: ['p(95)<100', 'p(99)<500', 'p(99.9)<1000'],
  // Error budget: < 0.1%.
  order_error_rate: ['rate<0.001'],
  // Business SLA: >= 99.5% of orders reach an ACCEPTED (or better) state.
  grpc_order_accepted: ['rate>0.995'],
  // Create -> ACCEPTED confirmation must be quick.
  order_fill_latency: ['p(95)<50'],
};

// Per-scenario thresholds. `abortOnFail` on the stress scenario turns the
// threshold into a live breaking-point detector.
export const thresholdsByScenario = {
  smoke: {
    order_place_latency: ['p(95)<200'],
    order_error_rate: ['rate<0.05'],
    grpc_order_accepted: ['rate>0.95'],
  },

  load: steadyState,

  stress: {
    // We EXPECT these to eventually fail — that failure point is the result.
    // abortOnFail stops the run once the system is clearly past its knee, so we
    // don't waste 5 minutes hammering a saturated service.
    order_place_latency: [
      { threshold: 'p(99)<1000', abortOnFail: true, delayAbortEval: '30s' },
    ],
    order_error_rate: [
      { threshold: 'rate<0.01', abortOnFail: true, delayAbortEval: '30s' },
    ],
  },

  spike: {
    // Looser during the spike; the interesting signal is recovery time, read
    // from the latency time-series in Grafana rather than a pass/fail gate.
    order_place_latency: ['p(95)<500', 'p(99)<2000'],
    order_error_rate: ['rate<0.02'],
  },

  soak: {
    ...steadyState,
    // Guard against slow latency drift: the whole-run p99 must still hold.
    order_place_latency: ['p(95)<100', 'p(99)<500', 'p(99.9)<1000'],
    // Memory must not trend upward without bound over 2 hours.
    memory_heap_delta: ['avg<5000000'], // avg heap delta per sample < 5 MB
  },
};

export function thresholdsFor(scenario) {
  return thresholdsByScenario[scenario] || steadyState;
}
