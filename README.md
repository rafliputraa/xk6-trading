# xk6-trading — Enterprise Trading API Load-Testing Suite

A production-grade [k6](https://k6.io) load-testing framework for a
high-performance trading execution platform (gRPC order service + streaming
market data). The heavy lifting — order placement, session pooling, correlation
tracking, custom metrics, realistic data generation — lives in a **custom Go k6
extension** (`k6/x/trading`), driven by clean JavaScript scenario scripts. A
self-contained **mock gRPC backend** lets the entire stack run end-to-end with
one command, and results stream live into **InfluxDB → Grafana**.

> **Design note on "K6 in Go."** k6 test *scripts* are JavaScript by design;
> k6 itself and its *extensions* are Go. This suite follows the real-world
> professional pattern: performance-critical trading logic is compiled Go
> (`extension/`), exposed to k6 as the `k6/x/trading` module, and orchestrated
> by JS scenarios (`scripts/`). You get Go's speed and type-safety on the hot
> path and k6's first-class scenario/threshold/executor model for test control.

---

## Table of contents

- [Architecture at a glance](#architecture-at-a-glance)
- [Quick start (docker compose)](#quick-start-docker-compose)
- [Quick start (local binaries)](#quick-start-local-binaries)
- [The five scenarios](#the-five-scenarios)
- [Metrics & SLA thresholds](#metrics--sla-thresholds)
- [Reading the results](#reading-the-results)
- [Project layout](#project-layout)
- [Customising for your own API](#customising-for-your-own-api)
- [Troubleshooting](#troubleshooting)

---

## Architecture at a glance

```
 ┌────────────────────┐    gRPC (protobuf)    ┌─────────────────────┐
 │   custom k6 binary │ ────────────────────▶ │  Order Service       │
 │  ┌──────────────┐  │   PlaceOrder / Cancel │  (mock or your API)  │
 │  │ scripts/*.js │  │   Replace / Status    │                      │
 │  │  scenarios   │  │   StreamOrderUpdates  │  Market Data Service │
 │  └──────┬───────┘  │ ◀──────────────────── │  StreamMarketData    │
 │   k6/x/trading (Go)│    server streams     └─────────────────────┘
 │  gRPC client · session pool · data gen · custom metrics
 └─────────┬──────────┘
           │ k6 metrics (line protocol, xk6-output-influxdb)
           ▼
   ┌───────────────┐        ┌───────────────┐
   │  InfluxDB v2  │ ─────▶ │    Grafana    │  real-time dashboard
   └───────────────┘  Flux  └───────────────┘
```

See [ARCHITECTURE.md](ARCHITECTURE.md) for the full design, session-pooling
rationale, and the correlation/metric pipeline.

---

## Quick start (docker compose)

Requires Docker with the Compose plugin. No Go/k6/protoc needed on your machine —
everything is built inside the images.

```bash
# 1. Bring up InfluxDB, Grafana and the mock trading backend.
docker compose up -d --build

# 2. Run a scenario (smoke is the fast sanity check).
K6_SCENARIO=smoke docker compose run --rm k6

# 3. Watch it live in Grafana → http://localhost:3000  (admin / admin)
#    Dashboard: "Trading API — K6 Load Test"

# 4. Tear down when done.
docker compose down -v
```

Swap `smoke` for `load`, `stress`, `spike`, or `soak`. The mock backend, InfluxDB
and Grafana keep running between scenario runs, so you can fire several in a row.

---

## Quick start (local binaries)

Requires Go 1.21+, `protoc`, and Docker only for InfluxDB/Grafana.

```bash
make tools        # install xk6 + protoc-gen-go(+grpc)
make proto        # generate protobuf bindings into proto/generated
make build-k6     # compile ./k6 with the trading extension + influxdb output
make mock         # compile ./mockserver/mockserver

# terminal 1 — start the mock backend
make run-mock

# terminal 2 — start metrics infra only, then run a scenario
docker compose up -d influxdb grafana
make smoke        # or: make load / stress / spike / soak
```

`make <scenario>` writes an HTML report to `reports/summary_<scenario>.html` and
streams live metrics to InfluxDB.

---

## The five scenarios

| Scenario | Executor | Shape | Purpose |
|----------|----------|-------|---------|
| **smoke** | per-vu-iterations | 5 VUs × 1 lifecycle, ≤30s | API connectivity & basic flow sanity |
| **load** | ramping-vus | 0→100 (5m), hold 100 (10m), →0 (2m) | Sustained ~600 orders/s; the reference SLA run |
| **stress** | ramping-vus | 0→500 (10m), hold 500 (5m) | Find the breaking point (aborts past the knee) |
| **spike** | ramping-vus | 50 → **300** → 50 | Sudden surge; recovery & circuit-breaker behaviour |
| **soak** | constant-vus | 75 VUs × 120m | Leak / drift detection over time |

Exactly one scenario is activated per run, chosen by the `K6_SCENARIO`
environment variable. Definitions live in
[`scripts/lib/scenarios.js`](scripts/lib/scenarios.js).

Each VU iteration runs the full **order lifecycle**: generate a realistic order
(50% market / 40% limit / 10% stop-loss) → place it → replace ~30% of limit
orders → cancel ~50% → drain the async fill feed.

---

## Metrics & SLA thresholds

Because order flow goes over gRPC inside the Go extension, the suite emits its
own custom metrics rather than relying on k6's built-in HTTP metrics:

| Metric | Type | Meaning |
|--------|------|---------|
| `order_place_latency` | trend | Client-observed PlaceOrder round-trip (ms) |
| `order_place_server_latency` | trend | Server ack − recv (pure service time) |
| `order_fill_latency` | trend | Create → ACCEPTED confirmation |
| `replacement_latency` / `cancellation_latency` | trend | Amend / cancel RTT |
| `grpc_order_accepted` | rate | % of orders reaching ACCEPTED+ (SLA ≥ 99.5%) |
| `order_error_rate` | rate | Failed/rejected fraction (SLA < 0.1%) |
| `cancellation_success_rate` / `replacement_success_rate` | rate | Lifecycle success |
| `connection_pool_utilization` | gauge | In-flight calls ÷ nominal budget |
| `memory_heap_delta` | gauge | Go heap growth per sample (soak leak signal) |
| `orders_placed` / `orders_by_type` / `errors_by_class` | counter | Throughput & breakdowns |
| `market_tick_staleness` / `cross_region_latency` | trend | Market-data & multi-region signals |

The reference **load** SLA (see [`scripts/lib/thresholds.js`](scripts/lib/thresholds.js)):

```
order_place_latency:  p(95) < 100ms · p(99) < 500ms · p(99.9) < 1000ms
order_error_rate:     rate  < 0.1%
grpc_order_accepted:  rate  ≥ 99.5%
order_fill_latency:   p(95) < 50ms
```

The **stress** scenario turns latency/error thresholds into
`abortOnFail` gates so the run stops as soon as the system is clearly past its
knee — the abort point *is* the breaking point.

---

## Reading the results

Three views, live and post-run:

1. **Grafana** (live): throughput, p50/p95/p99 latency, error breakdown by
   category, active VUs, acceptance rate, pool utilization, heap drift.
2. **HTML report** (`reports/summary_<scenario>.html`): min/avg/med/p90/p95/p99/max
   per metric, business rates, and a pass/fail SLA table with a red/green banner.
3. **Console summary**: a compact percentile + threshold digest printed at the
   end of every run.

For how to interpret p99 vs. acceptance rate vs. heap drift, read
[PERFORMANCE_INSIGHTS.md](PERFORMANCE_INSIGHTS.md).

---

## Project layout

```
.
├── proto/                     # gRPC + protobuf contracts (source of truth)
│   ├── order_types.proto
│   ├── order_service.proto
│   └── generated/             # protoc output (make proto)
├── extension/                 # the k6/x/trading Go extension
│   ├── trading.go             # module registration + newClient
│   ├── config.go              # JS-supplied client config
│   ├── session_manager.go     # single-login-per-trader pooling
│   ├── order_client.go        # PlaceOrder/Cancel/Replace/Status + retries
│   ├── market_data_client.go  # order-update + market-data streams
│   ├── data/                  # symbols, distributions, order generator (+tests)
│   ├── metrics/               # custom metric registration & emission
│   └── lib/                   # backoff, correlation, error classification
├── mockserver/                # runnable in-memory gRPC backend
├── scripts/                   # k6 JS: main.js + lib/{config,scenarios,thresholds,lifecycle,report}
├── grafana/                   # datasource + dashboard provisioning
├── docker-compose.yml         # InfluxDB + Grafana + mock + k6
├── Dockerfile.mock            # builds the mock backend
├── Dockerfile.k6              # builds the custom k6 binary
└── Makefile                   # proto / build / run / scenarios
```

---

## Customising for your own API

The mock backend exists only so the suite runs out of the box. To point it at a
real trading platform:

1. Replace `proto/*.proto` with your service's contracts (or adjust ours) and
   run `make proto`.
2. Map your RPCs in `extension/order_client.go` (the method bodies) — the JS API
   and metrics stay the same.
3. Set `ORDER_ADDR` / `MARKET_ADDR` (and `TLS=true`, `API_KEY=…`) to your
   endpoints and drop the `mockserver` service from compose.

Full walkthrough — new order types, new metrics, new thresholds — in
[CUSTOMIZATION_GUIDE.md](CUSTOMIZATION_GUIDE.md).

---

## Troubleshooting

**`make build-k6` can't find `protoc`.** Install the Protocol Buffers compiler
(`brew install protobuf` / `apt install protobuf-compiler`), then `make tools`
for the Go plugins.

**k6 exits with "connection refused" during setup.** The order service isn't
reachable at `ORDER_ADDR`. With compose, ensure `docker compose up -d` finished
and the `mockserver` container is healthy (`docker compose ps`).

**Grafana panels are empty.** Confirm the run used `--out xk6-influxdb=…` (the
`make` targets and compose set this), that InfluxDB is healthy, and that the
dashboard's **Datasource** variable points at the provisioned InfluxDB. Data
appears within one `K6_INFLUXDB_PUSH_INTERVAL` (1s).

**InfluxDB auth errors.** The token in `docker-compose.yml`,
`grafana/provisioning/datasources/influxdb.yml`, and the `k6` service env must
match. They ship aligned to `supersecrettoken-change-me`; change all three
together for anything beyond local use.

**Reports aren't written in Docker.** The k6 container's working dir is
read-only for the report path. Mount a writable volume and set
`REPORT_DIR=/out` (add `-v $PWD/reports:/out` to the `docker compose run`),
or run scenarios via the local `make` targets which write to `./reports`.
