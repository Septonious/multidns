# V3 direct carrier development candidate

The branch is moving from the TLS prototype below to authenticated UDP.
See the [rev3 UDP plan and checkpoint status](V3_UDP_PLAN.md) for the current
design and remaining work. The rest of this document describes the earlier
TLS checkpoint.

This is a new, standalone application transport to an explicitly configured endpoint, not a higher-rate DNS tunnel. V1 and V2 remain historical implementations on their existing branches. The v3 binaries do not import the old core. There is no custom encryption layer: standard mutual TLS authenticates peers and provides integrity. Each connection is one independent full-duplex stream. The kernel TCP stack handles congestion and retransmission. The server bridges only to one configured literal loopback service; the peer cannot specify arbitrary destinations.

Build the direct server and client from cmd/v3-server and cmd/v3-client. Both need operator-issued certificate material; the server must have a serverAuth certificate, and the client a clientAuth certificate. Trust is established by configured CA and hostname verification, not by accepting unverified certificates. The client transfers a file to the fixed service and writes its response to a new file. The separate Android v3 diagnostic app uses Android KeyChain for the client identity and an explicitly imported server CA. It sends a bounded echo payload to a controlled echo service. No VPN integration or ITOM adapter is included yet. No DNS forwarding or fallback is implemented by this carrier; DNS is not a bulk-data carrier here.

The manually dispatched GitHub Actions gate runs race tests, vet, and three loopback full-duplex qualification repetitions with four streams and interactive echoes. These are byte-exact localhost tests, not delayed/lossy network or cellular qualification. The complete planned test matrix, Android VPN integration, datagram interface, and RTT under real network conditions remain outstanding. Do not treat this as a qualified production release. The v3 server is not a drop-in replacement for the existing UDP/53 service or its update command.

## Development-only release policy

Ordinary pushes save source checkpoints. Run the qualification workflow manually when the source is ready for compilation and testing. Version is 3.0.0-dev, not a release candidate. Keep packaging disabled until the standalone application integration, actual managed-network qualification and device-level validation are complete. This branch is a fixed-service direct TLS implementation, not a replacement recursive-DNS data plane.

The fixed-service qualification suite tests four concurrent 2 MiB transfers, download/upload/idle/download transitions, destination-computed SHA-256 receipts, exact download bytes, application echo samples with a 30 ms service-side delay, resource reclamation, shutdown of stalled service sockets, and refusal of TLS configuration overrides. The delay is a fixture service delay, not a measured network RTT. The tests do not emulate cellular packet loss or prove Internet latency. The server separates intentional cancellation from handler failures. 

## Scope and next gate

ITOM integration is explicitly deferred to the future ITOM merge; it is not a standalone release prerequisite. Direct fixed-service bridges now default to a 60-second inactivity deadline, configurable with -idle-timeout. An idle expiry is classified independently of destination failures and shutdown cancellation. Successful socket writes renew the shared bidirectional deadline. The new network qualification uses Linux netem inside a fresh isolated namespace, with real TCP, synthetic latency/jitter/loss/rate limits and no external network targets. It is not a cellular field test. All packaging remains disabled. No recursive-DNS data carrier or general VPN is implemented by these changes.
