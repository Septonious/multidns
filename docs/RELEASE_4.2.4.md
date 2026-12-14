# MultiDNS 4.2.4

The 4.2.4 transport release closes the cellular tuning cycle. It preserves
RC10 scheduling, automatic resolver pairing and Rev4.2 interoperability.
Both directions use adaptive congestion control without a user speed cap.
Android uses external speed tests. The standalone APK is debug-signed.

## Final field results

Four RC10 captures came from one location. Each reported 30 resolvers and
zero network changes. These are external Speedtest readings. All latency
and jitter values are milliseconds.

| Run | Down Mbps | Up Mbps | Idle | Loaded down | Loaded up | Jitter |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Wi-Fi | 27.9 | 11.70 | 41 | 45 | 70 | 10 |
| Cellular 1 | 17.1 | 5.57 | 90 | 94 | 101 | 31 |
| Cellular 2 | 16.1 | 7.82 | 83 | 111 | 138 | 79 |
| Cellular 3 | 15.9 | 7.20 | 96 | 82 | 106 | 34 |

Wi-Fi exceeded 10 Mbps in both directions. All three cellular runs passed
the 5 Mbps gate. Cellular uploads ranged from 5.57 to 7.82 Mbps, with a
median of 7.20 Mbps. The fastest cellular upload also had the highest
loaded upload latency and jitter. The two previous RC9 uploads were
7.39 and 7.42 Mbps. These small samples do not establish an RC10 speed
gain or a physical carrier limit.

## What the traces establish

Each ZIP passed the archive validator. For reproducibility, take timeline
transport samples with at least three active uploads, split at gaps over
500 ms and keep the interval with the largest increase in uploaded bytes.
Use first-to-last counter differences within that interval. Compute Mbps
as eight times acknowledged bytes divided by elapsed seconds and 1,000,000.
The client counts acknowledged payload across the session. Speedtest uses
its own measurement window and endpoint accounting.

| Run | Interval in session (s) | Trace Mbps | Timed-out write attempts / total | Recovery events | Samples at recovery bound |
| --- | ---: | ---: | ---: | ---: | ---: |
| Wi-Fi | 59.394–70.144 | 11.19 | 517 / 129536 | 0 | 0 / 44 |
| Cellular 1 | 53.641–71.390 | 5.22 | 1351 / 101039 | 5 | 23 / 72 |
| Cellular 2 | 48.370–58.619 | 7.58 | 882 / 84942 | 1 | 6 / 42 |
| Cellular 3 | 48.130–66.630 | 6.15 | 1836 / 123860 | 6 | 16 / 75 |

The last column counts samples where a positive `tx_recovery_window`
equaled `tx_window`. Other bounds may have coincided. Timeouts count
attempts and cannot be interpreted as end-to-end packet loss.

* Cellular timeouts represented 1.04–1.48% of write attempts, compared
  with 0.40% on Wi-Fi. No cellular write returned a server WAIT in these
  intervals. This does not exclude other server or path delays.
* During the fastest cellular upload the median number of outstanding bulk
  writes was 576 and the median effective window was 581. The aggregate
  transmit limit stayed at 1,920. About 474 kB of source data was pending
  at the median. There was demand and most of the effective window was busy.
* The recovery bound coincided with the effective window in just six
  samples in that run. Raising the aggregate limit or removing recovery
  has no demonstrated path to the additional 28% needed from even the best
  cellular result. Increased load could make the latency trade-off worse.

Treat roughly 7 Mbps as the planning figure for this tested cellular setup.
A sustained 10 Mbps cellular upload remains unverified. Reopen tuning if
a controlled comparison isolates a repeatable bottleneck. A useful comparison
would include a direct uplink baseline and synchronized server-side timings.
The captures alone cannot identify where time was spent on the shared path.

## Integration changes since RC10

* The Go host, CLI and mobile engine share a Rev4-only entry point with
  automatic grouping, copied configuration and opt-in detailed diagnostics.
* A pending read respects changed deadlines. A timeout preserves the receive
  loop and a partially read UDP frame. Clearing the deadline resumes reads.
  Failed, dispatched writes cannot silently leave a gap in the stream.
* Cancellation releases resolver sockets, the SOCKS listener and accepted
  proxy connections. Stream IDs cannot wrap into another live stream.
* Import links require a single valid profile and fail with a generic error.
  Old build outputs and the obsolete installer have been retired.
* Main runs payload integrity, upload feedback and network handover checks
  on loopback. Publication follows Android tests, lint and package checks.

See the [ITOM host contract](ITOM.md) for session lifetime and handoff.
These changes prepare MultiDNS for embedding. They do not update ITOM itself.
Historical field notes cover [RC10](REV4_RC_4.2.4_RC10.md) and
[RC9](REV4_RC_4.2.4_RC9.md).
