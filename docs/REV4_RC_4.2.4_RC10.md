# MultiDNS 4.2.4-rc10 field candidate

Install the ARM64 client first. The RC9 server can stay in place. The
Rev4.2 wire format and credentials are unchanged. The ZIP also includes
the Linux amd64 server for new deployments. The mobile engine passed
bidirectional loopback checks with both packaged servers.

## What the RC9 captures show

The two cellular runs used the same location and setup minutes apart.
Both used 30 resolvers in 15 pairs. Neither recorded a network change.
The upload results differed by just 0.03 Mbps despite the different jitter
readings. There is no evidence here of a change in signal or a handover
explaining the difference.

| External test | Download / upload (Mbps) | Idle / upload latency (ms) | Jitter (ms) |
| --- | ---: | ---: | ---: |
| Wi-Fi | 27.4 / 12.2 | 27 / 65 | 1 |
| Cellular 1 | 18.2 / 7.39 | 93 / 104 | 80 |
| Cellular 2 | 15.9 / 7.42 | 59 / 128 | 31 |

Within each upload interval, take consecutive samples with at least three
active uploads. Group changes in `tx_timeouts` by the sample end time
rounded to the nearest 250 ms, modulo two seconds. The busiest of these
eight bins contained 573 of 1,011 timeouts in cellular run 1 and 1,186 of
1,692 in run 2. Wi-Fi had 140 of 587. Each run has its own busiest bin.
Timeouts count expired attempts. These timings alone cannot distinguish
a local scheduling delay from a shared network queue or remote delays.

## What changes

The client watches for bursts of missed write deadlines on large cellular
pools. Each burst needs five distinct paths and enough misses to account
for at least one sixth of a recent peak of 64 or more outstanding writes.
A second burst between 0.5 and 1.5 seconds after the first can reduce
the amount of new work offered to the scheduler. Isolated two-second
events intentionally leave the window alone. The field question is
whether multiple shorter bursts occur between the timeout spikes.

The temporary window starts at most at 80% of the recent peak. It leaves
room for repairs while preserving existing leases, the peer window and
tighter congestion controls. Fresh acknowledgements under load reopen
the window. The bound expires after two seconds without renewal, half a
second without feedback, or a socket reset. Reads and Wi-Fi keep the
RC9 policy. There is no fixed throughput limit.

See the [upload timeline](DIAGNOSTICS.md#upload-timeline) for the new
diagnostics. The recorder keeps schema 3 and the existing archive layout.

## Local comparison

Medians from two runs per version per cellular scenario and one per
version on synthetic Wi-Fi. Each used Go 1.25.3, two Go processors,
15 pairs, 16 MiB per direction, upload progress replies and payload
checks in an isolated loopback namespace. Latency is echo p95 during
upload. Small differences can fall within run-to-run variation.

| Synthetic scenario | Upload Mbps RC9 → RC10 | First 3 s Mbps RC9 → RC10 | Echo p95 ms RC9 → RC10 | RC10 recovery events per run |
| --- | ---: | ---: | ---: | ---: |
| Finite shared queue after handover | 6.38 → 6.97 | 5.72 → 5.93 | 85.1 → 82.1 | 7, 8 |
| Two isolated stalls | 9.46 → 9.10 | 5.55 → 6.00 | 74.7 → 76.2 | 0, 0 |
| Recurring delay and loss every two seconds | 13.77 → 13.66 | 12.61 → 12.93 | 74.3 → 71.5 | 0, 0 |
| Wi-Fi | 11.82 → 11.99 | 8.12 → 7.71 | 64.4 → 67.8 | 0 |

In the shared queue fixture, combined upload-phase retries fell from
2,416 to 1,667 and timeouts from 3,158 to 2,507. Mean adjacent echo
variation increased from 16.2 to 17.6 ms. The two isolated stalls
showed a lower upload rate with no recovery events. The sample size is
too small to attribute that difference to the change.

To reproduce the shared-queue fixture, run the following command on
isolated loopback. Replace `MULTIDNS_FIELD_HANDOVER=1` with
`MULTIDNS_FIELD_RECURRING=1`, `MULTIDNS_FIELD_BURST=1` or
`MULTIDNS_FIELD_WIFI=1` for the other scenarios.

```sh
GOMAXPROCS=2 MULTIDNS_FIELD_LONG=1 MULTIDNS_FIELD_FEEDBACK=1 \
  MULTIDNS_FIELD_HANDOVER=1 go test -mod=readonly ./core -run '^$' \
  -bench '^BenchmarkRev4Field$/^15x2$' -benchtime=1x -count=2 -timeout=180s -v
```

## Field check

Keep the RC9 server, resolver pool, test endpoint and device location
fixed. Alternate RC9 and RC10 runs with capture enabled before connecting.
Compare sustained upload after the first three seconds, loaded latency,
jitter and time to drain pending bytes. Check whether recovery events
coincide with fewer retries and higher delivered throughput. Zero events
mean the new bound stayed inactive. Retain the Wi-Fi run as a control.
The 10 Mbps cellular upload and sub-100 ms latency goals remain open.
