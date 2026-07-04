// ============================================================================
//  xk6-trading · k6 entrypoint
// ----------------------------------------------------------------------------
//  Selects ONE load profile via K6_SCENARIO and drives the order lifecycle
//  through the custom Go gRPC client (k6/x/trading). Run through the custom k6
//  binary produced by `make build-k6`:
//
//     K6_SCENARIO=load ./k6 run --out xk6-influxdb=http://localhost:8086 scripts/main.js
// ============================================================================

import exec from 'k6/execution';
import trading from 'k6/x/trading';

import { SCENARIO, ZONE, clientConfig } from './lib/config.js';
import { activeScenario } from './lib/scenarios.js';
import { thresholdsFor } from './lib/thresholds.js';
import { runLifecycle } from './lib/lifecycle.js';
import { buildHTML, buildText } from './lib/report.js';

// One client per VU (module scope runs once per VU): one authenticated session,
// one pooled HTTP/2 connection — the "single login per trader" strategy.
const client = trading.newClient(clientConfig);

export const options = {
  scenarios: activeScenario(SCENARIO),
  thresholds: thresholdsFor(SCENARIO),
  // Percentiles surfaced in the end-of-test summary + HTML report.
  summaryTrendStats: ['min', 'avg', 'med', 'p(90)', 'p(95)', 'p(99)', 'p(99.9)', 'max'],
  // Keep DNS/conn noise out of the picture; the extension owns transport.
  noConnectionReuse: false,
  discardResponseBodies: true,
};

// setup runs once before the test. It verifies connectivity so a broken
// endpoint fails fast with a clear message instead of a wall of VU errors.
export function setup() {
  const probe = trading.newClient(clientConfig);
  const login = probe.login();
  probe.close();
  if (login.ok === false) {
    // Fail fast with a clear message rather than a wall of per-VU errors.
    throw new Error(`setup: cannot reach order service at ${clientConfig.orderAddr}: ${login.error}`);
  }
  return { warm: true, scenario: SCENARIO, zone: ZONE };
}

// orderLifecycle is the exec function referenced by every scenario.
export function orderLifecycle() {
  runLifecycle(client, exec.vu.iterationInInstance);
}

// teardown runs once after the test.
export function teardown() {
  client.close();
}

// handleSummary emits a styled HTML report, a machine-readable JSON dump, and a
// compact console summary. Files land in $REPORT_DIR (default ./reports).
export function handleSummary(data) {
  const dir = __ENV.REPORT_DIR || 'reports';
  const htmlPath = `${dir}/summary_${SCENARIO}.html`;
  const jsonPath = `${dir}/summary_${SCENARIO}.json`;

  const out = {};
  out['stdout'] = buildText(data, SCENARIO);
  out[htmlPath] = buildHTML(data, SCENARIO, ZONE);
  out[jsonPath] = JSON.stringify(data, null, 2);
  return out;
}
