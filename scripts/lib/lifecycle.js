// The order lifecycle executed by every VU iteration:
//   generate → place → (30%) replace → (50%) cancel → drain async fills.
//
// All latency/rate/acceptance metrics are emitted inside the Go extension; here
// we only orchestrate the flow and assert business-level checks.

import { check } from 'k6';
import { behaviour } from './config.js';

export function runLifecycle(client, iteration) {
  // 0. Open the async order-update feed once per VU (idempotent). This is what
  //    lets drainOrderUpdates() measure true create→fill latency.
  if (iteration === 0) {
    client.startOrderUpdateStream();
  }

  // 1. Generate a realistic order (symbol/side/type/qty/price all in Go).
  const spec = client.generateOrder();

  // 2. Place it. Business rejects come back as { ok:false } — that's data, not
  //    a script error, so we record a check rather than throwing.
  const placed = client.placeOrder(spec);
  check(placed, {
    'place: responded': (r) => r !== null && r !== undefined,
    'place: accepted': (r) => r.ok === true,
    'place: has order id': (r) => r.ok !== true || (r.orderId && r.orderId.length > 0),
  });

  if (!placed.ok || !placed.orderId) {
    // Rejected/failed order: still drain the feed so nothing backs up, then end.
    client.drainOrderUpdates(behaviour.drainBudgetMs);
    return;
  }

  const orderId = placed.orderId;

  // 3. Modify price on ~30% of placed orders (only limit orders carry a price).
  if (spec.type === 'LIMIT' && Math.random() < behaviour.modifyProbability) {
    const newPrice = nudgePrice(spec.price, spec.side);
    const replaced = client.replaceOrder(orderId, newPrice, '');
    check(replaced, { 'replace: succeeded': (r) => r.ok === true });
  }

  // 4. Cancel ~50% of placed orders.
  if (Math.random() < behaviour.cancelProbability) {
    const canceled = client.cancelOrder(orderId);
    check(canceled, { 'cancel: succeeded': (r) => r.ok === true });
  }

  // 5. Drain the async order-update stream to capture create→fill latency.
  client.drainOrderUpdates(behaviour.drainBudgetMs);

  // 6. Periodically sample Go runtime memory (soak leak detection).
  if (behaviour.runtimeSampleEvery > 0 && iteration % behaviour.runtimeSampleEvery === 0) {
    client.recordRuntimeStats();
  }
}

// nudgePrice shifts a limit price by one notch in the passive direction to
// model a realistic price-improvement amend. Falls back to the original string
// if parsing fails.
function nudgePrice(price, side) {
  const p = parseFloat(price);
  if (!isFinite(p) || p <= 0) return price;
  const delta = p * 0.0005; // 5 bps
  const next = side === 'BUY' ? p - delta : p + delta;
  return next.toFixed(price.includes('.') ? price.split('.')[1].length : 0);
}
