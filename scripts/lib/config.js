// Centralised runtime configuration, sourced from environment variables so the
// same scripts run locally, in docker-compose and across distributed runners.
//
// Everything is read once at init time.

const int = (v, d) => (v === undefined || v === '' ? d : parseInt(v, 10));

// The active scenario is chosen by K6_SCENARIO (smoke|load|stress|spike|soak).
export const SCENARIO = (__ENV.K6_SCENARIO || 'smoke').toLowerCase();

// Zone is assigned per runner for multi-region distributed testing. A single
// coordinator launches one runner per zone with ZONE=asia|europe|us; results
// aggregate in the shared InfluxDB bucket.
export const ZONE = (__ENV.ZONE || 'asia').toLowerCase();

// Client configuration passed straight into trading.newClient().
export const clientConfig = {
  orderAddr: __ENV.ORDER_ADDR || 'localhost:9090',
  marketAddr: __ENV.MARKET_ADDR || 'localhost:9091',
  apiKey: __ENV.API_KEY || 'demo-key',
  zone: ZONE,
  seed: int(__ENV.SEED, 0),
  tls: (__ENV.TLS || 'false') === 'true',
  dialTimeoutMs: int(__ENV.DIAL_TIMEOUT_MS, 5000),
  rpcTimeoutMs: int(__ENV.RPC_TIMEOUT_MS, 2000),
  maxRetries: int(__ENV.MAX_RETRIES, 3),
  backoffBaseMs: int(__ENV.BACKOFF_BASE_MS, 20),
  backoffMaxMs: int(__ENV.BACKOFF_MAX_MS, 500),
  enableRestFallback: (__ENV.ENABLE_REST_FALLBACK || 'false') === 'true',
  restBaseUrl: __ENV.REST_BASE_URL || '',
};

// Lifecycle behaviour probabilities from the brief.
export const behaviour = {
  modifyProbability: 0.30, // 30% of placed orders get replaced
  cancelProbability: 0.50, // 50% of placed orders get canceled
  drainBudgetMs: int(__ENV.DRAIN_BUDGET_MS, 40), // async fill-feed drain window
  // Sample the Go runtime memory gauge every N iterations (soak leak detection).
  runtimeSampleEvery: int(__ENV.RUNTIME_SAMPLE_EVERY, 50),
};
