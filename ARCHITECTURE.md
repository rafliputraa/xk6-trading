# Architecture

This document explains how the suite is put together and, more importantly, why
each design choice was made. The guiding principle is that everything on the
per-order hot path is compiled Go, while test *control* — how many virtual users,
for how long, against which SLA — stays in k6's JavaScript layer where it belongs.

## System design

```
        JavaScript (test control)                 Go (hot path)
 ┌────────────────────────────────┐   ┌──────────────────────────────────────┐
 │ scripts/main.js                │   │ extension/  (compiled into k6 binary) │
 │  · options.scenarios (executor)│   │  trading.go      module registration  │
 │  · options.thresholds (SLA)    │   │  order_client.go PlaceOrder/Cancel/... │
 │  · orderLifecycle() exec fn    │──▶│  market_data_client.go  streams        │
 │ scripts/lib/lifecycle.js       │   │  session_manager.go  login pooling     │
 │  generate→place→replace→cancel │   │  data/  generator, symbols, dists      │
 │ scripts/lib/report.js          │   │  metrics/  custom metric emission      │
 └───────────────┬────────────────┘   │  lib/  backoff, correlation, errors    │
                 │                     └──────────────────┬───────────────────┘
                 │ trading.newClient(cfg)                 │ gRPC (protobuf)
                 ▼                                        ▼
        one Client per VU  ───────────────▶  Order Service / Market Data Service
                 │ k6 samples                    (mock backend, or your API)
                 ▼
     xk6-output-influxdb ──▶ InfluxDB v2 ──(Flux)──▶ Grafana dashboard
```

The custom k6 binary is produced by `xk6 build`, which links the `k6/x/trading`
extension and the InfluxDB v2 output into a single static executable. At runtime
k6 spins up N virtual users (goroutines, each with an isolated JS runtime); each
VU runs `scripts/main.js` top-to-bottom once (init), then repeatedly calls the
`orderLifecycle` exec function according to the active scenario's executor.

## Why a Go extension instead of pure JS

k6 ships native `k6/net/grpc`, so a pure-JS suite is possible. We chose a Go
extension for three reasons that matter at 10k+ orders/second:

The **per-order cost** is far lower in Go. Protobuf marshaling, UUID v7
generation, idempotency-key hashing, price/quantity sampling from statistical
distributions, and correlation bookkeeping all run as native code rather than
interpreted JS, so the load generator itself is less likely to become the
bottleneck you're trying to measure.

**Session pooling and connection ownership** are explicit. The extension holds
one authenticated session and one multiplexed HTTP/2 connection per VU, exactly
modelling "one login per trader." With `k6/net/grpc` the connection lifecycle is
managed per-iteration by the script, which is harder to reason about at scale.

**Domain fidelity.** Order generation, error classification, and the
create→accept→fill correlation are first-class typed Go, unit-tested and
benchmarked (`go test -bench`), instead of ad-hoc JS scattered across scripts.

## Session pooling: one login per trader

`SessionManager` (`extension/session_manager.go`) implements the pooling
strategy. A VU logs in once; the token is cached with its expiry and attached to
every subsequent RPC as gRPC metadata (`authorization: Bearer …`). The token is
only refreshed when it is within 30s of expiry, and refresh is guarded by a
double-checked lock so the order-update goroutine and the main iteration loop
never race to re-authenticate.

This matters because real trading venues authenticate a *session*, not each
order. Re-logging-in per order would (a) misrepresent the load profile the venue
actually sees and (b) swamp the auth service instead of the order path you care
about. Because module-scope code runs once per VU, `trading.newClient(cfg)` in
`main.js` naturally yields one client — and therefore one session and one pooled
connection — per virtual user.

## Request correlation flow

Every RPC carries a `RequestContext` with a **UUID v7** `request_id` (unique per
physical attempt) and a stable `idempotency_key` (constant across retries of the
same logical intent). UUID v7 is time-ordered, so request IDs sort chronologically
in traces and keep InfluxDB tag locality sensible.

```
 place intent ──┐
                ├─ idempotency_key = v5(traderId|symbol|nonce)   (stable)
   attempt #1 ──┤   request_id = v7()  ── PlaceOrder ─▶ server assigns order_id
   attempt #2 ──┘   request_id = v7'() (retry, same idempotency_key)
                          │
                          ▼
        Correlation.Track(request_id → order_id, timeline)
                          │
   StreamOrderUpdates ────┴──▶ ACCEPTED/FILLED events matched back by order_id
                               → order_fill_latency (create → accepted)
```

`Correlation` (`extension/lib/correlation.go`) is a per-VU map, RWMutex-guarded
because the async order-update stream is consumed on a separate goroutine from
the iteration loop. It records each order's create time, first-ACCEPTED time and
terminal time, which is what makes create→accept fill latency measurable rather
than guessed.

## Idempotency & resilience

`order_client.go` retries only *retriable* failures — network and rate-limit
classes — using exponential backoff with full jitter
(`lib.Backoff`, AWS-style) so thousands of VUs don't resynchronise their retries
after a blip. Deterministic failures (validation, business rejects) are never
retried; retrying them would waste capacity and pollute the acceptance metric.
Each retry reuses the same idempotency key, so a server that already booked the
order can dedupe. Error classification lives in `lib/errors.go`, which maps gRPC
status codes onto a small, low-cardinality `ErrorClass` set that the Grafana
"error breakdown by category" panel groups on.

## Metric aggregation pipeline

Custom metrics are registered exactly once against k6's shared registry (guarded
by a `sync.Once` in the root module, using the registry exposed during init) and
emitted per-operation through a single choke point (`metrics.push`) that becomes
a no-op once the VU context is cancelled — this is what prevents "send on closed
channel" panics during ramp-down. Samples carry low-cardinality tags
(`test_scenario`, `order_type`, `symbol`, `zone`, `error_class`) so InfluxDB
series cardinality stays bounded.

From there: k6 batches samples and the `xk6-output-influxdb` output writes them
to InfluxDB v2 in line protocol on a 1s push interval; Grafana queries InfluxDB
with Flux, computing rolling percentiles (`aggregateWindow` + `quantile`) and
per-category sums for the live dashboard. The same samples feed the end-of-test
`handleSummary`, which renders the HTML report and console digest.

## Distributed / multi-region testing

The suite is built to shard across regions without code changes. Each runner is
launched with `ZONE=asia|europe|us`; the generator seeds trader identities and
its order stream deterministically per `(vuID, zone, seed)`, so runs are
reproducible and comparable across zones. All runners write to one shared
InfluxDB bucket, and the dashboard/thresholds aggregate across them — the
"single coordinator aggregates many runners" pattern. `cross_region_latency`
(derived from server-emit vs. client-receive timestamps on market ticks) and
`market_tick_staleness` give per-zone network-quality signals. Zone-aware VU
assignment is deterministic sharding: `trader = (vuID + seed) mod 1000`, so a
5000-VU global run still models a realistic 1000-account universe.

## Mock backend

`mockserver/` is an in-memory implementation of both services used purely so the
stack runs end-to-end. It injects a tunable service-time floor plus jitter (so
latency percentiles have real signal), a small configurable risk-reject rate,
rare `ResourceExhausted` backpressure (to exercise the client's retry/backoff
path), and an asynchronous FILLED transition pushed over `StreamOrderUpdates`.
It is deliberately not a matching engine — it models the *observable latency and
lifecycle behaviour* a load test needs, not real price-time priority.
