# RC9 qualification results — 2026-12-08

Frozen package runtime: 6a2f379a8d656d54ef6e3951102d2b3132b83561. RC8 base: b13f375167234e858f86c1703d86a70fe9ef46dd. Exact raw historical reference: deb255d2558a7530ad375f422971f9795a33c163.
The ordinary Rev3 arm uses the unchanged RC8 engine within the RC9 build; the authenticated historical engine is enabled only on the reserved loopback fixture domain. No production service or RC8 branch changed.

## Direct-write preliminary comparison
[Run 48049513182](https://github.com/Septonious/multidns/actions/runs/48049513182): 15 cells x2 repetitions, all 30 passed integrity and echo continuity. Mean single-direction DL/UL Mbps: raw historical 12.509/.149; authenticated Rev1 default 1.548/.066; Rev3 default 1.979/.299; authenticated Rev1 high local 9.332/.138; Rev3 high local 11.975/2.026. These were one bulk stream, 1KiB synchronous Writes. The old engine drains and flushes on each Write, unlike its actual SOCKS cross-read pipeline; the comparison is not representative of Rev1 bulk ingress. The final package restores the historical copyUpload transport path for RC9 lab SOCKS only.

## Full SOCKS comparison
[Preliminary run 48050330077](https://github.com/Septonious/multidns/actions/runs/48050330077) failed raw upload and duplex because the original raw proxy closes both sockets on downstream EOF; preserve those failures. Corrected workload keeps the destination write half open until independent upload sink verification and EOF for every engine. [Final run 48050613598](https://github.com/Septonious/multidns/actions/runs/48050613598): 9 cells x2, all 18 passed complete byte conservation and echo continuity. 50 loopback forwarders, isolated network namespace, 25–55ms injected propagation, four application streams, 32KiB writes, verified 64KiB outstanding source data per stream, 15s in-window sink goodput. Modern arms have identical configured high local budgets; historical raw arm lacks those fixed caps, so it is an unmatched reference. The adapter retains the modern envelope and outer physical gate; server retains global/session bounds. Throughput means two repetitions; p95 is worst of two run-level percentiles, not pooled.

| Engine / workload | DL Mbps | UL Mbps | Median RTT avg ms | Worst P95 ms | Avg physical QPS |
|---|---:|---:|---:|---:|---:|
| Raw historical DL | 16.971 | — | 58.405 | 85.95 | 2877.735 |
| Raw historical UL | — | 3.738 | 80.755 | 106.33 | 4688.430 |
| Raw historical duplex | 4.357 | 1.887 | 65.895 | 119.13 | 3091.500 |
| RC9 authenticated Rev1 DL | 13.919 | — | 55.215 | 84.49 | 2639.730 |
| RC9 authenticated Rev1 UL | — | 2.903 | 78.050 | 115.69 | 3987.330 |
| RC9 authenticated Rev1 duplex | 3.684 | 1.548 | 64.160 | 106.89 | 2769.365 |
| Rev3 DL | 14.462 | — | 35.260 | 59.33 | 2517.970 |
| Rev3 UL | — | 2.283 | 27.500 | 52.22 | 2652.700 |
| Rev3 duplex | 12.014 | 1.885 | 35.795 | 69.17 | 2409.635 |

Raw UL 3.7345/3.7416 Mbps; RC9 UL 2.8961/2.9103; Rev3 UL 2.2544/2.3112. Historical multi-Mbps upload is reproducible in this local workload, but 5 Mbps is not demonstrated and field reproducibility is not established. RC9 Rev1 mode isolated UL +27.2% versus Rev3; DL -3.8%, UL RTT worst p95 115.69 vs 52.22ms. Duplex performance and latency favor Rev3, and raw and RC9 duplex repetitions vary markedly (raw UL .7395/3.0338; RC9 .6586/2.4368). Do not attribute differences solely to auth; wire/framing, admission, stream scheduling and server concurrency differ. Keep RC8 as ordinary transport. No external load or physical Android device test was performed.

[Package run 48050134358](https://github.com/Septonious/multidns/actions/runs/48050134358): full Go race/vet and Linux packages passed, packaged smoke tested ordinary Rev3 and RC9 reserved domain. Android APK compiled and signed; consult final workflow status for lint and unit tests. Earlier imported historical regression assertion was corrected to recognize physical abandoned timeouts and successful hedges rather than requiring logical retries; receiver integrity assertions remain.
