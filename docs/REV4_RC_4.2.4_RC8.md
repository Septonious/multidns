# 4.2.4-rc8 field candidate

The RC8 client works with an RC7 server. The wire format, authentication,
automatic pairing and saved profiles stay the same. The bundle contains
the Linux amd64 server and Android arm64-v8a debug APK.

## Two runs on RC7

Both recordings used the same 30 resolvers arranged into 15 pairs. Neither
recorded a network change. These are the end-to-end Speedtest results.

| Network | Down / up (Mbps) | Idle / down / up RTT (ms) | Jitter (ms) |
| --- | --- | --- | --- |
| Wi-Fi | 14.7 / 12.0 | 33 / 35 / 78 | 4 |
| Cellular | 13.3 / 6.52 | 76 / 98 / 125 | 19 |

Upload added 45 ms over idle on Wi-Fi and 49 ms on cellular. Most of the
difference in loaded RTT was already present at idle. A single run on each
network cannot isolate radio scheduling, the network path or resolver load.

The table below uses session counter differences between the first and last
two-second snapshots with at least three simultaneous uploads. These include
other app traffic and use different time boundaries from Speedtest.

| Network | Session seconds | Acknowledged Mbps | TX timeouts / attempts | Read WAITs / queries | Received bytes |
| --- | --- | ---: | ---: | ---: | ---: |
| Wi-Fi | 46.05–56.05 | 12.00 | 483 / 128,436 | 2,929 / 4,035 | 26,871 |
| Cellular | 48.15–64.15 | 6.12 | 1,103 / 107,767 | 6,022 / 7,788 | 84,255 |

Cellular reached 7.32 Mbps in the two seconds ending at 56.15 s. The next
interval fell to 5.79 Mbps as TX timeouts rose from 0.55% to 2.62% across
23 of 30 paths. The cellular offer limit increased from 603 to 628 during
that drop. The 15 Mbps ceiling does not explain the slowdown. At 62.15 s,
115 reads were outstanding. The preceding two seconds used 1,436 read
queries for 10,312 bytes received. Both upload queues eventually drained.

## What changed

* An adaptive stream receiving three consecutive small messages while its
  writes advance limits new read-ahead to two chunks. Previously the lifetime
  count of incoming bytes could eventually open up to 64 reads on a stream
  carrying mostly upload progress. A half-chunk response or a reply without
  new write progress restores the normal window. Existing requests complete
  normally. This targets wasted reads without increasing the load allowed by
  the congestion controllers.
* On **Servers**, tap the sliders beside the version to open **Settings**.
  Set download and upload independently in whole Mbps from 1 to 100. Both
  default to 15. Save applies the limits immediately to this device across
  profiles. Reset fills in 15 for both fields and Save confirms the change.
* The client paces aggregate payload across the entire pool, including
  retries. Download pacing covers both requests and ordered delivery.
  Protocol overhead and control traffic can make interface byte rates higher.
  Raising a ceiling cannot guarantee throughput. A limit change preserves
  outstanding exchanges and caps accumulated credit. The built-in 16 MB
  tests calculate their deadline using the limit in effect at test start.
* With debug capture enabled, each two-second timeline record can include
  eight lightweight points under `transport`. Use `session_ms` and actual
  elapsed time to difference cumulative byte, query, timeout and wait
  counters. The points include active uploads, queued writes, leased reads
  and writes, pending proxy bytes, healthy TX capacity, guard and offer
  limits, both configured rates, pacing waits and `progress_replies_limited`.
  That last counter counts replies while read-ahead is constrained. It
  cannot count exactly how many requests would otherwise have gone out.
  An early export includes the partial interval. The legacy
  `direction_limit_mbps` is present only when both limits agree.

## Local comparison

Isolated loopback, two Go workers, 15 pairs, 16 MiB down across eight streams
then 16 MiB up across four streams. Each uploader reads a 96-byte progress
message every 64 KiB on the same connection. The cellular fixture includes
two shared stalls. Both versions ran the same fixture in alternating order.
These medians are from synthetic trials, with three runs per cellular build
and two per Wi-Fi build. WAITs cover both directions during the upload phase.

| Fixture | Build | Down / up Mbps | First 3 s up Mbps | Upload echo p95 ms | WAITs | Drain ms |
| --- | --- | --- | ---: | ---: | ---: | ---: |
| Cellular | RC7 | 14.12 / 8.32 | 5.06 | 86.95 | 3,191 | 773 |
| Cellular | RC8 transport | 13.81 / 8.58 | 4.72 | 87.44 | 1,090 | 727 |
| Wi-Fi | RC7 | 12.43 / 11.10 | 7.55 | 82.53 | 2,793 | 329 |
| Wi-Fi | RC8 | 12.30 / 11.09 | 7.62 | 78.79 | 733 | 385 |

Reduced polling is the repeatable result. Cellular startup was slightly
slower, the change in sustained throughput was small and Wi-Fi drain time
varied. Two experimental changes to delay-based backoff reduced throughput
in earlier trials and were discarded. Sustained 10 Mbps cellular upload and
sub-100 ms loaded latency remain open field targets.

Run the cellular fixture with the following command.

```sh
MULTIDNS_FIELD_FEEDBACK=1 MULTIDNS_FIELD_BURST=1 MULTIDNS_FIELD_LONG=1 GOMAXPROCS=2 \
  go test -mod=readonly ./core -run '^$' -bench '^BenchmarkRev4Field$/^15x2$' -benchtime=1x -count=3 -timeout=240s -v
```

For the Wi-Fi fixture replace `MULTIDNS_FIELD_BURST=1` with
`MULTIDNS_FIELD_WIFI=1`. For the next device comparison, keep the same pairs
and default limits. Compare an upload-only run with upload immediately
following download. Leave capture on for five seconds after the test to
separate late delivery from a persistent queue.
