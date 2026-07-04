# Customisation Guide

How to adapt the suite to your own trading platform and testing needs. Four
common tasks are covered: adding an order type, changing thresholds, adding a
custom metric, and pointing everything at your real API.

## Add a new order type

Order types flow from the protobuf enum through the generator into the client.

1. **Contract.** Add the variant to `OrderType` in `proto/order_types.proto`
   (e.g. `ORDER_TYPE_TRAILING_STOP = 4;`) and run `make proto`.
2. **Generator.** In `extension/data/generator.go`, extend `orderTypeNames` /
   `orderTypeWeights` so the new type is emitted at your desired mix, then add a
   `case "TRAILING_STOP":` to the `switch` that fills in the type-specific fields
   (trail offset, activation price, …). Keep the weights summing sensibly; the
   unit test `TestOrderTypeMix` will flag drift.
3. **Client mapping.** In `extension/order_client.go`, add the entry to
   `typeByName` so the string maps to the protobuf enum. No JS change is needed —
   `generateOrder()` and `placeOrder()` already round-trip arbitrary fields.
4. **Rebuild.** `make build-k6`.

## Change latency thresholds

All SLA gates live in `scripts/lib/thresholds.js`, keyed by scenario. To tighten
the load-test p99, edit the `steadyState` block:

```js
const steadyState = {
  order_place_latency: ['p(95)<80', 'p(99)<300', 'p(99.9)<800'],
  order_error_rate:    ['rate<0.0005'],
  grpc_order_accepted: ['rate>0.997'],
  order_fill_latency:  ['p(95)<40'],
};
```

Thresholds are plain k6 threshold expressions, so you can use any statistic in
`summaryTrendStats` (set in `scripts/main.js`) and add `abortOnFail` /
`delayAbortEval` for breaking-point style gates (see the `stress` block for the
pattern). No rebuild is needed — thresholds are JS.

## Add a custom metric

Say you want `partial_fill_rate`.

1. **Declare it.** Add a field to the `Metrics` struct in
   `extension/metrics/metrics.go` and register it in `Register`:

   ```go
   PartialFillRate *k6m.Metric
   // ...
   PartialFillRate: r.MustNewMetric("partial_fill_rate", k6m.Rate),
   ```

2. **Emit it.** Where the outcome is known (e.g. in `order_client.go` or the
   stream handler), use the emitter:

   ```go
   em.Rate(c.m.PartialFillRate, order.GetStatus() == pb.OrderStatus_ORDER_STATUS_PARTIALLY_FILLED, tags)
   ```

3. **Rebuild** (`make build-k6`), optionally add a threshold in `thresholds.js`
   and a Grafana panel (copy an existing panel in
   `grafana/dashboards/trading-api-dashboard.json` and change the
   `_measurement` filter to `partial_fill_rate`).

Keep tag cardinality low — tags become InfluxDB series. `symbol`, `order_type`,
`zone`, `error_class` are safe; per-order IDs are not.

## Adjust the load profiles

Executor shapes live in `scripts/lib/scenarios.js`. To model, say, 2,000 orders/s
sustained, raise the `load` hold target and (if needed) shorten per-iteration
think time. Remember effective throughput ≈ `activeVUs / meanIterationSeconds`;
if each lifecycle takes ~150ms, 100 VUs yields ~650 orders/s. To push higher
without linearly growing VUs, consider the `constant-arrival-rate` or
`ramping-arrival-rate` executors, which target a *rate* directly:

```js
load: {
  executor: 'ramping-arrival-rate',
  startRate: 0, timeUnit: '1s',
  preAllocatedVUs: 200, maxVUs: 800,
  stages: [
    { duration: '5m', target: 2000 },
    { duration: '10m', target: 2000 },
    { duration: '2m', target: 0 },
  ],
  exec: 'orderLifecycle',
},
```

## Point at your real trading API

1. **Contracts.** Replace `proto/order_service.proto` and
   `proto/order_types.proto` with your platform's `.proto` files (or edit ours to
   match), keeping the generated package importable as `tradingpb`. Run
   `make proto`.
2. **Client bodies.** In `extension/order_client.go` and
   `extension/market_data_client.go`, adjust the request construction and
   response field access to your messages. The JS surface (`placeOrder`,
   `cancelOrder`, …), the metric emission, and the correlation logic are
   transport-shaped but message-agnostic, so they usually need only field-name
   tweaks.
3. **Auth.** Implement real login in `session_manager.go` (`Login` RPC, or an
   OAuth/token exchange) and set `API_KEY` via env. If your platform uses mutual
   TLS, set `TLS=true` and provide certs to the gRPC dial options in
   `extension/order_client.go` (`dialOpts`).
4. **Endpoints.** Set `ORDER_ADDR` / `MARKET_ADDR` to your hosts and remove the
   `mockserver` service from `docker-compose.yml`.
5. **Rebuild & run.** `make build-k6 && make smoke` first — always shake out
   connectivity and auth with the smoke profile before a full load run.

## Run distributed across regions

Launch one runner per zone against the shared InfluxDB:

```bash
ZONE=asia   ORDER_ADDR=sg.trade.example:9090 make load
ZONE=europe ORDER_ADDR=fra.trade.example:9090 make load
ZONE=us     ORDER_ADDR=nyc.trade.example:9090 make load
```

Each runner tags its samples with `zone`, so the dashboard and thresholds
aggregate globally while still letting you break down per region.
