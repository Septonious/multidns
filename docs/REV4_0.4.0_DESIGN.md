# Transport 0.4.0 — resolver-scaling, lightweight envelope, cached qualification

Branch `transport-rev4-0.4.0`, based on `transport-rev4` (RC11 = historical 0.3.5
transport `1ee0ff4` + ITOM-compatible UID/session identity). This revision keeps
the ITOM user/session auth, removes per-packet encryption, and makes aggregate
throughput scale with the resolver pool instead of flattening at a fixed ceiling.

## Field baseline (from REV4_RC11.md)

- 0.3.5 Wi-Fi 17.4/6.50 Mbps @ 39/44/45 ms; 4G 8.47/4.07 Mbps @ 79/151/79 ms.
- RC10 Wi-Fi 17.1/5.77 Mbps @ 33/34/50 ms; 4G 9.89/3.69 Mbps @ 75/382/91 ms.
- Field pool ~24 groups / ~48 active resolvers.

0.3.5 is the best field-tested revision; 0.3.6–0.3.8 (on `main`) are a separate
line and are not the base here.

## Diagnosis — why more resolvers do not help

Every data exchange is gated by two global semaphores sized independently of the
resolver count (`core/client.go`, `core/admission.go`, `core/receive_guard.go`):

```
dataBudget = min(512, max(240, 64*len(pool)))   // saturates at 512 for >= 8 resolvers
readBudget = 160                                 // flat; receiveGuard ceiling is also 160
```

So 8, 20 or 50 resolvers all admit the same ~512 data / ~160 read exchanges at
once. Aggregate throughput ≈ concurrent_exchanges × payload / RTT, and
concurrent_exchanges is pinned — hence "20 and 50 resolvers were the same", and
~15 Mbps down / ~6 Mbps up regardless of pool size. Confirmed in the handoff log
(0.3.6: "the 512 global request ceiling constrain[s] upstream rates"; 0.3.7:
"many resolvers fail to scale beyond 10–15 Mbps"; RC11: "the hard ceiling remains
160 adaptive reads").

A naive fix (raise the flat cap to 1024) regressed before: it floods a few
recursors into loss before the per-path controllers react, and can overrun a
*shared upstream* that the independent per-path controllers cannot see.

## Principle

The per-path congestion controllers (`pathState.limit`, AIMD on loss/ACK-RTT,
ceiling 64) already bound each resolver correctly — a path's window only grows
after it sustains that load without loss/delay. The flat global semaphore is the
artificial throttle. The `receiveGuard` already implements the one thing per-path
controllers cannot: detecting a *shared/aggregate* bottleneck via sustained
full-reply delay and cutting a pool-wide limit. It was simply capped at a flat 160.

Fix = let the global budgets track real earned pool capacity, protected by
aggregate guards, instead of a constant:

1. Size the `dataSlots`/`readSlots` channels to a bounded hard max that scales
   with pool size (safety ceiling on goroutines/memory), not a flat 512/160.
2. Gate admission by the aggregate guards (receiveGuard for reads; a symmetric
   guard for writes) which grow toward the hard max while aggregate loss/latency
   is healthy and cut multiplicatively when it is not. This cannot flood: growth
   is earned, and shared-upstream overload trips the guard.

Acceptance: `go test -race ./...` + vet green; a 20-vs-50 resolver fixture shows
aggregate throughput *rises* with pool size; loaded RTT does not regress (the 4G
382 ms loaded-latency figure must not grow). Hard gate 5 Mbps bidirectional;
target ≥10 Mbps bidirectional with stable latency.

## Workstreams (all land in 0.4.0)

1. **Resolver-scaling budget** (`core/client.go`, `admission.go`, guards): the
   change above. Headline throughput unlock. [DONE — commit d85aef7]
2. **Larger downstream replies**: FOLDED into workstream 4. The real EDNS-framed
   ceiling is only ~835 B vs 768 B today (base64 ×1.333 + per-TXT length bytes +
   echoed QNAME + RR/OPT headers against the 1232 B budget) — ~8% download, 0%
   upload, and a blind global `chunkSize` bump perturbs a field-tuned constant and
   risks middlebox truncation that loopback cannot measure. The right home is
   per-resolver reply-size probing (workstream 4): learn each resolver's real max
   reply size and use it, rather than globally raising a validated constant.
3. **MAC-only envelope** (`transport/v4/wire`, `core/rev4_dns.go`): [DONE]
   AES-128-GCM (16-byte tag, 32-byte overhead) is replaced by an HMAC-SHA256
   authenticated envelope (8-byte truncated tag, **24-byte overhead**). HMAC is
   keyed by the first 16 bytes of the per-direction handshake-derived key, so the
   auth handshake (`transport/v4/auth`) is unchanged and client/server stay in
   step. Payload is XOR-masked in place with a per-packet mask (domain-separated
   SHA256 over key‖nonce-prefix‖packet-number), encrypt-then-MAC so the tag covers
   the obfuscated wire bytes. Keeps UID/session identity, 8192-entry replay window
   and request binding. The −8 bytes/frame land directly on the QNAME-bound upload
   budget (`uploadCapacity` reserves `wire.Overhead`); per-packet AES is gone.
   The wire deliberately does NOT interoperate with the GCM RC11 wire — guarded by
   `TestRev4MacOnlyDivergesFromGcm`. NOTE: no tunnel-payload confidentiality;
   application TLS still protects content; the XOR mask is anti-fingerprint only
   (keeps wire bytes high-entropy, as GCM did for free). Deliberate per-user
   requirement ("minimise encryption … we don't need it").
4. **Cached per-resolver capability probing + qualification**: a fast automatic
   probe sweep that learns each resolver's limits — max sustainable in-flight /
   QPS, max reply size, loss/latency knee — run on first startup and whenever a
   new resolver is added. Cache the profile keyed by resolver address, persisted
   until that resolver leaves the list, so repeat sessions skip re-probing. Pace
   each resolver to its measured sustainable rate: squeeze the maximum without
   overloading or driving it into loss-collapse. These learned limits are what the
   scaling budget sums over. For ITOM integration: let the server compute profiles
   once and hand them to new clients in the handshake/profile so clients do not
   waste startup time re-probing. (Mechanism to be finalized when this stage is
   built; profiles must stay advisory — a client still backs off on live loss.)

## Versioning

`TransportVersion` is now `4.1.0-rc1` (was `4.0.0-rc11`). The envelope change is
not wire-compatible with GCM Rev4 peers, so this is a minor bump (Rev4 identity
retained, lighter wire + scaling). Server and client must update together.

---

## Appendix A — Workstream 4 design: cached per-resolver qualification

This is the detailed plan for workstream 4, the piece to build carefully. The
headline finding from grounding it in the existing code: **the measurement
already exists and the application path is already wired.** Workstream 4 is
automation, caching, budget-coupling and (for ITOM) distribution — not a new
probing engine. This keeps it low-risk.

### What already exists (build on, do not rewrite)

- `ResolverSettings{MTU, UploadMTU, TXWorkers, RXWorkers}` per resolver, stored
  in `Profile.ResolverSettings[addr]` and already JSON-persisted with the profile.
  `config.go` normalises/prunes it on load.
- `Client.FindOptimalParameters` (`core/tuning.go`) already measures, per
  resolver, over an authenticated `opTune` probe with deterministic incompressible
  payload: the largest full-success **reply size** (sweep 512/768/900/1024/1232 —
  this is workstream 2, done per-resolver and already reaching the 1232 ceiling),
  the largest reliable **upload size**, and the best stable **TX and RX worker
  counts** by ramping 1→64 and rejecting the first step that adds loss or crosses
  the loaded-RTT knee (`stableWithin`). Output: `map[string]ResolverSettings`.
- Application is already wired: `pathCeiling(addr)` returns
  `max(TXWorkers, RXWorkers)` as the per-path AIMD ceiling when known (else 64);
  `readCapacity`/`downloadCapacityMTU` and `udp_transport` honour `MTU`; bulk and
  admission read the settings. **Populating `ResolverSettings[addr]` is sufficient
  to make every live controller use the learned limits.**

So workstream 2 is effectively subsumed here: per-resolver reply-size is already
measured; it just needs to be auto-applied via the cache instead of requiring a
manual tuning run.

### The five gaps to close

1. **Fast automatic probe, built only on demand.** Add a fast variant of
   `FindOptimalParameters` (fewer sizes, short counts, resolvers probed in
   parallel, bounded wall-clock). It runs **only** in two cases: the cache has no
   entry for a resolver (first time that resolver is seen), or the instability
   trigger below fires for it. Never a blanket re-probe on connect — a normal
   connect inherits existing values and probes nothing. Keep the existing thorough
   sweep for explicit tuning.
2. **Auto-apply as advisory ceiling.** Today tuning is "recommendations, never
   silent edits." The user explicitly wants automation, so reverse that *for the
   learned values only*: apply measured settings as the **starting ceiling**, with
   the live AIMD controllers and guards still free to back off below them on real
   loss. Settings are advisory ceilings, never floors — this honours both "squeeze
   the maximum" and "be careful not to overload it." (This policy reversal is the
   first decision worth a human confirming.)
3. **Server is the authoritative store; client cache is a warm fallback.** Both
   the resolver list and the per-resolver qualification caches live on the server,
   keyed by resolver address. On connect the client receives the current list and
   cache and uses them as-is. The client-side `ResolverSettings` map is a warm
   fallback for first contact or offline use, not the source of truth. An entry is
   built only on a miss (resolver absent from the cache) or the instability trigger;
   it lives "until the resolver leaves the list," so pruning follows the server's
   list. A small freshness stamp lets a resolver whose network moved be re-probed.
4. **Budget sums learned ceilings.** The 0.4.0 scaling budget (workstream 1)
   currently sizes the aggregate from a `64·n` heuristic. Change it to sum
   `pathCeiling(addr)` over the pool: this degenerates to the present behaviour
   when uncached (ceiling defaults to 64) and becomes exact once probed — "these
   learned limits are what the scaling budget sums over." Small, testable, and the
   natural coupling of #1 and #4. **Safe to land ahead of the rest** because it is
   backward-compatible with an empty cache.
5. **ITOM server-side precompute + distribution.** The server owns the resolver
   list and runs qualification centrally, then hands each client the list plus a
   `map[string]ResolverSettings` so clients skip probing entirely on the normal
   path. The `HelloV4` handshake already carries a client→server `Receive` limit;
   the symmetric server→client list+cache blob is the vehicle. Deliver it either in
   the profile the client already receives, or as an additive, **versioned,
   optional** field in `WelcomeV4`/a post-handshake control frame — same discipline
   as the envelope change: additive, version-gated, advisory, and a client still
   backs off on live loss. (This is a wire addition and the second decision worth a
   human confirming before implementation.)

### Configuration & distribution model (accepted — build target)

The standalone MultiDNS app no longer takes a manual server + resolver entry.
Instead:

- **Server import link, per user.** The user pastes one link that encodes the
  server (domain/endpoint), their user identity (ITOM-compatible UID + credential
  from `transport/v3/identity` — reused, not new), and a **hardcoded bootstrap
  resolver list**. Parsing the link yields a ready `Profile`. This is the only
  thing the user configures.
- **The resolver list is server-owned.** The link's hardcoded resolvers are a
  bootstrap so the client can connect immediately; the authoritative list lives on
  the server and is fetched **every startup**. Likewise the qualification caches.
- **Never deferred, never blocking.** On connect the client boots on the link's
  bootstrap resolvers at once, fetches the server's current list + caches
  concurrently, and applies the delta by surgically re-seating only the resolvers
  that changed (added/removed/re-rated) — the user's tunnel is up before the fetch
  returns. If the fetch fails, the client keeps running on the bootstrap list and
  its last-known local cache.
- **Caches are built on demand, not every startup.** Fetching the server cache
  every startup does not mean *re-probing* every startup: the client probes a
  resolver only on a cache miss (server had no entry and none is stored locally) or
  on the instability trigger, then reports the result upstream so the server cache
  and other clients inherit it.

So "updated every startup" = the client pulls the current server-owned list+cache
each connect and applies it live; "never deferred" = applied as it arrives over an
immediate background fetch, not postponed; "not re-probed every startup" = probing
is still lazy (miss/instability only).

This makes gap 5 (server→client list + cache distribution) a MultiDNS build target,
not just an ITOM-future item — it reuses the ITOM-compatible identity but is a
MultiDNS server/client feature. The ITOM product (IMAP transport) remains on hold;
only its identity format is reused here.

### Suggested landing order

4 (budget sums ceilings — safe, immediate; **done**) → import-link codec (client
config; **done**) → 5 (server-owned list + cache distribution, wire addition, with
its own version gate) → 1+2 (active qualification, scoped per the findings below) →
app wiring.

### Implementation status and anchors (as built so far)

**Done & CI-green on `transport-rev4-0.4.0`:** WS1 scaling, WS3 MAC-only envelope,
gap 4 (`poolConcurrencyBudget` sums `pathCeiling`), the WS8 overlay
(`core/qualification.go`: `resolverSettings(addr)` + `qualified atomic.Pointer`,
six readers rerouted), and the import link (`core/link.go`,
`mobile.ProfileFromLink`, `multidns-client -link` / `-make-link`). The standalone
VPN is field-testable now: mint a link, import, connect; it gets scaling + envelope.

**Two findings that re-scope active qualification (gaps 1–2):**

- Reply/upload size is a single *global* value per client (`readCapacity` and
  `uploadSize` take the pool-min MTU; the client sends `readCapacity()` at stream
  open and the server caps `st.readSize` to it). It is already maxed (1232) by
  default, so per-resolver `MTU` probing can only *lower* the whole pool to its
  weakest member — double-edged, not a win. Active reply-size probing is therefore
  **not** worth doing globally; only per-resolver *concurrency* (`TXWorkers`/
  `RXWorkers`, which feed `pathCeiling` per path and the budget) is purely additive.
- The per-path AIMD already ramps toward the ceiling and backs off on loss, so the
  active qualifier's remaining value is faster convergence + precise budget + a
  persistable record — useful but incremental, against the cost of a background
  prober on the live client. Scope active qualification to concurrency only, gated
  behind an explicit `EnableQualification()` (so tests/scan/latency clients are
  never perturbed), and persist its results as the warm-fallback cache.

**Anchor for gap 5 (server-owned list + cache distribution):** the live re-seat
machinery already exists — `maintain()` (`core/adaptive.go`) re-measures health
every 2 s and calls `regroup()` (rebuilds `c.groups`/`c.spares` from
`healthSnapshot()` under `adaptiveMu`) when `Profile.Automatic` is set. So the
distribution layer does **not** need bespoke live-mutation: add an `opCatalog`
(next free Rev4 op after `opTune`=9) request/response carrying the server's
authoritative resolver list + cache JSON; on the client, merge the list into the
health universe and the cache into the overlay, set `Automatic` so the existing
`maintain`→`regroup` loop folds the changes in on its next tick, and treat any
catalog failure as non-fatal (keep the bootstrap list). The server gains an
admin-configured resolver list (a `cmd/server` flag/env) and an `opCatalog`
handler in `rev4_server.go`. This is the one remaining wire addition; it is behavior-
changing (enables `Automatic` grouping) and server-side, so it is built as its own
version-gated unit rather than rushed, exactly as the envelope change was.

### Future extension — dynamic requalification feedback loop

Qualification is not one-shot. A resolver that passed its initial probe can
degrade later (operator rate-limit kicks in, upstream congests, route changes).
Extend the cache into a closed loop:

1. **Trigger on live degradation.** When a qualified resolver exhibits sustained
   packet loss or repeated disconnections (the per-path AIMD/guards already
   observe this — reuse their loss/cut signals rather than add new counters),
   mark it for requalification instead of merely backing off in-session.
2. **Requalify, then step down on confirmation.** Re-run the probe. If it returns
   the same ceiling the resolver previously held, that ceiling is no longer
   reliable under current conditions, so record it **one step lower** (next rung
   down on the worker ladder / reply-size sweep). This damps oscillation: a
   resolver that keeps failing at its rated level is pinned below it, not endlessly
   re-probed to the same failing value.
3. **Report upstream so peers inherit it.** The client reports the revised profile
   to the ITOM server, which rewrites its qualification cache. New clients then
   receive the corrected (lower) values in their handshake/profile and never
   repeat the overload the first client discovered. This is the write-side of gap
   5's server→client distribution: gap 5 ships server-measured profiles down;
   this ships client-observed corrections back up, with the server as the merge
   point across the fleet.

Safety: corrections only ever ratchet a resolver **down** automatically; raising
it back up requires a fresh clean requalification (or a cooldown), so a transient
bad spell cannot be exploited to inflate a resolver's rated capacity, and a
malicious client's report can only lower throughput for a resolver it already
shares, never raise load on it. Server-side, treat client reports as advisory
input to an aggregate (e.g. median/quantile across reporters), never a single
client's word, so one client cannot move the fleet cache on its own. (Future —
builds on gaps 1–5; not part of the initial 0.4.0 cut.)

#### Refresh cadence and mid-session updates

Keep the client side fast and simple:

- **Inherit on connect; never re-probe on connect.** At each session
  initialization (every time the user presses connect) the client receives the
  server's current resolver list and qualification cache and uses them as-is. It
  runs no requalification sweep on the connect path — that would add a probing
  delay for no reason when the server already holds current values. Probing is
  built lazily only on a cache miss or the instability trigger (gap 1), so a normal
  connect is just: receive list + cache, apply, go.
- **Do not gate startup on the cache fetch — overlap them.** Receiving the server
  cache must not delay resolvers coming up. Values rarely all change between
  sessions, so bring **every** resolver up immediately using its last-known local
  values (or the 64/48 defaults for a never-seen one), and fetch the server
  cache concurrently. When it arrives, diff it against what each resolver is
  already running and re-seat **only** the ones whose values actually differ, via
  the same surgical per-resolver reconnect used for mid-session updates — every
  unchanged path, and the user's tunnelled streams, stay up untouched. The connect
  path therefore has zero network round-trip on the critical path: the tunnel is
  usable the moment resolvers boot, and the (usually small) cache delta is applied
  in the background. This makes connect-time inheritance and mid-session updates
  one mechanism: "apply a cache delta with surgical reconnect," run once at boot
  against local values and again whenever the server pushes a change.
- **Fall back to stored values when the cache cannot be fetched.** If the server
  cache is unreachable or the fetch fails, this is a no-op, not an error: the
  resolvers are already up on their previously stored local values and simply stay
  there until a later fetch or server push succeeds. This requires the client to
  persist its last-known cache across sessions (the warm fallback of gap 3), so a
  server round-trip is never on the path to a working tunnel — the client degrades
  to its last good values rather than stalling or falling back to blind defaults
  for resolvers it has already qualified.
- **Server-initiated mid-session update.** During an active session the server may
  send a small control message carrying revised per-resolver settings (the merged
  fleet correction from the requalification loop above). It is an additive,
  version-gated, authenticated control frame — same discipline as every other
  Rev4.1 wire addition.
- **Surgical reconnect — affected resolvers only.** Applying an update must not
  bounce the tunnel. Only resolvers whose settings actually changed re-establish
  (re-open their socket / re-seat their path ceiling and reply-size); every other
  path, and the user's TCP streams over the tunnel, stay up untouched. New ceilings
  apply to subsequent admissions; in-flight exchanges on the affected paths drain
  normally. The aggregate budget is recomputed from the new summed ceilings
  (`poolConcurrencyBudget`) when a path re-seats.

This keeps the common case trivial (connect → inherit server values) and the live
case minimal (change a few resolvers without a reconnect storm), while all the
heavy measurement stays on the server or in the background loop, never on the
connect path.

## Appendix B — Exportable diagnostics archive

Field testing needs the detail of `StatsJSON` in a form a tester can capture and
hand back, over time rather than a single frame. The client carries a bounded
`DiagnosticsRecorder` (a time-ordered ring of `StatsJSON` snapshots) that samples
while diagnostics capture is on. Export assembles a ZIP via
`Client.WriteDiagnosticsArchive`:

- `manifest.json` — schema version, build/platform/transport, session length and a
  **credential-redacted** profile (domain, UID, resolver list — never the key).
- `timeline.jsonl` — one `StatsJSON` snapshot per line, stamped with elapsed ms, so
  per-resolver capacity / loss / goodput can be plotted across the session.
- `final.json` — the last full snapshot.
- `summary.txt` — a human-readable throughput + per-resolver table that auto-flags
  the likely limiter (small upstream payload, in-flight far below budget, read
  capacity collapse, lossy resolvers).

Surfaces: `Engine.ExportDiagnosticsBytes` (Android SAF writes the bytes to a chosen
`.zip`; the Resolvers screen's Debug card has an **Export diagnostics (.zip)**
button) and the Linux `multidns-client -diag`, which records and writes an archive
on `SIGUSR1` and at exit. No snapshot or manifest ever serializes `Profile.Key`.

## Appendix C — Upload window scaling (4.1.0-rc2)

Field data (12.4 Mbps down / 2.84 up on cellular) showed download at target but
upload lagging. The upstream payload is fixed near the DNS query-name ceiling
(~109 B/query for `t.atmosl.ink`: 24-byte envelope + 13-byte RPC header + payload,
base32-encoded into a ~252-char QNAME), so upload throughput is governed by how
many write-queries per second the pool sustains — i.e. in-flight concurrency, not
per-query size.

A single upload flow rides one stream, and its in-flight concurrency was clamped by
a flat `largeUploadWindow = 256` (both the client window ceiling and the server's
selective-ACK reorder bound), even though the shared term `share = capacity+2`
already scaled with summed per-path write capacity. So with 50 good resolvers
(summed write capacity ≈ 650) the upload still capped at 256 — upload did not scale
with the pool the way the summed download budget does.

rc2:
- `window(opWrite)` lets the ceiling scale with summed write capacity (its ramp cap
  is raised for writes), the upload analogue of the summed download budget.
- `largeUploadWindow` 256 → 512 raises the selective-ACK reorder bound symmetrically
  (both ends), so a single upload flow can hold up to 512 in-flight queries when the
  pool supports it. Per-path AIMD still caps each resolver, so a small or lossy pool
  keeps a small window (no regression, no over-commit).

Wire-breaking (reorder bound is symmetric): client and server must both run rc2.

## Appendix D — Loss-aware bulk dispatch (4.1.0-rc3)

rc2 confirmed download scales (field: ~12 Mbps, in-flight ~250) but upload stayed
~2.3 Mbps. The rc2 archive settled the question: upload was never window-bound.
Mid-transfer in-flight reached 150–340 while `active_uploads = 4`; the limiter was
**sustainable query rate**, and it collapsed because ~7 of 20 resolvers (notably the
Yandex `77.88.8.x` set) ran 17–30% packet loss. Independent testing confirmed those
resolvers rate-limit: their low idle RTT (~35 ms) hides a hard throughput cap, past
which they drop queries.

The bulk dispatcher is a deficit-weighted round robin. Each eligible path accrued
`weight = (limit − flight) / rtt` into a per-path deficit, and the highest deficit
won the next query. Loss was absent from the weight, so a rate-limited path — low
RTT, some window — accrued deficit quickly and was *guaranteed* periodic bursts.
Each burst overran the resolver's cap, timed out, fired hedges, and tripped the
AIMD window cut, which is shared across the flow. Upload in-flight therefore
sawtoothed (51 ↔ 340) instead of holding near the window, and the pool spent its
budget on queries that never landed.

rc3:
- `pathRecentLoss(p)` reads the path's rolling 128-sample outcome window (once ≥32
  samples exist). Rate limiting surfaces here as sustained loss even while idle-load
  RTT stays low.
- Bulk dispatch **parks** any path at or above `bulkLossGate` (12%) — but only while
  at least 3 clean paths remain and clean ≥ lossy, so a uniformly lossy network is
  never starved. Parked paths stay available for foreground queries and hedges.
- The deficit weight becomes `(limit − flight) · (1 − loss) / rtt`: paths accrue
  dispatch turns in proportion to what they actually deliver, not their deceptively
  low RTT.

Not wire-breaking: the frame format is unchanged from rc2. The version bump to rc3
tracks the client routing behaviour and keeps the packaging/version pins in step.
A fully healthy pool (loss = 0) dispatches exactly as before.

## Appendix E — Mobile hardening (4.1.0-rc4)

rc3 field data (two bearers, same pool): WiFi upload cleared the gate at 6.58 Mbps
(timeouts fell from rc2's 3–7% to <1%), confirming the loss-aware routing. Three
issues remained, all addressed here.

### 1. Phantom upload (local bufferbloat)

After a speed test's upload phase ended — even after its app was closed — upload
continued ~45 s at 2–7 Mbps. Counters proved it genuine in-order data draining
(+18–23 MB, retries <1%), not a loop: a fast local socket poured tens of MB into
the local tun→hev→SOCKS→kernel buffer chain far faster than the few-Mbps tunnel
drained it, and the backlog drained long after the UI "finished". Fix: bound the
SOCKS-accepted upload socket's receive buffer (`SO_RCVBUF`), so TCP flow control
pushes back on the app at the tunnel's real rate. The bound propagates up the whole
local chain (a full receive window stalls hev, which stalls the tun queue, which
stalls the app). 256 KiB default, 128 KiB on cellular. The hev internal
`tcp-buffer-size` knob was considered but left alone — its support is unverified and
the receive-buffer bound already applies the backpressure.

### 2. Routing leak

One resolver held 29% loss yet still drew ~6.4k upload queries, because the linear
delivery penalty was out-weighed by its low RTT, and the park gate (`healthy ≥
lossy`) flapped when lossy paths momentarily tied the clean count. Fix: square the
delivery factor in the dispatch weight, and latch parking with hysteresis — a path
parks at ≥12% loss and is only readmitted under 8%, so a resolver that is lossy only
when flooded does not flap back the instant parking lets its measured loss decay.

### 3. Cellular upload ceiling (RTT-bound)

Cellular upload sat ~3.1 Mbps with timeouts <2% — not loss-bound but RTT-bound: its
44–72 ms base RTT (≈2× WiFi) halves queries/sec at equal in-flight, and the soft
delay cut (`txRTT > minRTT + 30 ms`) read baseline carrier latency as queue growth
and capped per-path windows, so summed write capacity (and thus the upload window)
stayed low. Fix: a **bearer signal** (`cellular`/`wifi`/unknown), plumbed from
Android's `ConnectivityManager` through the mobile engine and refreshed on handover.
On a clean (`≤2%` loss) cellular path carrying bulk, the delay-cut latency target is
widened ×3 (`minRTT + ~90 ms`), letting the window grow over the carrier's baseline
RTT. Loss cuts and the absolute loaded-RTT guard still bound it, and local
bufferbloat is bounded by (1), so the latency downside is contained. WiFi,
interactive, and lossy paths are unchanged.

Not wire-breaking: frame format unchanged from rc2. A WiFi/unknown-bearer session
with a healthy pool behaves exactly as rc3 did.

## Appendix F — Efficiency pass (4.2.0-rc5)

rc4 cleared the 5 Mbps gate on both bearers. A trace-derived audit of the rc4 field
archives then quantified what was left on the table. rc5 is the last transport
revision before ITOM reintegration and closes those gaps. Two of the four changes
are pool- and bearer-independent (they raise the bytes each query carries, or stop
a cut from firing spuriously), so they compound with the rc2–rc4 routing work rather
than overlapping it.

### 1. Per-query wire overhead: 37 B → 23 B (wire-breaking)

Upload is QNAME-bound: every query's framing is overhead subtracted from the base32
payload budget. rc4 spent 37 B/query — a 24-byte envelope (UID 4 + session 8 + packet
number 4 + HMAC 8) and a 13-byte RPC header (op 1 + stream 4 + seq 4 + ack 4) — so an
upload query packed ~109 application bytes. rc5 cuts framing to 23 B, lifting payload
to ~123 B (**+12.8%**, identical on every bearer and pool size):

- **Envelope 24 → 16 B** (transport/v4/wire, "Rev4.2"). The full 12-byte compact
  identity on every data frame was redundant with the per-session HMAC, which already
  fails closed on a frame sealed under another key. The on-wire routing identity is
  reduced to a 4-byte session tag (the low word of the SID), which the server indexes
  to pick the receiver before authenticating; the 32-bit packet number (anti-replay +
  response binding) stays. Key derivation never used the header layout, so the
  handshake packets are untouched.
- **RPC stream id 4 → 2 B.** Streams are bounded by `maxStreams` (1024); two bytes
  carry that with wide margin.
- **RPC ack dropped from upload frames (−4 B).** The selective-ACK only ever
  acknowledged the *download* direction, and it is carried redundantly on the
  continuous opRead flow, so an upload (opWrite) frame never needed it. Upload
  progress is driven by the frame's own `Seq` and the server's write window, not the
  ack; download-buffer reclamation continues on opRead's ack and the control frames.
  The ack remains an optional field (an op-byte flag) on the frames that do carry it.

This is an intentional, incompatible wire change; the transport version bump keeps
client and server on one revision. Backward compatibility is not a goal for the
experiment.

### 2. Spurious delay-cuts on clean paths (bearer-general)

The WiFi upload trace sawtoothed: in-flight collapsed ~500 → ~50 and rebuilt
repeatedly, with timeouts at a few tenths of a percent. A loss cut is ×½ and cannot
produce a 10× drop; the signature is the *soft delay cut* firing ~10× in a row on a
path that was plainly sustaining 500 in-flight. rc4 had given the delay cut more slack
on clean **cellular** bulk only; WiFi and low-pool paths kept the tight target and so
cut on ordinary queueing/jitter, leaving upload utilization at ~57–65% of the
demonstrated peak. rc5 generalizes the slack to any clean bulk path and widens the
*whole* soft allowance (both the latency-target and the jitter terms), bearer-aware:
cellular ×3 (deep buffers, high baseline), WiFi/wired ×2 (shallower). The gate is
unchanged (bulk, ≥32 samples, ≤2% loss); the hard loaded-RTT guard, the loss cuts, and
the bounded local receive buffer still bound the downside. This is why rc4's 30-resolver
run already looked best — a larger pool statistically masked the sawtooth; rc5 fixes the
cause, so the ≤22-resolver field regime recovers an estimated +29–39%.

### 3. Hedge suppression on bulk upload

~3% of bulk-upload queries were latency hedges — duplicates sent when the primary ran
past ~RTT+50%. Under a deep upload window a query routinely waits its turn behind many
others, so that threshold tripped on ordinary queueing and duplicated wire the path was
already carrying. rc5 pushes the bulk-upload hedge out to the stall boundary
(~0.6× timeout), so only a primary that has genuinely gone silent gets a backup;
ordinary losses are recovered by the retry loop and the selective-ACK window, and slow
or lossy paths are shed by parking. Download (opRead) hedging — which the traces showed
healthy — is unchanged.

### 4. Bearer in the diagnostics manifest

The detected bearer was only inferable from behavior. rc5 records it
(`profile.bearer`) in `manifest.json` and the summary, and bumps the archive schema to
2, so future traces are self-describing.

## Appendix G — rc5 WiFi regression and revert (4.2.1-rc6)

rc5 field-tested as a **WiFi upload regression**: 3.07–5.39 Mbps with one outright
test failure, versus rc4's 8.2. Cellular was unaffected (6.38, cleared the gate).
The traces (now bearer-tagged) showed the mechanism unambiguously:

- WiFi in-flight climbed to ~800 (rc4 held it ~400), then the uplink dropped a whole
  burst — a single 2 s sample logged ~600 timeouts and ~580 retries — after which
  in-flight collapsed to ~50 and the flow limped at 2–3k q/s for the rest of the run.

Two rc5 changes compounded to cause it, and both were reverted:

1. **The WiFi delay-slack (change 2) was wrong.** The audit read rc4's WiFi in-flight
   sawtooth as spurious delay-cutting; it was the opposite — the tight delay cut was
   holding the window just **below WiFi's shallow-uplink loss cliff**. Widening it ×2
   let the window overshoot into the regime where the uplink drops bursts. The slack
   is now cellular-only again (cellular has the deep carrier buffers it was built for).

2. **The bulk-upload hedge suppression (change 3) was wrong.** Those hedges are not
   wasted wire on a lossy link — they are the **fast loss recovery** that keeps the
   ordered upload window advancing. Pushing the hedge to the stall boundary meant each
   dropped chunk waited a full timeout, head-of-line-stalling the whole flow. The
   aggressive bulk-upload hedge is restored.

Kept from rc5: the per-query **wire overhead cut** (change 1, +12.8% payload, bearer-
independent, validated on cellular and loopback) and the **bearer manifest field**
(change 4). rc6 is wire-compatible with rc5. Lesson recorded: the per-bearer upload
ceiling is **loss-bound on WiFi**, not controller-bound — the rc4 congestion behavior
is at the right operating point there, and the real remaining lever is the wire
efficiency, not a looser window.
