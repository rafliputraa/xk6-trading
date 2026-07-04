// Custom end-of-test reporting: a self-contained HTML report plus a compact
// console summary. No external jslib imports, so it works air-gapped in CI.

const KEY_METRICS = [
  ['order_place_latency', 'Order placement latency', 'ms', true],
  ['order_place_server_latency', 'Server-side service time', 'ms', true],
  ['order_fill_latency', 'Create → ACCEPTED fill latency', 'ms', true],
  ['replacement_latency', 'Replace latency', 'ms', true],
  ['cancellation_latency', 'Cancel latency', 'ms', true],
  ['market_tick_staleness', 'Market tick staleness', 'ms', true],
  ['cross_region_latency', 'Cross-region latency', 'ms', true],
];

const KEY_RATES = [
  ['grpc_order_accepted', 'Order acceptance rate'],
  ['order_error_rate', 'Error rate'],
  ['cancellation_success_rate', 'Cancellation success'],
  ['replacement_success_rate', 'Replacement success'],
];

function num(v, digits = 2) {
  return v === undefined || v === null || isNaN(v) ? '—' : Number(v).toFixed(digits);
}

function metric(data, name) {
  return (data.metrics && data.metrics[name]) || null;
}

// Collect every threshold result across all metrics into pass/fail rows.
function collectThresholds(data) {
  const rows = [];
  for (const [name, m] of Object.entries(data.metrics || {})) {
    if (!m.thresholds) continue;
    for (const [expr, res] of Object.entries(m.thresholds)) {
      rows.push({ metric: name, expr, ok: res.ok !== false });
    }
  }
  return rows;
}

export function buildText(data, scenario) {
  const lines = [];
  lines.push(`\n══ xk6-trading summary · scenario=${scenario} ══`);
  for (const [name, label] of KEY_RATES) {
    const m = metric(data, name);
    if (m) lines.push(`  ${label.padEnd(28)} ${num((m.values.rate || 0) * 100, 3)} %`);
  }
  for (const [name, label] of KEY_METRICS) {
    const m = metric(data, name);
    if (m && m.values['p(99)'] !== undefined) {
      lines.push(
        `  ${label.padEnd(28)} p95=${num(m.values['p(95)'])}ms  p99=${num(m.values['p(99)'])}ms  max=${num(m.values.max)}ms`,
      );
    }
  }
  const th = collectThresholds(data);
  const failed = th.filter((r) => !r.ok);
  lines.push(`  Thresholds: ${th.length - failed.length}/${th.length} passed`);
  failed.forEach((r) => lines.push(`    ✗ ${r.metric} ${r.expr}`));
  lines.push('');
  return lines.join('\n');
}

export function buildHTML(data, scenario, zone) {
  const th = collectThresholds(data);
  const failed = th.filter((r) => !r.ok);
  const slaOk = failed.length === 0;

  const latencyRows = KEY_METRICS.map(([name, label, unit]) => {
    const m = metric(data, name);
    if (!m) return '';
    const v = m.values;
    return `<tr>
      <td>${label}</td>
      <td>${num(v.min)}</td><td>${num(v.avg)}</td><td>${num(v.med)}</td>
      <td>${num(v['p(90)'])}</td><td>${num(v['p(95)'])}</td>
      <td class="hi">${num(v['p(99)'])}</td><td>${num(v.max)}</td>
    </tr>`;
  }).join('');

  const rateRows = KEY_RATES.map(([name, label]) => {
    const m = metric(data, name);
    if (!m) return '';
    return `<tr><td>${label}</td><td>${num((m.values.rate || 0) * 100, 3)} %</td>
      <td>${m.values.passes ?? '—'}</td><td>${m.values.fails ?? '—'}</td></tr>`;
  }).join('');

  const thresholdRows = th
    .map(
      (r) =>
        `<tr class="${r.ok ? 'pass' : 'fail'}"><td>${r.metric}</td><td><code>${r.expr}</code></td><td>${
          r.ok ? '✓ PASS' : '✗ FAIL'
        }</td></tr>`,
    )
    .join('');

  const placed = metric(data, 'orders_placed');
  const totalOrders = placed ? placed.values.count : 0;
  const durationS = (data.state && data.state.testRunDurationMs / 1000) || 0;
  const throughput = durationS > 0 ? totalOrders / durationS : 0;

  return `<!doctype html>
<html lang="en"><head><meta charset="utf-8"/>
<title>xk6-trading report · ${scenario}</title>
<style>
  :root{--bg:#0e1117;--card:#161b22;--fg:#e6edf3;--mut:#8b949e;--ok:#2ea043;--bad:#f85149;--acc:#58a6ff}
  *{box-sizing:border-box} body{margin:0;background:var(--bg);color:var(--fg);
    font:14px/1.5 -apple-system,Segoe UI,Roboto,Helvetica,Arial,sans-serif;padding:32px}
  h1{font-size:22px;margin:0 0 4px} .sub{color:var(--mut);margin-bottom:24px}
  .grid{display:grid;grid-template-columns:repeat(4,1fr);gap:16px;margin-bottom:24px}
  .kpi{background:var(--card);border:1px solid #21262d;border-radius:10px;padding:16px}
  .kpi .v{font-size:24px;font-weight:600} .kpi .l{color:var(--mut);font-size:12px;text-transform:uppercase;letter-spacing:.04em}
  .banner{padding:14px 18px;border-radius:10px;margin-bottom:24px;font-weight:600}
  .banner.ok{background:rgba(46,160,67,.15);border:1px solid var(--ok);color:#7ee787}
  .banner.bad{background:rgba(248,81,73,.12);border:1px solid var(--bad);color:#ffa198}
  table{width:100%;border-collapse:collapse;background:var(--card);border-radius:10px;overflow:hidden;margin-bottom:24px}
  th,td{padding:9px 12px;text-align:left;border-bottom:1px solid #21262d} th{color:var(--mut);font-weight:600;font-size:12px;text-transform:uppercase}
  td.hi{color:var(--acc);font-weight:600} tr.fail td{background:rgba(248,81,73,.08)} tr.pass td{background:rgba(46,160,67,.05)}
  code{color:#79c0ff} h2{font-size:15px;color:var(--mut);text-transform:uppercase;letter-spacing:.05em;margin:8px 0 10px}
  .foot{color:var(--mut);font-size:12px;margin-top:16px}
</style></head><body>
  <h1>Trading API Load Test — ${scenario.toUpperCase()}</h1>
  <div class="sub">zone: ${zone} · generated ${new Date().toISOString()}</div>

  <div class="banner ${slaOk ? 'ok' : 'bad'}">
    ${slaOk ? 'ALL SLA THRESHOLDS PASSED' : `${failed.length} SLA THRESHOLD${failed.length > 1 ? 'S' : ''} VIOLATED`}
  </div>

  <div class="grid">
    <div class="kpi"><div class="l">Orders placed</div><div class="v">${totalOrders.toLocaleString()}</div></div>
    <div class="kpi"><div class="l">Throughput</div><div class="v">${num(throughput, 1)}/s</div></div>
    <div class="kpi"><div class="l">Acceptance</div><div class="v">${num((metric(data,'grpc_order_accepted')?.values.rate || 0) * 100, 2)}%</div></div>
    <div class="kpi"><div class="l">Place p99</div><div class="v">${num(metric(data,'order_place_latency')?.values['p(99)'])}ms</div></div>
  </div>

  <h2>Latency percentiles (ms)</h2>
  <table><thead><tr><th>Metric</th><th>min</th><th>avg</th><th>med</th><th>p90</th><th>p95</th><th>p99</th><th>max</th></tr></thead>
  <tbody>${latencyRows}</tbody></table>

  <h2>Business rates</h2>
  <table><thead><tr><th>Metric</th><th>value</th><th>passes</th><th>fails</th></tr></thead>
  <tbody>${rateRows}</tbody></table>

  <h2>SLA thresholds</h2>
  <table><thead><tr><th>Metric</th><th>Assertion</th><th>Result</th></tr></thead>
  <tbody>${thresholdRows}</tbody></table>

  <div class="foot">xk6-trading · custom k6 extension · metrics streamed live to InfluxDB → Grafana</div>
</body></html>`;
}
