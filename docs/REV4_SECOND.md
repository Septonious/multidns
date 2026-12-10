# Rev4-second experiments

This branch is based on RC11 `b0afcfb`. It keeps the Rev4 authenticated
DNS wire format and runs experiments separately from `transport-rev4`.

## What the branches show

- `transport-v3` is the separate direct UDP carrier. It cannot answer how
  recursive resolver pools scale.
- `transport-v3-dns` and the RC2–RC9 qualification branches document
  congestion and multiplexing experiments. RC8 reduced local write queue
  occupancy without substantially improving upload in the same workload.
  The RC9 authenticated historical engine reached 2.90 Mbps upload alone
  and 1.55 Mbps alongside downloads on 50 isolated simulated paths.
- `transport-rev4` runs the historical stream engine behind authenticated
  sessions. RC11 preserves the 101/768-byte upload/download payload at
  `t.atmosl.ink` and adds shared RX congestion feedback. Its ITOM branch
  exports the same source with offline dependencies.
- At 101 bytes per successful write, 10 Mbps upload takes about 12,400
  successful writes per second before any read polls, retransmissions, or
  controls. More endpoints alone cannot overcome a shared link or that
  request volume.

## Local full-duplex fixture

`BenchmarkRev4Duplex` drives eight live SOCKS connections in both directions
through the authenticated client, local UDP frontends, and one shared server.
It counts useful bytes at the destinations and samples an independent
application echo under load. It checks every received byte for stream mixing
or corruption. This measures a synthetic two-CPU fixture with injected delay,
rather than Internet recursive DNS or a physical Android device.

```sh
GOMAXPROCS=2 go test ./core -run '^$' -bench '^BenchmarkRev4Duplex' -benchtime=1x
```

The default measurement is 10 seconds after a 3-second warmup. Set
`MULTIDNS_DUPLEX_SECONDS`, `MULTIDNS_DUPLEX_DELAY_MS`, and optionally
`MULTIDNS_DUPLEX_DROP_EVERY` to change the fixture.

| 48-path source | Down Mbps | Up Mbps | Echo p95 ms |
| --- | ---: | ---: | ---: |
| RC11 baseline | 17.12 | 2.46 | 56.21 |
| One admission timer and one credit release | 20.84 | 2.95 | 46.16 |
| Direct pool selection and fewer allocations | 26.12 | 3.82 | 38.63 |
| Read limit during active uploads, two runs | 10.88–10.92 | 7.54–7.66 | 36.17–36.77 |

Delay is 15–19 ms per resolver exchange, with no deliberately injected loss
in these runs. Peak and minimum one-second rates still vary. A measurement-end
deadline counted as an echo failure in the first timer experiment; the
measurement harness now gives the last in-flight echo its normal deadline.
These are preliminary comparisons from before the duplex scheduler changes.

## Duplex scheduler checkpoint

The admission queue now caches each flow's outstanding credit count and
keeps one shared lease ledger. Bulk reads and writes distribute across the
whole active pool using directional RTT and available directional credits.
The read allowance grows with the lightly loaded path RTT when there is
upload demand, within the existing shared receive guard. DNS requests keep
their existing authenticated wire format. The server wakes readers by
sequence and advances a cumulative read-acknowledgment watermark.

| 48 paths, 30-second simultaneous transfer | Down Mbps | Up Mbps | Worst 1s down/up | Echo p95/p99/max ms |
| --- | ---: | ---: | ---: | ---: |
| Cached flow credits and query packing | 10.88 | 11.01 | 10.08 / 9.38 | 44.65 / 52.41 / 64.80 |
| Sequence-specific read wakeups | 11.26 | 11.47 | 10.34 / 9.96 | 39.93 / 51.28 / 71.08 |
| Directional pool selection and RTT-based allowance | 11.55 | 12.33 | 10.60 / 10.40 | 44.77 / 56.44 / 71.64 |

The last run sustained both targets across all one-second intervals, used all
48 paths (busiest path 2.37% of received DNS queries), and had zero echo
failures, retries, or timeouts. Its median echo RTT was 26.31 ms.
Payload verification now checks deterministic byte streams across read
boundaries. Group size is configurable with `MULTIDNS_DUPLEX_GROUP_SIZE`.

## Budget scaling and comparison with Claude's branch

Claude's `transport-rev4-0.4.0` increased the shared credit ceilings
(`d85aef7`) and moved to a new MAC-only envelope (`51c0eaa`).
`rev4-second` retains RC11 AES-GCM wire compatibility. Its upload ceiling
can grow from 512 to 1,024 credits for larger pools. The operating limits
use the estimated bandwidth-delay product and independent congestion
feedback for each direction. Failed paths stop receiving data assignments
until an authenticated probe recovers them. A small reserved hedge budget
lets an ordered head use another path before a full retransmission timeout.

In the 15–19 ms fixture, 8 and 24 uncapped paths had nearly identical
13 Mbps upload. With each path limited to 16 concurrent exchanges, the
upload averages at 8, 24 and 48 paths were 3.31, 10.94 and 12.13 Mbps.
Path count helped while per-path capacity was scarce. It provided no
guarantee of additional throughput at a shared bottleneck.

### Loaded application RTT and bidirectional goodput

These runs used 48 paths, eight simultaneous bidirectional SOCKS streams,
and one authenticated session. Minimum rates are computed over consecutive
one-second intervals. The echo samples RTT on a separate SOCKS stream while
both directions are saturated. All active path groups were used.

| Fixture | Seconds | Average down/up Mbps | Worst 1s down/up Mbps | Median/p95/p99/max RTT ms |
| --- | ---: | ---: | ---: | ---: |
| 15–19 ms, paired groups | 60 | 11.46 / 13.00 | 10.56 / 10.57 | 21.35 / 34.05 / 47.22 / 106.9 |
| 15–19 ms, qualification repeat | 60 | 11.59 / 13.49 | 10.01 / 10.46 | 21.10 / 31.56 / 44.42 / 72.85 |
| 30–34 ms, singleton groups | 30 | 12.15 / 10.20 | 11.31 / 8.23 | 41.19 / 60.92 / 79.94 / 107.2 |
| 15–19 ms, one path outage and periodic loss | 30 | 11.01 / 12.44 | 9.18 / 10.06 | 22.05 / 38.84 / 56.48 / 91.05 |
| 15–19 ms, loss and outage repeat | 30 | 11.39 / 13.41 | 10.58 / 11.96 | 20.70 / 30.26 / 42.86 / 71.09 |

No echo failed in any of these runs. The clean runs registered zero retries
and timeouts. The loss fixture dropped every 1,000th query on each path and
withdrew one path for 10 seconds. The path recovered in both runs. In the
repeat, it received 2,124 queries after 64 queries were dropped during its
outage. The slower test and first outage run dipped below 10 Mbps in some
intervals. The maximum RTT exceeded 100 ms in the first clean run and the
slower fixture.

To enforce the local qualification gate, require every sampled second to
deliver 10 Mbps in each direction and loaded echo p99 below 100 ms.

```sh
GOMAXPROCS=2 MULTIDNS_DUPLEX_SECONDS=60 MULTIDNS_DUPLEX_QUALIFY=1 \
  go test ./core -run '^$' -bench '^BenchmarkRev4Duplex/paths-48$' -benchtime=1x
```

Set `MULTIDNS_DUPLEX_PATH_WORKERS` to cap each path, or
`MULTIDNS_DUPLEX_OUTAGE=1` to take one path offline for the middle third of
the run and verify that it recovers. These are isolated loopback results.
Sustained throughput and loaded latency on the deployed server and Android
resolver pool remain unmeasured.

`go test -race -p=1 -count=1 -timeout=300s ./...` and `go vet ./...` passed
with Go 1.25.3. Tests and benchmarks ran on the two-CPU workspace.
