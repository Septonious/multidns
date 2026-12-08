# Rev3 RC3 — measured efficiency checkpoint

Base RC2: 74dc6177e66d0ac54a7944339fcfbaacae4041fb. Settings screen: aefdb1364ed41fba99d28874a720304d7cab5274, [run 48029359973](https://github.com/Septonious/multidns/actions/runs/48029359973). Six profiles, 18 cells, 36 verified 15-second runs, all functional gates passed on controlled loopback forwarders. Mean directional results and worst per-run loaded p95:

| Profile | DL Mbps | UL Mbps | Worst p95 ms |
|---|---:|---:|---:|
| control | 2.087 | 0.298 | 62.32 |
| byte-only | 2.101 | 0.304 | 64.77 |
| rate-only | 2.145 | 0.305 | 54.96 |
| medium | 6.716 | 0.794 | 57.03 |
| high | 9.868 | 1.316 | 61.52 |
| high-low-queue | 9.824 | 0.980 | 64.97 |

High duplex: 7.548/1.204 Mbps down/up, p95 58.79 ms. This identifies a joint-budget bottleneck and additional runtime overhead, not authorization or capacity of real resolver infrastructure. High local profiles are exclusively exercised by the loopback test; no public/default admission limits are changed.

RC3 retains all authentication, encryption, physical and byte rate ceilings, stream behavior and production settings. It eliminates repeated allocations/packing in DNS reply capacity computation by using a single exact reference pack plus TXT-length arithmetic, checked against the previous packing algorithm across packet sizes and MTU/EDNS/TXT limits. Rev3 admission wakeups no longer unnecessarily round all short deadlines up to 1ms, and the session loop reuses its timer. The admission gate remains authoritative and does not accrue burst credit. Rev2 timing retains its previous floor.

Qualification: independent repeated 60-second comparison of exact RC2 and RC3 runtimes, default and high local fixture, upload/download/duplex with one path outage in duplex. Full application/package build and real local UDP53 smoke. Report performance, functional results and any regression separately; do not promote the ideal 5 Mbps symmetric target without measured evidence. Physical Android testing remains necessary.
