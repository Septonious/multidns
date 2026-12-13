# MultiDNS 4.2.4-rc3 field candidate

This is a client update. Keep the 4.2.3 server, existing profile, key and resolver list. Each direction retains its independent 15 Mbps payload ceiling across the entire client. Protocol overhead is additional. The speed test and its scoring are unchanged.

## Why upload stalled in RC2

The recorded session used 38 single paths. The two upload results had different causes of concern.

* The in-app upload preceded the in-app download. The app verified 16 MB in 33.3 seconds (3.84 Mbps). The surrounding 36 seconds contained 3,030 write timeouts in 140,907 attempts, 25,865 late primaries and 108 stalls waiting for earlier writes. Stalls totalled 21.3 seconds across concurrent streams, so some of that time overlapped. There was already significant impairment on this first upload.
* At 122.5, 124.5 and 126.5 seconds the client allowed 682, 44 and 24 outstanding writes respectively. No bulk upload was active at those sample times. Over the surrounding 20 seconds the client uploaded just 0.018 Mbps on average. The two-second sampling interval cannot identify the exact requests that caused each cut.
* During the later 33.4 seconds of upload, the trace averaged 0.353 Mbps. Four or five uploaders shared a limit of 24–41 while 35–37 paths were marked healthy. At 123 payload bytes per request and a hypothetical 70 ms RTT, 24 concurrent requests supply at most about 0.34 Mbps before losses. The reported per-path limits cannot all be treated as available bandwidth.

RC2 fed every successful write into the shared upload controller. A small delayed burst could set the next limit to 80% of its peak occupancy. This reproduced both reductions with synthetic foreground peaks of 55 and 30. The trace establishes the client bottleneck. Carrier conditions and provider throttling remain unverified.

## What changed

Only successful first-attempt bulk write acknowledgments contribute to the shared upload measurement. The client tracks active bulk leases separately, measures each eligible acknowledgment against its path baseline, and discards partial measurements when work drains or samples are interrupted. Interactive traffic and repairs still affect their individual paths. The download controller is unchanged.

A reduction requires sustained excess latency across at least two thirds of samples. One adjustment can at most halve the budget. New requests wait as existing work drains. Timely replies under high utilization earn gradual recovery. Idle time alone earns no credit. The per-path controls, ordered repair reserve and independent payload pacing remain active.

Debug exports retain the existing `transmit_guard` fields and add `bulk_in_flight`, `last_cut_from`, `last_cut_to` and `last_cut_bulk_peak`. The last three appear after a reduction. These are aggregate counters without packet contents.

## Reproduction and field check

The short local comparison injected the same two bursts into a 38-path fixture before an 8 MiB download and an 8 MiB upload. RC2 reduced the limit to 44 and 24 and uploaded at 1.93 Mbps. RC3 held 682 through both bursts and uploaded at 8.53 Mbps. Every elapsed second is included in each score. Independent synthetic delay and loss do not model an entire cellular link.

Run the following offline tests with Go dependencies already installed. They use local endpoints.

```sh
go test -mod=readonly -race -p=1 -count=1 -timeout=300s ./...
go test -mod=readonly ./core -run '^TestRev4(TransmitGuard|ForegroundHandoff)' -count=1 -v
MULTIDNS_FIELD_HANDOFF=1 MULTIDNS_FIELD_CELLULAR=1 GOMAXPROCS=2 go test -mod=readonly ./core -run '^$' -bench '^BenchmarkRev4Field$/38x1' -benchtime=1x -count=1 -timeout=140s -v
MULTIDNS_FIELD_LONG=2 MULTIDNS_FIELD_HANDOFF=1 MULTIDNS_FIELD_CELLULAR=1 GOMAXPROCS=2 go test -mod=readonly ./core -run '^$' -bench '^BenchmarkRev4Field$' -benchtime=1x -count=1 -timeout=210s -v
```

For the phone comparison, keep the same network and profile. Enable **Resolvers → Debug capture** before the first test. In **Servers → Speed test**, run **Upload**, **Download**, then **Upload** on one connection. Allow 15 seconds of idle time and repeat **Upload**. Export diagnostics before disconnecting. These four tests transfer 64 MB of payload plus tunnel and HTTPS overhead. If using a separate speed test, record its start time and keep it separate from the in-app tests.

Check for a budget collapse during quiet periods, sustained 10 Mbps in each direction and loaded p95 below 100 ms. Report jitter and the rates for each upload separately. Physical qualification is still pending.
