# Resolvers and diagnostics

## Automatic transport

Android always adapts resolver capacity, TX/RX sharing, pacing, retransmission
timeouts and failover from live traffic. Saved per-resolver overrides from older
versions are ignored and removed from the editor. There is no manual resolver
settings or parameter-discovery menu. CLI profiles retain their older settings
for compatibility.

Upload payload is calculated from the actual DNS name limit and tunnel-domain
length. DNS replies retain the 1232-byte EDNS ceiling. Failed TCP download
fallbacks temporarily remove that path from reads while preserving uploads;
an empty WAIT reply cannot clear this directional cooldown. Immutable chunks
and sequence numbers are preserved when a request moves to another resolver.

UDP paths can learn up to 64 total in-flight exchanges and 32 reads. TX and RX
have independent loss/delay feedback. A timed-out download briefly pauses new
reads on that path; reliable uploads remain eligible. Full download replies
feed a separate smoothed-delay guard with room for the server's 80 ms wait.
Bulk download requests are paced as well as uploads. Empty WAITs are not a
congestion sample; an old collapsed startup floor can recover cautiously when
real queued work is starved.

Adaptive data budgets scale with pool capacity from 240 to 2048 slots.
The read budget ranges from 160 to 1024. The client also reserves 16 global
slots outside the data budget. Real wire leases survive cancellation until completion or timeout. A
waiting unique chunk has no resolver owner, so removing a failed path spreads
waiting work over the remaining pool. A single opportunistic delayed backup can
use a different live resolver regardless of group size, without overtaking
queued unique work. Groups do not multiply physical resolver capacity.

SOCKS uploads retain a continuous selective-ACK pipeline across local TCP reads.
The source queue is bounded to three 32 KiB blocks plus the negotiated reorder
window. No per-buffer flush is added; half-close remains the final server-commit
barrier. The public Conn.Write API retains its existing flush guarantee.

### UDP/53 preference and TCP/53 fallback

Startup E2E probes try UDP first, then TCP if UDP is unavailable. The chosen
transport is learned only from an authenticated tunnel reply. Occasional lost
UDP data packets with other recent UDP progress use ARQ across the pool and do
not force TCP. Truncated UDP answers still use TCP without changing the preferred
transport for small requests.

TCP uses protected reusable connections, with separate control, download and
four bounded upload connections. Each connection admits one physical request
at a time to support sequential DNS TCP frontends; one download long-poll and
at most four upload requests can be assigned per TCP resolver. TCP preference
gets a UDP canary about every ten seconds, even while active. Authenticated UDP
recovery resets the timing clock. Old TCP replies cannot undo a newer UDP recovery.
The scanner also discovers TCP-only authenticated resolvers and reports their
actual exchange RTT, excluding the initial UDP failure delay.

The default loaded RTT budget is 500 ms. This is feedback guidance, not a
worst-case guarantee on Internet, destination, VPN-stack or recovery latency.

## Disconnected: ICMP + E2E latency

Open **Resolvers** and select **Test latency**. Each candidate receives two
authenticated TXT probes through the configured MultiDNS server, then two ICMP
pings to the resolver IP. ICMP work is limited to four concurrent processes.
Tests can be canceled; connecting cancels any remaining probes.

The card shows ICMP and end-to-end DNS latency separately. A resolver can block
ICMP or Android can make ping unavailable while the DNS tunnel still works.
Only the authenticated E2E result determines tunnel reachability. No HTTP/TLS
speedtest or throughput claim is inferred from either latency measurement.
Previous test results are saved locally for viewing while disconnected.

## Connected: live resolver cards

During a connection, the test interface is replaced by slim resolver cards:

- IP and current estimated DNS transport RTT, preferring fresh upload ACK timing
  so the server's deliberate idle-read wait does not inflate the displayed RTT.
- Current transport (UDP or TCP) and unique stream count on outstanding assignments.
  Several chunks or directions of the same stream count once. Striping can
  place one stream on multiple resolvers; counts need not sum to global streams.
- Green: reachable/active. Yellow: checking, standby, recent loss or degraded
  read/delay behavior. Red: confirmed unavailable.

One lost exchange briefly pauses the affected direction for 25..100 ms and
redistributes waiting work. It does not toggle reachability. Three consecutive failures with
no authenticated progress for max(150 ms,3*RTT), spanning at least another
150 ms failure episode, open the circuit; a successful authenticated exchange
restores it. A batch of simultaneous expirations does not count as a sustained
outage. Idle health probes require two failed maintenance cycles to mark a
previously reachable resolver down. Cancellation cannot publish a false failed
probe result. Already-sent requests rely on ARQ timeouts
or observed errors; silent failure cannot be detected instantly.

Busy paths use recent authenticated traffic for health instead of repeatedly
opening extra probe sockets. Idle, spare and failed paths retain background
recovery checks. Speculative future reads expire after 350 ms without turning
that expiry into a connection error; the idle head remains available.

## Debug capture

**Debug capture** is off by default. Ordinary Android operation serializes a
small summary for live cards and rates, stops activity polling when hidden, and
reduces background service snapshots to once per five seconds. It does not
construct, sort or copy the full resolver diagnostic report on every refresh.
The service reuses one snapshot worker rather than creating a thread per tick.

Enable capture before reproducing a problem, then select **Copy debug report**.
Reports contain no authentication key or destination payloads. Disable capture
after copying. Optional admission/pre-send/pacing timing is collected while
capture is enabled. Essential RTT, loss and capacity feedback, byte totals and
cheap counters remain internal because transport control still needs them.
Counters normally cover the session; optional timing can cover only enabled
capture periods. The last captured report remains available after disconnect.

Debug fields include attempts/replies, TX/RX timeouts, ARQ retries and backups,
DNS/invalid/socket errors, socket connections/reconnections, confirmed outages
(`health_downs`), recoveries, capacity cuts and directional cooldowns. `transport`, `transport_switches`,
`udp_timeouts`, `udp_socket_errors`, `tx_capacity`, `rx_capacity`,
`rx_capacity_loss_cuts` and `rx_capacity_delay_cuts` expose the independent
controllers and transport fallback.
`assigned_streams` is the resolver's unique outstanding stream count.
`queue_ms` covers shared admission; `slot_wait_ms` covers pre-send credit/pacing
wait after selection. RTT excludes both local waits. `data_budget`,
`data_in_flight`, `read_in_flight` and `active_uploads` expose global activity.

`session_seconds` permits session-average rates including idle time. Per-resolver
`goodput_bytes_per_second` and upload/download rate fields are per-exchange
service estimates, not aggregate measured link throughput. Recent upload loss covers
128 observed TX outcomes and excludes canceled races. Timeouts count attempts,
not entire VPN disconnects. Socket reconnections are distinct from health recovery.

## Upload timeline

In schema 3, each row in `timeline.jsonl` can contain a `transport` array
with up to eight 250 ms samples. Use the actual difference in `session_ms`
for rates. RC10 adds the following fields. Earlier archives can omit them.

| Field | How to read it |
| --- | --- |
| `healthy_tx_capacity` | Existing sum of healthy path write limits, before scheduler weighting. |
| `tx_window` | Current pool estimate used to size writes before stream sharing, startup and peer bounds. |
| `tx_recovery_window` | Temporary cellular bound on the estimate. Zero means inactive. A tighter limit can still win. |
| `tx_recovery_events` | Cumulative applications of the cellular bound, including renewals. |
| `tx_cooling_paths` | Number of paths waiting for their write cooldown to end. |
| `tx_loss_cuts`, `tx_delay_cuts`, `tx_budget_cuts` | Cumulative per-path capacity reductions summed across the session. |
| `tx_hedges`, `tx_retries` | Cumulative backup write attempts and retry attempts. A backup for a retry counts in both. |
| `tx_waits` | Cumulative WAIT responses on writes. |
| `tx_paced`, `tx_pacing_ms` | Cumulative paced writes and elapsed pacing time with diagnostics active. Concurrent waits overlap. |

Compare changes in counters between samples. A late primary may still
succeed. A timeout describes a single attempt. A sample with more writes
in flight than the current window can reflect work admitted earlier.
Recovery state clears on a network change. The event count survives.

## Wire overhead and TLS

HTTPS encrypts application content before it enters the tunnel. Rev4.2
authenticates messages and checks for replay. It provides no payload
confidentiality. Use end-to-end encryption for sensitive traffic.
