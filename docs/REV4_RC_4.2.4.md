# MultiDNS 4.2.4-rc1 field candidate

Install the client only. Keep the 4.2.3 server, credentials, domain and
resolver list unchanged. This branch starts at the December 12 checkpoint
`75b2fed`, whose transport is the 4.2.3 release at `8125e9e`. It keeps
the Rev4.2 wire format and the negotiated upload reorder window.

## What the cellular trace shows

The 4.2.3 capture contains 49 timeline samples over a 99.66 s session with
38 single-resolver groups, adaptive dispatch and no network changes.
Speedtest reported 10.9 Mbps down, 5.95 Mbps up, 84 ms idle, 108 ms loaded
in both directions and 48 ms jitter. The intervals below come from changes
in counters between samples. These approximate phase boundaries differ
from Speedtest's own measurement windows.

| Session interval | Useful payload | Directional attempts | Directional timeouts | All retries | DNS errors | Invalid replies | Down transitions |
|---|---:|---:|---:|---:|---:|---:|---:|
| Download 28.17–44.17 s | 18,519,155 B | 30,788 | 58 | 34 | 0 | 0 | 2 |
| Upload 46.17–80.17 s | 24,377,441 B | 213,645 | 1,866 | 1,905 | 956 | 291 | 82 |

Repeated transitions can come from the same resolver. Two paths account for
689 DNS errors. Two others account for all 291 invalid replies. The upload
interval also includes 13,308 data hedges and 12,592 read attempts for
136,800 downloaded bytes. A hedge is an extra attempt and can finish before
the original request times out. These counters overlap.

During 54.17–76.17 s the client delivered 17,783,431 upload bytes, or
6.47 Mbps, on 155,752 write attempts. At 123 bytes per full write, 10 Mbps
requires at least 10,163 useful writes/s. The observed 7,080 attempts/s
include duplicates and short writes. Sampled write occupancy was 277–592
with aggregate transmit capacity of 429–825 and a 2,048-slot global budget.
No admission backlog appeared at those sample instants. Across the wider
upload interval there were 733 transmit cuts from loss and 17 from delay.
This supports testing recovery and scheduling. It cannot establish the
provider's capacity, rule out brief local stalls or prove that download
triggered a rate limit.

[The December 12 comparison](field/2026-12-12.md) measured 9.77/6.13 Mbps
for 19 pairs and 9.92/5.80 for 38 singles. Adaptive data requests and their
backups use the same pool of eligible endpoints in both configurations.
Grouping can change iteration order and tie breaks. It creates no extra
capacity. A single comparison cannot isolate its effect on latency.

## Changes and limits

- Bulk reads and writes have separate scheduling credits, free-slot estimates,
  recent timing and delivery feedback. The scheduler accounts for local
  pacing delay. Control traffic, ordered heads and backups favor reliable,
  low-variance paths. A late primary affects scheduling even if a backup
  wins. This signal expires after five idle seconds and resets on handover.
- On cellular, a path with prompt acknowledgements and sparse losses takes a
  smaller cut for isolated loss and can recover more quickly. Repeated losses,
  queue growth and path limits retain backoff. Wi-Fi keeps its cut and growth
  rules. Upload volume alone cannot expand speculative reads.
- A delayed write near the ordered head can use the existing pool of eight
  urgent backup slots. Every attempt consumes directional capacity. The
  sender keeps the original reorder bound.
- The Rev4 client shares a **15 Mbps payload budget in each direction** across
  all streams and groups. This is 1,875,000 bytes/s each with at most 3 ms of
  saved credit. Retries and alternate requests consume the same budgets.
  Authenticated short reads return unused credit. A second download pacer
  smooths ordered delivery after delayed replies arrive together. It waits
  without dropping data or holding a resolver slot. DNS and network overhead
  are outside this ceiling. Short sampling windows may include a burst.
- With diagnostics enabled, compare timeline deltas for `tx_waits`, `rx_waits`,
  `tx_reorder_waits`, `tx_reorder_wait_ms`, `delivery_pacing_waits` and each
  path's `tx_late_primaries` and `rx_late_primaries`. Reorder time sums blocked
  intervals across SOCKS upload streams and may exceed wall time. A late
  primary may still succeed. The archive retains schema 2.

## Local comparison

Each run uses one authenticated SOCKS client, 38 loopback DNS endpoints,
synthetic delay, drops and DNS errors. Eight download streams transfer
16 MiB in total, then four upload streams transfer 16 MiB. A separate echo
stream measures latency under load. The table gives whole-phase useful
rates, the 95th percentile of echo RTT and the mean absolute difference
between consecutive echo RTTs. Speedtest uses its own jitter metric.

| Client | Groups | Mbps down / up | Echo p95 ms down / up | Echo variation ms down / up |
|---|---|---:|---:|---:|
| 4.2.3 | 38 singles | 12.84 / 10.67 | 135.5 / 120.8 | 34.4 / 28.7 |
| 4.2.4-rc1 | 38 singles | 12.85 / 11.72 | 73.0 / 72.1 | 19.4 / 9.2 |
| 4.2.4-rc1 | 38 singles | 13.20 / 11.92 | 70.1 / 85.3 | 15.7 / 14.4 |
| 4.2.3 | 19 pairs | 12.92 / 10.60 | 178.1 / 83.6 | 40.3 / 22.4 |
| 4.2.4-rc1 | 19 pairs | 12.89 / 11.04 | 68.4 / 92.4 | 16.5 / 15.5 |
| 4.2.4-rc1 | 19 pairs | 13.11 / 11.55 | 72.4 / 89.4 | 13.5 / 16.4 |

All four candidate runs verified every byte. Complete one-second intervals
after the first second ranged from 10.16 to 14.97 Mbps down and 10.29 to
14.06 Mbps up. The paired upload p95 was higher than in the single paired
baseline run. The local baseline already exceeded 10 Mbps upload. Neither
these samples nor the loopback model certify cellular performance or
simultaneous full-duplex throughput.

Reproduce on Linux with Go 1.25.3 and two logical processors. For the control,
copy only `core/field_bench_test.go` to a separate checkout of the checkpoint.

```sh
GOMAXPROCS=2 MULTIDNS_FIELD_LONG=1 go test -mod=readonly ./core \
  -run '^$' -bench '^BenchmarkRev4Field$' -benchtime=1x -count=2 -timeout=210s -v
```

## Next field check

Use the same phone, Speedtest server, location and authorized resolver pool.
Start with 38 singles on cellular. Alternate the two layouts and repeat at
least three times each. Keep diagnostics enabled for comparable runs.
Include one upload-first transfer and one immediate repeat after download
to separate upload limitations from recovery time. Record idle and loaded
RTT, jitter, both rates and any sustained loss of availability. Capture
about 15 seconds of recovery before exporting each diagnostic archive.
Keep archives private because they contain endpoint and profile metadata.

Check for sustained 10 Mbps in each direction across repeated runs, loaded
RTT below 100 ms where the idle path permits it, lower jitter than the matched
control and recovery without manual reconnection. Repeat on Wi-Fi to check
for regressions. Confirm these results on the device before promotion.
