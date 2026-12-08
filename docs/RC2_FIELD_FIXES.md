# RC2 field fixes

RC1's server can refuse new handshakes once its 64-entry session table fills. Each prior latency diagnostic created a full session and retained it until idle expiration. RC2 uses a domain-separated stateless authenticated challenge/response for diagnostics, with no allocated stream or session. The diagnostic only proves an authenticated server reply, not bulk transport availability. Empty abandoned sessions expire after 60 seconds; admission saturation is logged at a bounded rate.

Manual tests permit up to four concurrent operations and at most four dispatches per second, subject to the configured lower QPS and concurrency ceilings. Live startup uses the existing admission controller for initial observations, one per path per network epoch, rather than a separate unaccounted burst. Successful connection readiness does not wait for all paths. An unsampled path is not a failed path.

Two-path racing is opt-in via race_resolvers (default false). Existing QPS and wire ceilings remain unchanged; no field throughput guarantee is implied. At a 1000 physical QPS ceiling and 124-byte payload, single-path upload cannot exceed 0.992 Mbps even before other overhead. A 1.5 Mbps bidirectional qualification must use explicitly authorized infrastructure with independently measured capacity and report verified sink bytes, not attempted bytes.

Upgrade server and Android together to enable the stateless diagnostic. The v2 data envelope remains unchanged. No v1 fallback.
