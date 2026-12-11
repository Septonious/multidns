# MultiDNS Rev4 transport — 4.2.3 (complete)

`4.2.3` promotes `4.2.3-rc8` to a release. It is the **same code and the same
Rev4.2 wire** as rc8 (which was wire-identical to rc5–rc7): no profile, key,
header, HMAC or XOR change, so a 4.2.3 client interoperates with the deployed
rc6/rc7/rc8 server and vice-versa. The server does **not** need to be rebuilt or
redeployed for this release.

## Final field evidence (34–35 resolvers, 123-byte upload chunks)

| Bearer   | Download peak | Upload peak | Upload (speedtest) | Loaded ping (ms) | Jitter |
| -------- | ------------: | ----------: | -----------------: | ---------------- | -----: |
| Wi-Fi    |     ~14 Mbps  |  13.3 Mbps  |      **12.8 Mbps** | 30 / 35 / 52     |   3 ms |
| Cellular |   ~14.6 Mbps  |   9.9 Mbps  |      7.68–8.27 Mbps| 54 / 62 / 98     | 12–14 ms |

Wi-Fi clears the 10 Mbps upload target with excellent, stable latency. This is
the closest to full field acceptance the transport has reached.

## Why cellular upload sits at ~8–10 Mbps — and why it is not a transport bug

Upload over DNS is query-rate bound: each query carries the 123-byte QNAME
ceiling, so throughput ≈ (in-flight queries × 123 B) ÷ RTT. The rc8 timeline was
analysed sample by sample through the upload phase on both bearers:

- **In-flight depth is nearly identical on both bearers** (~590 Wi-Fi vs ~650
  cellular at peak) and so is the active upload-stream count (~3.6). The only
  large difference is RTT: cellular runs 3–5× higher (~60–120 ms vs ~15 ms).
  Identical pipeline depth divided by a larger RTT is the whole throughput gap.
- At the cellular peak (9.9 Mbps) the application already offers ~800 in-flight
  chunks — essentially the bandwidth-delay product for 10 Mbps at ~80 ms RTT.
- The transport is **not** the limiter at that point. The admission queue is
  ~empty, the aggregate transmit guard makes **zero** cuts, the per-stream upload
  window is provisioned to ~1000 chunks, and **~270 clean, low-loss tx-capacity
  slots sit unused**. Nothing in admission, pacing, the AIMD controllers or the
  pump is throttling; there is simply no more application-offered work to place
  into the idle capacity, because the end-to-end app congestion window over the
  tunnel is itself RTT-bound.

So the remaining cellular gap is physics (RTT) plus resolver rate-limiting
(11–15 of 35 paths cross 10% loss under load and are parked from bulk), not a
scheduling defect. No dispatch, pacing or window change raises it. This was
verified rather than assumed, which is why 4.2.3 ships **no throughput knob
change**: the transport is already leaving the bearer, not the code, as the
bound.

## The only remaining levers (deliberately not taken)

Each would need a coordinated server redeploy and/or more resolvers, both of
which trade away the hard-won stability or were ruled out:

1. **Larger negotiated upload window.** `largeUploadWindow` (512) is a symmetric
   selective-ACK reorder bound — both ends must agree. The capability
   negotiation is a boolean, not a size, so raising it is a breaking wire change
   requiring simultaneous client+server deploy. Evidence says it would not help
   yet: streams use only ~200 of the 512 window they already hold.
2. **Lower per-query overhead / larger payload.** Also a wire change, and the
   8-byte HMAC is authentication, not slack.
3. **More resolvers.** Would raise aggregate clean capacity, but was explicitly
   ruled out, and the idle clean capacity above shows capacity is not today's
   bind on cellular.

These are recorded as future, server-coupled work — not regressions.

## Code state at completion

Audited for integration with the embedding host (itom):

- `gofmt`, `go vet ./...` clean; no `TODO`/`FIXME`/dead exported surface.
- Full `-race` suite green for `core` and `mobile`; the download-to-upload
  handoff fixture holds at the pacer ceiling with zero timeouts/retries.
- Public surface is a single [Client] with a standard `DialContext` dialer and a
  `net.Conn`-conformant `Conn`; `transport/v3/identity` and `transport/v4/*` are
  live dependencies, `transport/v2` is retained only for cross-version compat
  tests. A package doc (`core/doc.go`) documents the integration boundary.

The transport is considered complete for the Rev4.2 line. Wire-affecting
throughput work is gated behind a future protocol bump so it cannot be shipped
without redeploying the server in lockstep.
