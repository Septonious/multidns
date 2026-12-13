# MultiDNS 4.2.4-rc5 · Upload startup and network changes

This is a client field candidate. It keeps the Rev4.2 wire format, the existing
4.2.3 server, the configured groups and the independent 15 Mbps payload
ceilings. No profile edits or credential changes are needed.

## What the two RC4 exports show

The cellular timeline repeats all 40 rows of the earlier Wi-Fi timeline.
There is one network change near session second 86. Both exports cover the
same VPN session and the same 38 paths. Neither contains a completed
built-in speed test. The external test reports 14.4/9.68 Mbps on Wi-Fi and
13.7/6.93 Mbps on cellular. Loaded upload latency is 82 and 152 ms respectively.

These rates come from changes in the transport upload counter between
snapshots. They include other tunnel traffic. The first interval spanning the
start of the cellular transfer is excluded from the early comparison. Times
are rounded. Different end times avoid including the drain at the end of a test.

| Access | Interval (session s) | Upload (Mbps) | Write timeouts / attempts |
| --- | ---: | ---: | ---: |
| Wi-Fi, early | 40.2–46.2 | 9.37 | 255 / 62,191 |
| Wi-Fi, later | 48.2–66.2 | 9.96 | 812 / 193,252 |
| Cellular, early | 134.2–140.2 | 5.24 | 1,158 / 34,833 |
| Cellular, later | 140.2–152.3 | 7.37 | 1,354 / 97,637 |

Across the handover, summed transmit capacity stayed at 815 while all
path upload RTTs were cleared. By the start of the heavy cellular upload,
the total was 823. It fell to 422 in about two seconds with 891 write
timeouts across 34 paths, or 7.36% of attempts during that interval.
The shared delay guard stayed at 2,048. Raising that guard cannot explain
this trace. A common bottleneck is plausible. This one session cannot
separate radio conditions, the network change, endpoint behavior and
resolver policies. Upload also stayed slower later in the test.

## Client changes

- A network change resets path windows, learned timings, backoff and
  transport preferences together. Leases drain normally. Session identity,
  open streams and cumulative path counters survive.
- With adaptive Rev4, a large pool and the extended peer window, 4 KiB
  queued for upload qualifies for paced bulk scheduling immediately. Initial
  demand is bounded by the flow share and at most 48 chunks. Ordered
  upload progress grows the window. Prior downloads give no startup credit.
- Busy cellular paths with prompt, loss-free replies may earn credits
  before the first full history window. Previous cuts, missed deadlines
  or rising delay prevent this accelerated path growth.
- Simultaneous primary write timeouts across at least eight paths can
  temporarily reduce new cellular work. The sample must span 125 ms,
  include at least 128 outcomes and have at least 2.5% timeouts under load.
  Recovery needs demand and low loss. Idle state expires after two seconds.
  A shared delay cut clears the soft loss limit and lets one second of
  replies drain before collecting new loss evidence. In-flight packets
  and repair traffic retain their existing handling.
- Diagnostic snapshots include the bearer and optional transmit guard fields
  `offer_limit`, `offer_cuts` and `offer_recoveries`. The offer limits new
  bulk demand and remains separate from the shared delay guard.

## Verification

Run the following loopback cases from the repository root. The optional
handover fixture seeds a prior window, changes the bearer and adds a
shared queue to synthetic delay and loss. Above 540 outstanding large
requests it adds 25 ms and loses approximately one in twelve. This is a
stress scenario. It does not estimate a carrier's capacity.

```sh
go test -mod=readonly -race -p=1 -count=1 -timeout=300s ./...
go vet -mod=readonly ./...
export GOMAXPROCS=2
bench() {
    go test -mod=readonly ./core -run '^$' -bench '^BenchmarkRev4Field$/^38x1$' -benchtime=1x -count=3 -timeout=300s -v
}
MULTIDNS_FIELD_HANDOVER=1 bench
MULTIDNS_FIELD_CELLULAR=1 bench
MULTIDNS_FIELD_WIFI=1 bench
```

The benchmark verifies every delivered byte, reports upload from the
first second, and includes the partial final second in the overall rate.
It opens the connections before timing. A phone speed test may include
setup and use different streams, payloads, endpoints and time windows.

## Field comparison

With the same profile and authorized test infrastructure, compare a fresh
cellular connection with a switch from Wi-Fi while the VPN stays connected.
Run Upload first, then Download and Upload without reconnecting. Repeat
on Wi-Fi. Capture diagnostics only for the comparison. Compare early and
sustained upload separately, along with loaded latency, jitter, timeout
fraction and the new offer counters. Keep the 5 Mbps minimum and 10 Mbps
sustained target per direction. A local pass alone cannot establish that
the phone meets the target. RC4 is the rollback client.
