# RC4 qualification report — 2026-12-08

Frozen runtime: 1e4b137e6777d68fb6cd2abade10942e11b2f083. RC3 baseline: 72a63f65d420ae1ee22644b7fef782409498e3be.
Original saturation run: [48035300603](https://github.com/Septonious/multidns/actions/runs/48035300603). 18 cells × 2 repetitions, nine cells failed: RC3 passed 5/9 (variable UL, narrow UL, all three high RTT); RC4 passed 4/9 (narrow UL, all three high RTT). Narrow downstream and duplex failed the 35-second post-window drain for both revisions; variable downstream and duplex also failed; RC4 variable upload failed one repetition. All reported application echo attempts succeeded, but that is not a full transfer pass. Preserve the failures.
Bounded companion: [48035948877](https://github.com/Septonious/multidns/actions/runs/48035948877), 12 cells × 2 repetitions, all passed. Application producers limited to 16 KiB outstanding verified at the far sink. This prevents a large host socket queue from dominating the drain result; it is a separate workload, not an exemption from original saturation failures. High RTT figures are from the original run.
All tests used identical controlled loopback DNS forwarders, no external traffic.

| Fixture/workload | RC3 DL Mbps | RC3 UL Mbps | RC3 worst p95 ms | RC4 DL Mbps | RC4 UL Mbps | RC4 worst p95 ms |
|---|---:|---:|---:|---:|---:|---:|
| High RTT DL | 1.972 | — | 208.98 | 1.967 | — | 206.92 |
| High RTT UL | — | .288 | 200.05 | — | .289 | 201.75 |
| High RTT duplex | 1.743 | .283 | 195.01 | 1.742 | .283 | 193.37 |
| Narrow DL, bounded | .280 | — | 106.60 | .280 | — | 107.00 |
| Narrow UL, bounded | — | .040 | 105.56 | — | .040 | 106.20 |
| Narrow duplex, bounded | .245 | .038 | 107.41 | .245 | .038 | 107.30 |
| Variable DL, bounded | .216 | — | 743.86 | .205 | — | 744.88 |
| Variable UL, bounded | — | .033 | 400.04 | — | .034 | 371.55 |
| Variable duplex, bounded | .200 | .031 | 788.82 | .211 | .033 | 716.92 |

Worst RC4 bounded variable-duplex maximum echo RTT 1079.43 ms. No echo failures in bounded run; verified source/sink byte conservation. All bounded variable cases remain very slow. Results do not demonstrate recovery of historical Rev1 throughput or a field-ready performance improvement. RC4 is a measurement/reliability candidate, not a fully rewritten congestion controller. The prior 30 ms default excess-delay protection is retained as a policy bound, and no operator traffic caps are raised. High absolute RTT alone did not reproduce the field collapse; persistent variable delay did. Do not equate observed variation with proof of absence of congestion on external networks.

Short regression [48035300332](https://github.com/Septonious/multidns/actions/runs/48035300332) passed. Build [48035300435](https://github.com/Septonious/multidns/actions/runs/48035300435): Go race/vet and packaged Linux real DNS/UDP53 smoke passed, first APK compiled and signature verified. Android lint failed because Maven returned HTTP 429 on Robolectric dependency; failed job retried. See build for final status. No physical device testing performed.
