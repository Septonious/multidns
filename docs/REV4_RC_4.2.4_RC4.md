# MultiDNS 4.2.4-rc4 · Cellular upload field candidate

This is a client update. Keep the 4.2.3 server and existing profile. The wire
format, authentication, separate 15 Mbps payload ceilings and the four-worker
16 MB HTTPS measurement are unchanged. Physical qualification is pending.

## What the two RC3 captures show

Both cellular sessions used 38 single paths. They differed in test service,
concurrency and time since connect. The screenshot and the in-app result use
different clocks and latency measurements.

| RC3 observation | External test | In-app upload |
| --- | ---: | ---: |
| Reported upload | 6.22 Mbps | 3.42 Mbps |
| Sampled upload interval, session seconds | 47.3–94.3 | 4.1–44.1 |
| Paths without an authenticated RTT reference at first sample | 0 | 16 |
| Write timeouts / attempts | 5,790 / 294,300 | 3,281 / 142,304 |
| Late primary writes | 43,549 | 25,808 |
| Cumulative stream time waiting for ordering | 41.36 s | 17.21 s |

The external capture ends with three active uploads. Its counter deltas
average 5.66 Mbps over the sampled interval. The in-app result counts all
16,000,000 verified bytes over 37.38 seconds, including the final response.
Its sampled interval includes some idle time. Stream waits can overlap.

The external upload had one shared budget reduction to 1,024 credits and
sampled bulk occupancy below 800. The integrated test started transferring
at session second 4.87. At second 10, 11 paths still lacked a reference.
They had carried about 42% of write attempts. The budget fell from 2,048
to 315 and recovered to 428. Near completion it fell to 214. From second
34 to 42 throughput averaged 1.51 Mbps with 555 timeouts in 13,083 attempts.
Fewer active requests and late arrivals both matter. These observations
cannot establish resolver rate limiting or isolate a single cause.

## Changes to verify

- Cellular maintenance takes a missing authenticated reference even on a
  busy path. After a successful measurement, active paths can skip normal
  maintenance again. A failed busy-path calibration has a ten-second retry
  interval. Handover and transport switches reset that interval.
- On large adaptive cellular pools, the shared upload controller leaves
  at least 800 ms between reductions. The per-path controllers can still
  respond immediately. A recovery keeps the ordinary 300 ms protection.
  If active writes have fallen below half the interval peak, that interval
  cannot shrink or grow the next budget. Low-delay windows with sustained
  demand can recover up to a fifth of the limit, at most 64 credits per step.
  A high calibration sample can raise the delay reference by at most one
  latency target above the observed write minimum.
- Diagnostics include write RTT, variation and minimum, the number of
  draining windows, and actual occupancy at the last reduction. With debug
  capture enabled, speed_tests[].completion_ms records elapsed milliseconds
  at each completed request in completion order. These times share the
  transfer clock. The last entry includes the final successful response.

## Repeatable local check

The opt-in test uses 38 local simulated paths and a loopback HTTPS service.
It runs upload, download and upload on one session, starting immediately
after the initial probe. Each leg verifies 16 MB. Shared delay adds 65 ms
on every path for 850 ms every five seconds and drops about one in twelve
large requests during that interval. Both modes also have path-specific
impairments. This is a stress case, not a reconstruction of a carrier.

```sh
for shared in 0 1; do
  GOMAXPROCS=2 MULTIDNS_CELLULAR_SEQUENCE=1 MULTIDNS_SHARED_DELAY=$shared \
    go test -mod=readonly ./core -run '^TestRev4CellularSequence$' -count=1 -timeout=205s -v
done
```

## Next phone check

Keep the same cellular connection and profile. Enable debug capture before
connecting. Start Upload immediately, then Download and Upload without
reconnecting. Export the diagnostics after the last result. This uses
48 MB of application data plus tunnel overhead. If possible, repeat once
after waiting 15 seconds from connection to the first upload. Record any
network switch or test cancellation.

Compare the two uploads, especially the last four request completions,
time spent waiting for ordering, lost probes, loaded p95 and jitter.
Check the entire result against 5 Mbps minimum and 10 Mbps desired in
each direction, with loaded p95 below 100 ms. Keep a separate external
test for comparison. Phone measurements decide release readiness.
