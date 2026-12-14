# MultiDNS 4.2.4-rc9 field candidate

The Rev4.2 wire format and credentials are unchanged. Install the Android
client for the scheduling changes. Upgrade the server as well for the
delayed acknowledgement fix. The RC9 client can use an RC8 server.

## What the three RC8 captures show

All three captures used the same 30 configured endpoints, 123 bytes per
full upload request and a negotiated 512-entry upload window. No network
change was recorded. The configured pool and the paths reporting healthy
at any one instant are different counts.

| Test | External down / up (Mbps) | Idle / upload RTT (ms) | App upload (Mbps) | TX timeouts / attempts | TX pacing waits |
| --- | ---: | ---: | ---: | ---: | ---: |
| Cellular 15 | 12.7 / 4.99 | 61 / 107 | 4.93 | 1,619 / 96,854 (1.67%) | 201 |
| Wi-Fi 15 | 14.7 / 11.9 | 43 / 85 | 11.36 | 732 / 205,006 (0.36%) | 5,007 |
| Wi-Fi 50 | 25.1 / 12.6 | 31 / 83 | 12.33 | 512 / 145,609 (0.35%) | 0 |

App rates use acknowledged session bytes between the first and last 250 ms
samples with at least three active uploads. The intervals in session seconds
were 48.302–66.052, 42.058–58.808 and 44.793–55.793 respectively. They can
include other apps. Timeouts count attempts that expired, including repairs.
A timeout can land in a later interval than the original send.

The higher Wi-Fi setting coincided with a 10.4 Mbps gain downstream and a
0.7 Mbps gain upstream. A single run cannot rule out overload. Near upload
the healthy count dipped to 21 in that run, compared with 28 at 15 Mbps.
The cellular capture repeatedly fell behind while bytes were pending. A
second cellular control reduced the shared upload window to 407 requests
four times and was active in 65 of 72 samples. The shared delay guard
recorded zero cuts. These traces cannot isolate carrier, resolver and server
effects.

## Changes

- Removed fixed byte budgets, delivery waits, throughput preferences and
  the built-in speed test across Android, the mobile API and Go. Profiles,
  automatic pairing and the live traffic meter remain.
- Removed the cellular window derived from 10 Mbps at 80 ms and the second
  shared loss reduction. On large cellular pools the scheduler now discounts
  the contribution of slow, variable paths when timely alternatives exist.
  It restores that share as replies improve. Busy paths can grow faster
  after several clean round trips. Per-path loss and delay backoff, shared
  delay protection, fair admission and ordered delivery remain active.
- On isolated loopback, delayed copies of writes sometimes arrived after
  their responses had been evicted from the server's 1,024-entry cache.
  The server now allocates a separate 4,096-entry history on the first
  single-status response. The extra memory is bounded per session. A
  duplicate must match the original request digest before it can receive
  the original reply. Larger replies still use 1,024 slots.
- Diagnostics schema 3 adds late writes, bulk writes in flight and cumulative
  ordered stall counts and durations to the 250 ms samples. Durations add
  across concurrent streams. The offline checker also reads schema 2.

## Local qualification

Medians from the same isolated loopback fixture on Go 1.25.3 with two Go
processors. Each run downloads and uploads 16 MiB over 15 pairs, verifies
the payload and reads progress replies. The cellular model adds two shared
stalls to synthetic paths. The test measures echo latency during upload.
It cannot predict performance on a specific carrier.

| Scenario | Runs | Down (Mbps) | Up (Mbps) | First 3 s up (Mbps) | Upload echo p95 (ms) | Mean adjacent echo change (ms) | Drain (ms) |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| RC8 cellular | 3 | 14.26 | 8.58 | 4.99 | 83.35 | 11.91 | 695 |
| RC9 cellular | 3 | 21.12 | 9.37 | 5.70 | 71.45 | 15.29 | 829 |
| RC8 Wi-Fi | 2 | 12.27 | 11.20 | 7.71 | 84.17 | 10.46 | 417 |
| RC9 Wi-Fi | 2 | 20.37 | 11.98 | 7.81 | 65.19 | 8.62 | 430 |

The cellular median fell from 365 to 199 upload retries and from 731 to
488 timeouts. The last five complete seconds averaged 10.98–11.43 Mbps
on RC9. Full-run rates ranged from 9.00 to 9.54 Mbps. The full-transfer
10 Mbps target remains open. Cellular jitter and drain time increased.
Drain includes the interval from the final local writer finishing to
completion of all transfer and progress work. Wi-Fi download echo p95
varied from 70 to 117 ms in RC9.

In a separate eight-stream handoff with 30 local listeners, three runs
reported zero DNS errors, invalid replies, timeouts or retries after the
status cache change. The earlier refusals reproduced locally. The archived
field counters alone cannot identify how many came from this cause.

For the next comparison use the same device, authorized resolver pool,
server and external test endpoint. Alternate versions and test order. Include
a direct cellular baseline and an upload-only run, then a download followed
by upload. Keep capture enabled through the drain. Compare the whole-run
rate, first three seconds, loaded latency, jitter and remaining pending bytes.
