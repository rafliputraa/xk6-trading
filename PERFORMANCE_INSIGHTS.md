# Performance Insights

A guide to interpreting what this suite measures — written for whoever reads the
Grafana dashboard or the HTML report and has to decide whether the system is
healthy. The numbers only matter if you know what they mean.

## What P99 latency actually means

A p99 of 100ms means 99% of order placements completed in 100ms or less, and 1%
took longer. It says nothing about that slowest 1% — which, at 10,000 orders per
second, is *100 orders every second* that breached the target. In trading, the
tail is often where the money is: the slow orders tend to cluster during exactly
the volatile moments when fast execution matters most (GC pauses, lock contention,
connection-pool exhaustion all correlate with load spikes).

That is why this suite tracks p95, p99 **and** p99.9, not just an average. Averages
hide tail latency almost completely — a system with a 5ms mean can still have a
500ms p99. Watch the *gap* between percentiles: a healthy system has p99 close to
p95; a system under stress shows p99 and p99.9 fanning out well above p95, which
is the visual signature of queueing and contention setting in.

## Why acceptance rate is measured separately from errors

`order_error_rate` and `grpc_order_accepted` answer different questions.

`order_error_rate` is a **transport/technical** health signal: did the request
fail, time out, or get rejected outright? It should sit below 0.1% on a healthy
venue.

`grpc_order_accepted` is a **business** SLA: of the orders that were successfully
transmitted, what fraction reached ACCEPTED (i.e. passed risk checks and rested
on the book)? An order can be transmitted flawlessly — zero technical error — and
still be *rejected* by the risk engine for insufficient margin or a price band
breach. A trading platform that returns a clean, fast "no" is technically healthy
but may be commercially failing its users. Splitting the two lets you see, for
example, "latency and error rate are perfect, but acceptance dropped to 96% —
the risk engine is rejecting more orders." That is a completely different incident
from "the order gateway is timing out," and it needs a different owner.

## Interpreting memory growth in the soak test

`memory_heap_delta` samples the Go heap growth between observations. Over a
120-minute soak you are looking for a **trend**, not individual values. Sawtooth
noise around zero is normal and healthy — the heap grows between garbage
collections and shrinks after them. What signals a leak is a delta that stays
persistently positive: the heap floor ratcheting upward run-over-run, never
returning to its earlier baseline even after GC.

Two failure shapes to recognise. A **memory leak** shows steadily rising heap and,
eventually, rising GC frequency and GC pause time — which then shows up as
*latency drift*, because stop-the-world pauses lengthen the tail. **Connection or
goroutine exhaustion** shows up differently: heap may look fine while
`connection_pool_utilization` climbs toward 1.0 and error rate starts to tick up
as new work can't get a slot. The soak scenario is the only one long enough to
surface either — a load test that passes at minute 5 and fails at minute 90 is a
system you do not want in production without knowing why.

## Reading the stress test's breaking point

The stress scenario ramps to 500 VUs with `abortOnFail` thresholds on p99 latency
and error rate. When it aborts, the abort timestamp is the answer: line it up
against the "Active VUs" panel to read off the concurrency (and therefore the
approximate orders/second) at which the system crossed its knee. Below the knee,
latency is roughly flat as load rises — the system has headroom. At the knee,
latency turns sharply upward for small increases in load — this is the onset of
queueing. Past it, throughput plateaus or falls while latency explodes. The
useful capacity number is *just below* the knee, not the peak throughput you
briefly saw before everything degraded.

## Recovery behaviour in the spike test

The spike scenario jumps from 50 to 300 VUs near-instantly, holds, then drops
back. The metric to watch is **recovery time**: after the surge ends, how long
until p99 latency and error rate return to their pre-spike baseline? A system with
healthy backpressure and circuit breakers recovers within seconds — the spike is
a bounded bump. A system without them exhibits a long tail after the surge (queues
that built up during the spike keep draining), or worse, never fully recovers
because retry storms and timeout cascades feed on themselves. The gap between "load
removed" and "latency normal" is your real resilience number.

## Real-world findings worth keeping in mind

A few patterns that recur when load-testing trading infrastructure, offered as
orientation rather than universal truth:

**Connection pool sizing dominates tail latency.** The single most common cause of
a bad p99 that isn't a code bug is an undersized connection pool: once every
connection is busy, new orders queue at the client before they ever hit the wire,
and that wait lands entirely in the tail. `connection_pool_utilization`
approaching 1.0 while latency climbs is the tell. The fix is usually more
connections or more multiplexing headroom, not faster code.

**GC pauses and latency SLAs are in tension.** In Go services, tail latency and
heap pressure are linked: the more you allocate per request, the more often the
collector runs, and each pause lands in someone's p99. This is why the extension
pushes hot-path work (protobuf, ID generation) into tight, allocation-conscious
code and why the soak test watches heap delta — a latency regression and a memory
regression are frequently the same regression.

**Test the load generator before trusting it.** If the machine generating load is
itself saturated, you measure the generator, not the system. Run the smoke
profile first, watch that the generator host has CPU headroom, and prefer the
arrival-rate executors when you need a precise, generator-independent request rate.
The `order_place_server_latency` metric (server ack − recv, independent of network
RTT) is your cross-check: if client-observed latency is high but server-side
latency is flat, the bottleneck is the network or the generator, not the venue.

---

*These metrics describe system behaviour under synthetic load against a mock
backend by default. Absolute numbers are only meaningful once the suite is
pointed at a real platform; the shapes and relationships described above transfer.*
