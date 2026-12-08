# RC7 and RC8 qualification — 2026-12-08

Frozen runtime RC8 b13f375167234e858f86c1703d86a70fe9ef46dd; RC6 85507330e5e665e5b9842835042e9bdfe6a467ae; RC7 cf737b06ab5711f353c23ceba1863ffbe1b631cb.
RC7 [comparison 48045072585](https://github.com/Septonious/multidns/actions/runs/48045072585) passed all eight four-stream cases, but stable completion goodput 0.2737 -> 0.2629 Mbps and variable 0.04355 -> 0.03485 Mbps; worst variable progress gap 750 -> 3000ms. RC7 not a throughput promotion. RC8 retains its correctness fixes and adds adaptive shared upload backpressure; the comparison evaluates those changes jointly.

RC8 [comparison 48046063450](https://github.com/Septonious/multidns/actions/runs/48046063450) passed all 12 transfers with independent byte and EOF validation and zero interactive failures. Each cell has two repetitions. All endpoints are isolated loopback. Default caps for stable/variable, separate higher-budget synthetic local workload for local-high. Completion goodput is independent sink bytes divided by elapsed completion time, not 60s in-window goodput. Queue P95 and echo P95 are the worse of two run-level values; queue sampled at 100ms. Goodput mean of two repetitions.

| Fixture | RC6 UL Mbps | RC8 UL Mbps | RC6 queue P95 bytes | RC8 queue P95 bytes | RC6 echo P95 ms | RC8 echo P95 ms |
|---|---:|---:|---:|---:|---:|---:|
| Stable, 4x64 KiB | .27505 | .26480 | 259448 | 18536 | 84.42 | 74.60 |
| Variable, 4x16 KiB | .04295 | .05235 | 61105 | 8671 | 208.05 | 205.07 |
| Local-high, 4x1 MiB | .91305 | .92700 | 262148 | 46556 | 59.59 | 60.27 |

Variable upload mean +21.9%, worst maximum echo 373.47 -> 247.25ms, worst aggregate sink-progress gap 800 -> 800ms. Stable mean -3.7%, worst queue P95 -92.9%, echo P95 -11.6%. High fixture mean +1.5%, queue P95 -82.2%; throughput remains below 2Mbps under this workload, unlike earlier simpler sustained high-budget fixture. Neither case establishes recovered field multi-Mbps upload. Observed query counts are essentially unchanged. RC8's main verified benefit is lower local application queue occupancy and improved responsiveness, not higher physical capacity. Preserve all prior failed or mixed results.

[Go and short DNS regression 48045878478](https://github.com/Septonious/multidns/actions/runs/48045878478) passed. [Package workflow 48045878615](https://github.com/Septonious/multidns/actions/runs/48045878615): full race/vet, Linux package and actual local UDP53 smoke passed; Android APK built, signed and lint passed; consult workflow for final unit-test status. No field or physical-device qualification. No deployed admission, congestion or resource limits changed. 
