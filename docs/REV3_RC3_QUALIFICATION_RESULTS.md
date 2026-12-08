# RC3 qualification result — December 8, 2026

Frozen runtime: 72a63f65d420ae1ee22644b7fef782409498e3be.
RC2 runtime: 74dc6177e66d0ac54a7944339fcfbaacae4041fb.
Initial settings screen: [48029359973](https://github.com/Septonious/multidns/actions/runs/48029359973), 36 transfers, 18 cells, all functional gates passed.
Matched 60s comparison: [48030434372](https://github.com/Septonious/multidns/actions/runs/48030434372), 24 transfers, 12 cells, all functional gates passed.
Short regression: [48030434218](https://github.com/Septonious/multidns/actions/runs/48030434218), passed.
Package build and tests: [48030434171](https://github.com/Septonious/multidns/actions/runs/48030434171). Go race/vet and packaged Linux client/server UDP/53 forwarding smoke passed. Full APK and Linux artifacts are source-matched. Consult workflow for final Android lint/unit status.

## Matched performance

Mean in-window sink goodput; worst P95 of two repetitions; same local profile per RC pair. All traffic scoped to loopback, not a real resolver capacity guarantee.

| Profile / workload | RC2 DL Mbps | RC2 UL Mbps | RC2 p95 ms | RC3 DL Mbps | RC3 UL Mbps | RC3 p95 ms |
|---|---:|---:|---:|---:|---:|---:|
| control upload | — | 0.336 | 60.58 | — | 0.330 | 61.28 |
| control download | 2.222 | — | 59.79 | 2.261 | — | 60.70 |
| control duplex + outage | 1.875 | 0.298 | 60.11 | 1.975 | 0.314 | 60.06 |
| high upload | — | 1.208 | 64.30 | — | 2.775 | 56.87 |
| high download | 12.096 | — | 51.41 | 16.293 | — | 47.01 |
| high duplex + outage | 7.210 | 1.145 | 64.25 | 13.942 | 2.477 | 51.05 |

RC3 high profile duplex maximum echo RTT reached 136.67 ms; both repetitions experienced the injected outage, recovered the failed path and verified complete records after drain. No interactive failures. Do not equate transport functional pass with throughput target. RC3 high local upload remains below 5 Mbps. Default profile is intentionally unchanged; high fixture results are not permission to load external resolver infrastructure. Physical Android and real authorized network testing remain outstanding.

## Implementation and microbenchmark

The exact reply-capacity oracle passed. Prior repeated packing: 27767 ns/op, 46640 B/op, 130 allocs/op. New single reference pack and arithmetic: 1075 ns/op, 1146 B/op, 11 allocs/op. RC3 also reuses the event-loop timer and preserves the admission deadline without an unnecessary 1 ms round-up for short waits. No wire protocol or cryptographic changes. The two runtime changes are evaluated jointly; end-to-end effects cannot be attributed independently without ablation. No production rate limits were raised.
