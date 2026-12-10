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
