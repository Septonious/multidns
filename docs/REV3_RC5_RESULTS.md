# RC5 qualification results — 2026-12-08

Frozen runtime: 6164ffaa15f7661c12083eff15522cd867152fed (RC5); baseline 1e4b137e6777d68fb6cd2abade10942e11b2f083 (RC4). The RC5 qualification branch adds only test tooling. Runtime source matches RC5; the test branch SHA differs.

[Matched qualification run 48038540417](https://github.com/Septonious/multidns/actions/runs/48038540417): all 13 jobs passed, including 24 bounded-source transfers and repeated same-port UDP/TCP compatibility. Each workload is 15s, two repetitions, receiver-verified in-window goodput; complete conservation after drain, zero interactive failures. All endpoints are local loopback. P95 is the worse of two run-level percentiles, not a pooled percentile.

| Fixture/workload | RC4 DL Mbps | RC4 UL Mbps | RC4 P95 ms | RC5 DL Mbps | RC5 UL Mbps | RC5 P95 ms |
|---|---:|---:|---:|---:|---:|---:|
| Shared queue DL | 0.631 | — | 123.34 | 0.629 | — | 131.59 |
| Shared queue UL | — | 0.093 | 130.50 | — | 0.093 | 138.84 |
| Shared queue duplex | 0.551 | 0.085 | 132.27 | 0.550 | 0.085 | 132.80 |
| Variable delay DL | 0.188 | — | 773.34 | 0.203 | — | 706.58 |
| Variable delay UL | — | 0.034 | 481.20 | — | 0.028 | 734.09 |
| Variable delay duplex | 0.147 | 0.023 | 779.40 | 0.201 | 0.031 | 734.79 |

Finite FIFO service: 8ms per transaction, maximum queued wait 80ms. RC4 aggregate fixture drops across six shared-queue repetitions: 27; RC5: 24. RC4/RC5 max duplex echo RTT: 328.19/163.55ms; these maxima are descriptive, not a statistical guarantee. The variable-delay fixture still gives unacceptable upload and tail latency; isolated upload is worse in RC5. No broad performance promotion. The admission-epoch fix does not replace the congestion algorithm and the configured queue guard is unchanged.

Compatibility: three repetitions of same-port DNS listeners, auto starts UDP and transitions only on matching TC reply; explicit UDP-only does not switch; explicit TCP works; auto returns to UDP on network change; malformed TC rejected. Packaged Linux client and authoritative server, real dnsmasq forwarding on port 53 in isolated namespace, explicit auto and TCP modes: both verified 8192 bytes each direction. The test log's legacy text says UDP53 in both modes; TCP mode was explicitly configured and unit integration tests independently confirmed the actual carrier. The package check does not demonstrate a transition on dnsmasq itself.

[Go and short DNS regression run 48038278020](https://github.com/Septonious/multidns/actions/runs/48038278020) passed. [Package workflow 48038278013](https://github.com/Septonious/multidns/actions/runs/48038278013): Go race/vet and Linux packaged smoke passed; APK built and signed. Consult build for final Android lint/unit result. No physical device testing performed. RC5 is a compatibility candidate, not an accepted performance release. Default traffic/resource limits remain unchanged; all test infrastructure is local. For sustained bulk transport use an authorized carrier rather than treating a DNS resolver as an unrestricted link.
