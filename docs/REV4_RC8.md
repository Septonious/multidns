# MultiDNS 4.2.3-rc8

RC8 is based on `3fd1230` from `transport-rev4-rc7` and uses the same Rev4.2 wire
as RC5–RC7. An RC8 client works with an RC6/RC7 server, and RC6/RC7 clients work
with an RC8 server. The change is client-side scheduling only; no profile, key,
header, HMAC or XOR change.

## Field evidence from RC7

Two accepted RC7 phone captures (Wi-Fi and cellular, 30 resolvers, 123-byte
upload chunks) reached ~6.6 and ~7.2 Mbps upload — a large gain over RC6, but the
Wi-Fi run oscillated and stalled mid-upload. In the stall samples the aggregate
transmit guard was not cutting (limit 1920, cuts 0) and clean, zero-loss
resolvers held a per-path transmit capacity near 64 while carrying only ~2
in-flight queries each: roughly 1,000 free transmit credits with ~1,000 chunks
queued, yet only ~39 in flight. Upload was not capacity-, guard- or pacer-bound;
it was dispatch-bound.

The cause was in admission dispatch. A completion or capacity recovery woke
exactly one queued waiter; that goroutine re-scanned the queue, leased one path,
and woke one more. In-flight could therefore only grow by one admit per goroutine
wakeup and per contended `adaptiveMu` handoff. With a deep queue on a
CPU-constrained handset that drains far slower than the pool can carry, so clean
resolvers sat nearly idle while upload sagged.

## RC8 changes

- Replace the one-waiter-per-wake handoff with a bounded admission pump. On each
  wake the holder of `adaptiveMu` leases up to `admissionPumpBatch` (16) waiters
  in that single lock hold, in the existing `nextAdmissionLocked` fairness order,
  and hands each its chosen path through a grant; the woken goroutines return
  without re-scanning. This fills idle per-path capacity in one scheduling round
  instead of one admit per lock handoff.
- Keep every existing admission policy: per-flow fairness and credit accounting,
  the direction pacer (15 Mbps per direction), per-path AIMD capacity, the
  loss-aware dispatch-deficit weighting, lossy-path parking, and the ordered-head
  foreground reserve. The pump only changes how many waiters a wake releases, not
  which path each receives.
- The pump grants only to waiters that have a live parked goroutine, so a lease is
  never stranded.

No broadcast wake is reintroduced: only waiters that actually receive a lease are
woken, so there is no re-scan storm on `adaptiveMu`.

## Qualification

The local download-to-upload handoff fixture (one session, eight streams, 30
local UDP resolvers with 12–15 ms added RTT, byte-verified) was run on both
branches in the same container:

| Local run | Download Mbps | Upload Mbps |
| --- | ---: | ---: |
| RC7 | 7.84 | 7.84 |
| RC8 | 14.9 | 14.3 |

RC8 upload rises from ~7.8 to ~14.3 Mbps, up against the 15 Mbps per-direction
pacing ceiling, with zero timeouts and zero retries — the dispatch stall is gone
and upload is now bounded by the pacer, not by admission. The full Go race suite
(`core`, `mobile`) and `go vet ./...` pass.

This fixture has no rate-limiting resolvers, so it measures dispatch efficiency,
not a physical-bearer rate. The remaining field check is to install the RC8
client and repeat the download-to-upload speed test on the same 30-resolver set
on Wi-Fi and cellular, watching whether upload now holds near its peak instead of
stalling, and whether loaded latency and byte integrity remain good.
