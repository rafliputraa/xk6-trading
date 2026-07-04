// The five load profiles. Each maps to exactly one k6 executor configuration.
// main.js activates only the one named by K6_SCENARIO so a run exercises a
// single, clean profile.
//
// All scenarios share exec: 'orderLifecycle' (defined in main.js).

const EXEC = 'orderLifecycle';

export const scenarioDefs = {
  // (a) SMOKE — sanity check: 5 VUs, one full lifecycle each, 30s cap.
  smoke: {
    executor: 'per-vu-iterations',
    vus: 5,
    iterations: 1,
    maxDuration: '30s',
    exec: EXEC,
    tags: { test_scenario: 'smoke' },
  },

  // (b) LOAD — sustained traffic: 0->100 over 5m, hold 10m, drain 2m.
  //     ~100 VUs * ~6 orders/sec ≈ 600 orders/sec at steady state.
  load: {
    executor: 'ramping-vus',
    startVUs: 0,
    stages: [
      { duration: '5m', target: 100 },
      { duration: '10m', target: 100 },
      { duration: '2m', target: 0 },
    ],
    gracefulRampDown: '30s',
    exec: EXEC,
    tags: { test_scenario: 'load' },
  },

  // (c) STRESS — push to the breaking point: 0->500 over 10m, hold 5m.
  stress: {
    executor: 'ramping-vus',
    startVUs: 0,
    stages: [
      { duration: '10m', target: 500 },
      { duration: '5m', target: 500 },
      { duration: '1m', target: 0 },
    ],
    gracefulRampDown: '30s',
    exec: EXEC,
    tags: { test_scenario: 'stress' },
  },

  // (d) SPIKE — baseline 50, near-instant jump to 300, recover to 50.
  spike: {
    executor: 'ramping-vus',
    startVUs: 50,
    stages: [
      { duration: '2m', target: 50 },   // baseline
      { duration: '5s', target: 300 },  // near-instant surge
      { duration: '3m', target: 300 },  // sustained spike
      { duration: '5s', target: 50 },   // drop back
      { duration: '2m', target: 50 },   // observe recovery
      { duration: '10s', target: 0 },
    ],
    gracefulRampDown: '10s',
    exec: EXEC,
    tags: { test_scenario: 'spike' },
  },

  // (e) SOAK — 75 VUs held for 120 minutes to surface leaks/drift.
  soak: {
    executor: 'constant-vus',
    vus: 75,
    duration: '120m',
    exec: EXEC,
    tags: { test_scenario: 'soak' },
  },
};

// activeScenario returns { [name]: def } for the selected scenario only.
export function activeScenario(name) {
  const def = scenarioDefs[name];
  if (!def) {
    throw new Error(
      `unknown K6_SCENARIO="${name}"; expected one of: ${Object.keys(scenarioDefs).join(', ')}`,
    );
  }
  return { [name]: def };
}
