# Test-only sustained Rev3 RC2 qualification

Runtime source 74dc6177e66d0ac54a7944339fcfbaacae4041fb, no production files changed. Six cells (15/60 seconds, upload/download/duplex), two repetitions each. Fifteen independent loopback DNS forwarding paths with 25–55 ms injected delays and a separate authoritative listener. Existing default global 500 QPS / 40 per path and wire limits, no changes to production pacing. The 60-second duplex cell injects one local path outage for five seconds and requires an observed drop and subsequent reply.

Independent sink readers verify sequence and full record content; only records delivered in the declared window count as goodput. Full byte conservation including drain, interactive echo continuity, and actual physical request ceilings are functional gates. Loaded RTT and throughput targets are separately reported; do not promote a functional pass into performance acceptance. No external traffic or public resolver test. Local ephemeral forwarding listeners complement the actual packaged UDP/53 dnsmasq smoke in the RC2 build workflow. Real mobile validation still required.

## Recorded result — December 8, 2026

Runtime source: 74dc6177e66d0ac54a7944339fcfbaacae4041fb.
Test-only qualification source: 468d15f479cc993d1598d9ade060ffe6d38ef42f.
[Full package build](https://github.com/Septonious/multidns/actions/runs/48022983306),
[short comparison](https://github.com/Septonious/multidns/actions/runs/48022983530),
[sustained qualification](https://github.com/Septonious/multidns/actions/runs/48023689025).

All six cells and both repetitions passed the declared functional gates.
Rates are means of the two independently sink-verified in-window rates.
RTT p95 is the larger of the two per-run p95 values, not pooled.

| Phase | Duration | UL Mbps | DL Mbps | Worst run p95 ms |
|---|---:|---:|---:|---:|
| Upload | 15 s | 0.2947 | — | 61.39 |
| Download | 15 s | — | 2.0093 | 60.72 |
| Duplex | 15 s | 0.2767 | 1.7357 | 61.23 |
| Upload | 60 s | 0.3233 | — | 59.99 |
| Download | 60 s | — | 2.1811 | 59.45 |
| Duplex + path outage | 60 s | 0.3065 | 1.9290 | 59.90 |

No interactive echo failures or byte-integrity mismatches. Both outage repetitions
observed five dropped queries on the failed path and subsequent authenticated
traffic continued: 1652 and 1713 post-outage forwarder replies. A 198.27 ms
maximum interactive sample occurred in the second outage run; do not claim zero
latency spikes. Destination TCP send buffers held substantial queued data at
the end of download phases, and verified drain continued after the measured
window. Post-window delivery is excluded from reported goodput.

The 60-second upload runs delivered about 107 useful bytes per physical DNS
query at roughly 377 physical QPS. The fixture envelope capacity is 113 bytes,
and the existing global 500 QPS ceiling implies at most 0.452 Mbps before
logical framing. The 1.5 Mbps upload objective therefore remains unmet and is
incompatible with this configured budget. No throughput guarantee or public
resolver capacity entitlement is inferred.

The full signed debug APK and Linux packages are source-matched. Android
lint, unit tests and native ABI checks passed; the actual Linux binaries also
passed an isolated dnsmasq UDP/53 SOCKS delivery test. Android hardware
installation and bearer-transition validation remain outstanding. These
are functional-qualified field-test packages, not field-accepted production
packages or proof of Rev1-equivalent upload throughput.
