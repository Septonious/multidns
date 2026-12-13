# MultiDNS 4.2.4-rc7 field candidate

## Upgrading from RC6

Install the ARM64 client. The existing RC6 server and credentials still work.
The field bundle also contains the Linux amd64 server. The Rev4.2 wire
format and the separate 15 Mbps payload ceilings are unchanged.

The editor now has a single resolver list. When reading older Rev4 profiles
or import links, the client combines the old groups and spare addresses,
deduplicates endpoints and automatically pairs reachable resolvers. **Review
old spares before connecting** if any should remain unused. An odd last
resolver can work alone. With 42 reachable addresses there are 21 pairs.
Bulk transfers can still use the full eligible pool.

## RC6 field observations

All four captures used the same 42 endpoints. Both grouped captures ended
with 21 pairs, including the Wi-Fi file labeled 2x22. The table shows
Speedtest results. Rates are in Mbps and times in milliseconds.

| Network | Groups | Down | Up | Idle | Loaded down | Loaded up | Jitter |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Wi-Fi | 42 singles | 14.1 | 11.3 | 33 | 37 | 95 | 22 |
| Wi-Fi | 21 pairs | 13.9 | 12.2 | 32 | 34 | 102 | 1 |
| Cellular | 42 singles | 14.0 | 6.85 | 88 | 91 | 135 | 79 |
| Cellular | 21 pairs | 13.5 | 6.19 | 69 | 96 | 114 | 20 |

Both paired runs had lower reported jitter. Paired Wi-Fi gained 0.9 Mbps
upstream with 7 ms more loaded upload latency. On cellular, pairing lost
0.66 Mbps upstream. The extra upload latency above idle was similar on
cellular at 47 ms for singles and 45 ms for pairs. A single run per
configuration cannot establish a typical jitter improvement.

For the transport comparison, take counter differences from the first to
the last sample with at least three simultaneous uploads. Session rates
include other VPN traffic. Ordered wait time adds up across concurrent
streams and can exceed wall time. The windows differ in length.

| Network | Groups | Window (s) | Acknowledged Mbps | TX timeouts / queries | Ordered waits | Sum of waits (ms) |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| Wi-Fi | Singles | 8 | 11.27 | 437 / 96080 | 173 | 12981 |
| Wi-Fi | Pairs | 12 | 12.22 | 592 / 153792 | 252 | 18505 |
| Cellular | Singles | 14 | 6.75 | 1095 / 101011 | 51 | 3324 |
| Cellular | Pairs | 10 | 6.10 | 495 / 65694 | 6 | 185 |

Cellular TX timeout rates fell from 1.08% to 0.75% with pairing. Even in
the paired run the client cut the limit on new bulk writes three times.
The samples show spare room under the hard delay guard. Both cellular
queues drained. These measurements do not identify a carrier or resolver
rate limit.

## Startup and recovery

The first ungrouped samples showed 24 of 42 healthy on cellular and 28 of
42 on Wi-Fi at about two seconds. Both reached 42 by the next sample.
The first grouped samples already showed all 42 around three seconds.
RC6 lacked precise timestamps for connection readiness.

Discovery already used up to 16 concurrent checks. RC7 can start session
setup after the first authenticated check and add other results as they
arrive. A delayed handshake allows one overlapping attempt with the same
session identity. The first valid response cancels the other attempt.
Diagnostics now record elapsed time from client creation to the first
usable group (`first_resolver_ms`), first successful session echo
(`first_probe_ms`) and end of initial discovery (`initial_sweep_ms`).

Cellular uploads still back off on shared loss. After a short interruption
RC7 can restore a fraction of previously sustained outstanding work when
three busy measurement windows again show prompt replies and low loss.
Repeated pressure invalidates that estimate. Delay protection and pacing
remain active.

## Validation

The loopback fixture simulates two short shared stalls on 42 paths. It
uses fixed pairs to isolate upload recovery. To run three 16 MiB transfers
in each direction on a local test system, use

```sh
MULTIDNS_FIELD_BURST=1 MULTIDNS_FIELD_LONG=1 GOMAXPROCS=2 \
  go test -mod=readonly ./core -run '^$' -bench '^BenchmarkRev4Field$/^21x2$' \
  -benchtime=1x -count=3 -timeout=240s -v
```

In three interleaved runs per variant, median upload rose from 8.77 Mbps
on RC6 to 9.60 Mbps with the recovery change. Median concurrent upload
echo p95 fell from 84.8 to 74.9 ms. Median download was 14.10 and 14.01
Mbps. Peak queue size increased from 563 to 585 KiB and median time to
drain after the sender finished rose from 663 to 692 ms. These are
synthetic measurements. The 10 Mbps cellular upload target remains open.

For field comparison use the same device, endpoints, test server and
location across repeated RC6 paired and RC7 runs. Compare cold-start
timestamps, upload-only and download-then-upload results, loaded latency,
jitter and time to drain. Keep the two network types separate.
