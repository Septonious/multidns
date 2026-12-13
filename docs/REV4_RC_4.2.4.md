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
- On large cellular pools with recent low-delay write acknowledgements,
  the client limits the amount of unique upload work it offers to roughly
  100 kB across active streams. This corresponds to 80 ms at 10 Mbps. The
  estimate expires after one second without a qualifying acknowledgement.
  Bulk writes favor paths likely to complete within that time. The client
  keeps slower paths eligible and reserves room for interactive requests.
- A delayed write can use a backup to keep the ordered upload moving.
  The normal limit is eight concurrent urgent backups. On those large
  cellular pools it scales with the number of active writes, up to 48.
  Every attempt consumes directional capacity. The original reorder bound,
  per-path limits and aggregate budget still apply.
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
eight download streams followed by four upload streams, and a separate
echo stream throughout. This test transfers 32 MiB in each direction and
checks every byte. Anonymous delay, variation and error frequencies reflect
the 4.2.3 cellular trace. The model generates independent events. It cannot
reproduce correlated loss, shared carrier queues or the phone's CPU load.

The table reports whole-phase useful throughput, the 95th percentile of
echo RTT under load and the mean absolute change between consecutive echo
RTTs. Speedtest uses its own jitter metric. One run per layout and version
is insufficient to rank the layouts.

| Client | Groups | Mbps down / up | Echo p95 ms down / up | Echo variation ms down / up |
|---|---|---:|---:|---:|
| 4.2.3 | 38 singles | 14.50 / 6.99 | 82.3 / 90.8 | 16.7 / 18.5 |
| 4.2.4-rc1 | 38 singles | 14.48 / 10.83 | 59.3 / 99.7 | 11.2 / 20.8 |
| 4.2.3 | 19 pairs | 14.60 / 7.08 | 87.8 / 92.0 | 18.2 / 18.3 |
| 4.2.4-rc1 | 19 pairs | 14.25 / 10.68 | 63.0 / 91.0 | 10.4 / 15.8 |

Upload retries fell from 1,432 to 222 for singles and from 1,523 to 258 for
pairs. The candidate sent more backup requests, with roughly 285,000
queries overall per upload versus 283,000 for the control. For singles,
upload echo p95 and variation both rose. The paired run improved both
slightly. Check this tradeoff on the device.

After excluding the first second and the last partial second, the candidate
reached 10 Mbps in 41 of 47 full upload seconds and all 34 full download
seconds. Five upload misses occurred during ramp-up and one at the end.
The highest one-second download reading was 15.04 Mbps, consistent with the
3 ms credit allowance and 4 KiB sampling. This is a field candidate.
Sustained performance on cellular and simultaneous full-duplex rates remain
unverified.

A second fixture with generic delays and loss moved 16 MiB per direction.
The candidate measured 12.84/12.37 Mbps for singles and 12.71/12.84 for
pairs. The corresponding 4.2.3 runs measured 12.84/10.67 and 12.92/10.60.
In that fixture, upload echo variation with pairs rose from 22.4 to 28.1 ms.
Check jitter in both layouts during field testing.

Reproduce the 32 MiB comparison on Linux with Go 1.25.3. For the control,
copy only `core/field_bench_test.go` to a separate checkout of `75b2fed`.
For the 16 MiB generic fixture use `MULTIDNS_FIELD_LONG=1` and omit
`MULTIDNS_FIELD_CELLULAR`.

```sh
GOMAXPROCS=2 MULTIDNS_FIELD_LONG=2 MULTIDNS_FIELD_CELLULAR=1 \
  go test -mod=readonly ./core -run '^$' -bench '^BenchmarkRev4Field$' \
  -benchtime=1x -count=1 -timeout=210s -v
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
