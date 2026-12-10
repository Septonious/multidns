# MultiDNS 4.2.2-rc7

RC7 is based on `73831d8` from `transport-rev4-0.4.0` and uses the
same Rev4.2 wire as RC5 and RC6. An RC7 client can use the RC6 server.
The pacing scope is one client session, shared across its streams and
resolver groups. The server and direct routes retain their existing behavior.

## Field evidence from RC6

All four captures used 30 resolvers and 123-byte upload chunks. The timeline
samples are about two seconds apart. Peak rates here use deltas of delivered
bytes from those samples. The speed test supplies the latency in the last
column in idle/download/upload order.

| Capture | Peak download / upload Mbps | RX timeouts during download | TX timeouts during upload | TX credits per resolver, median before / after download | Speed test RTT ms |
| --- | ---: | ---: | ---: | ---: | ---: |
| Wi-Fi stall 1 | 27.32 / 9.75 | 93 | 1,420 | 10 / 64 | 42 / 60 / 52 |
| Wi-Fi stall 2 | 26.43 / 8.71 | 47 | 514 | 9 / 63.5 | 37 / 77 / 58 |
| Cellular good run | 19.25 / 8.46 | 45 | 788 | 9 / 60.5 | 66 / 125 / 107 |
| Cellular high RTT | 17.75 / 7.48 | 84 | 1,375 | 9.5 / 54.5 | 102 / 128 / 152 |

Download and upload intervals in this table require stronger-direction
goodput above 1 Mbps and opposite-direction goodput below 0.3 Mbps. This
excludes transitions with little traffic. Counter totals span each
direction's first through last matching interval. The Wi-Fi stall 1 trace
recorded 1,003 TX timeouts across 29 resolvers in one interval. No capture
recorded a network change.

These traces establish loss clustered during upload and inflated upload
admission capacity after download. The Wi-Fi download intervals had 47–93 RX
timeouts over 58,020–61,360 read queries. They cannot distinguish resolver
rate limiting from saturation of a shared access link. RC6 allowed successful
reads to grow the write window, which made it possible to start a bulk upload
with credits earned by a different kind of exchange.

## RC7 changes

- Apply independent 15 Mbps payload budgets before scheduling download polls
  and upload sends. Aggregate limits cover the entire client resolver pool.
  A short burst accommodates timer granularity. Excess demand remains in
  bounded transport windows and backpressures the application.
- Account for retries and hedges. Refund unused reply capacity after an
  authenticated short response, including an idle long poll. Reserve pacing
  capacity for ordered heads and small writes. Controls remain outside the
  payload budgets.
- Grow receive and transmit windows from their own feedback. Permit existing
  in-flight work to drain. Keep both aggregate congestion guards, per-resolver
  limits, and bounded alternate-path recovery for ordered heads.
- Export aggregate write-guard state and pacing waits in diagnostics.

## Qualification

The local handoff fixture uses one session, eight streams, and 30 local
UDP resolvers with 12–15 ms added RTT. The reader verifies each received block
and counts application bytes. Run it with:

```sh
GOMAXPROCS=2 MULTIDNS_HANDOFF_LONG=1 go test ./core -run '^$' \
  -bench '^BenchmarkRev4DirectionalHandoff$' -benchtime=1x -count=1 -v
```

Before ITOM integration, repeat download-to-upload and duplex transfers on
Wi-Fi and cellular with the same resolver set. Check the first upload seconds
for a burst of timeouts, the end of the download for a rate near 15 Mbps where
capacity allows, and loaded latency and byte integrity throughout. The
15 Mbps budget is a ceiling. Physical-bearer performance and readiness for
ITOM still require these field measurements.

| Local run | MiB per direction | Download Mbps | Upload Mbps | TX credits entering upload |
| --- | ---: | ---: | ---: | ---: |
| RC6 control | 8 | 65.28 | 3.88 | 834 |
| RC7 during development | 8 | 14.83 | 8.44 | 240 |
| RC7 final scheduler | 16 | 14.83 | 5.95 | 240 |
| RC7 on the GitHub runner | 8 | 14.91 | 9.57 | 240 |

All listed runs transferred identical payloads with zero timeouts and
retries. A separate 16 MiB RC6 control exceeded the 40-second transfer
deadline. The local gate verifies byte integrity and the upper bound.
Upload goodput remains workload-dependent. The Go race suite and vet passed.
The packaged Linux client and server exchanged 32 KiB in each direction
using RC7 on both ends and with RC6 on either end.
