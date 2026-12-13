# MultiDNS 4.2.4-rc2 field testing

Install the Android client over a build signed with the same certificate. The existing 4.2.3 server, profile and credentials work unchanged. The two independent payload limits remain 15 Mbps for all streams and groups combined in each direction. Protocol overhead is additional.

## How to measure

Connect, open **Servers → Speed test** and choose **Upload** or **Download**. Only one test runs at a time. Tap **Stop** to interrupt it. A handover or disconnect also stops the test. The most recent successful result for each direction stays visible until disconnect, including after a cancelled or failed attempt. The live rates above it include all app traffic.

Each run transfers 16 MB of synthetic payload plus tunnel and HTTPS overhead. On metered networks the actual cost can be considerably higher. No test starts automatically. The MultiDNS exit connects to Cloudflare's speed test service over HTTPS. Cloudflare sees the exit address. Test data contains no user content or profile credentials. A direct or blocked rule for speed.cloudflare.com prevents the test. There is no direct network fallback.

Four workers share sixteen 1 MB requests to /__up or /__down. Timing starts before the first HTTPS connection and ends with the last completed response. Upload requires a complete request write and successful HTTP response. Download requires the exact body length. Redirects, errors, incomplete transfers and runs exceeding 60 seconds produce no new score. The test uses the connected client's stream handling and pacing, bypassing Android's TUN adapter. Unrelated traffic can compete for capacity. It never credits bytes to the test.

The app shows median idle tunnel RTT from up to three successful probes, loaded p95 RTT and mean absolute change between adjacent successful loaded probes. Loaded probes run every 500 ms with at most one outstanding. Misses include both phases. These probes measure the path to the MultiDNS server. The throughput test also includes the exit's HTTPS connection. Latency from a third-party speed test uses a different peer and may differ.

## Field comparison

Enable **Resolvers → Debug capture** before testing if you want to share a report. On one unchanged network, use the same exit and resolver list and minimize other traffic.

1. Run Upload first on a fresh connection. Leave the connection idle for 15 seconds after the test.
2. Run Download and then Upload immediately. Leave the connection idle for 15 seconds.
3. Run Download, wait 30 seconds, then run Upload again. Capture at least 15 seconds of recovery.
4. Choose **Resolvers → Export diagnostics (.zip)** before disconnecting. Repeat on the other grouping or bearer with a fresh session.

The five runs use 80 MB of test payload plus overhead. The optional schema 2 manifest field `speed_tests` records the last eight attempts while recording, plus a running attempt if present. Session offsets align with the existing timeline. Compare `transfer_session_s`, `elapsed_s`, verified payload, probe counts, transmit guard, timeouts and `tx_reorder_wait_ms`. Check for a repeatable difference between a cold upload, immediate handoff and delayed handoff before attributing stalls to resolver rate limits.

## Changes and evidence

RC1 measured 10.8 Mbps down and 6.12 Mbps up on the phone with 119 ms loaded upload RTT. In that capture the upload guard dropped from 2,048 to 460 slots and the client recorded 441 reorder stalls. Overlapping streams contributed 54.35 seconds in total. These counters do not identify the provider's limit.

RC2 leaves up to eight slots inside a reduced transmit limit for ordered recovery and interactive work. Existing requests drain normally. The alternate request timer begins at dispatch, excluding time spent waiting for local capacity and pacing. Adaptive retries and idle polls skip redundant group scoring because the shared scheduler already selects a path.

One local run of the 32 MiB mixed cellular fixture per grouping produced the following results. RTT and jitter in this fixture use an independent echo stream.

| Grouping | Down / up Mbps | Loaded p95 down / up, ms | Jitter down / up, ms |
| --- | --- | --- | --- |
| 38 singles | 14.38 / 10.78 | 62.0 / 102.3 | 10.5 / 28.7 |
| 19 pairs | 14.47 / 10.85 | 64.1 / 97.8 | 11.0 / 17.7 |

The separate full-size HTTPS fixture used a local TLS server behind a local Rev4 server. The receiver confirmed 16,000,000 bytes per direction at 14.93 Mbps each way. A separate mixed-version test verified 65,536 bytes each way with a 4.2.3 server. The device, mobile network and public test service still need field verification. Promotion requires repeated evidence of sustained 10 Mbps both ways, sub-100 ms loaded latency and stable recovery.

```sh
go test -race -p=1 -count=1 -timeout=300s ./...
go test ./core -run '^$' -bench '^BenchmarkRev4SpeedTest$' -benchtime=1x -count=1 -timeout=160s -v
MULTIDNS_FIELD_LONG=2 MULTIDNS_FIELD_CELLULAR=1 GOMAXPROCS=2 go test ./core -run '^$' -bench '^BenchmarkRev4Field$' -benchtime=1x -count=1 -timeout=210s -v
```
