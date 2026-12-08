# MultiDNS rev3 UDP plan and source checkpoint

Rev3 will relay application datagrams over UDP to one operator-configured
loopback UDP service. The relay preserves payload bytes and datagram boundaries.
It uses per-packet authentication and has no encryption, handshake,
retransmission, or TCP fallback. The priorities are low RTT under load and
several Mbps of delivered traffic.

## Wire format

Each UDP datagram contains a 26-byte header followed by its application payload.
All integer fields are unsigned and big endian.

| Offset | Bytes | Field |
|---:|---:|---|
| 0 | 2 | User key ID, nonzero |
| 2 | 8 | Session ID, nonzero and generated with a cryptographic random source |
| 10 | 4 | Unix timestamp in seconds |
| 14 | 4 | Per-direction sequence number, starting at 1 |
| 18 | 8 | First eight bytes of HMAC-SHA256 |
| 26 | Variable | Application payload |

The HMAC covers the ASCII context string `multidns-direct/3/udp`, one direction
byte (0 for client requests, 1 for server replies), the first 18 header bytes,
and the complete payload. Each user has a distinct randomly generated 32-byte
key. The key stays in local configuration. The user ID selects it without
requiring the server to try every key.

Start with a 1,200-byte application payload limit. With the header, that's
1,226 bytes of UDP payload, or 1,274 bytes including UDP and IPv6 headers.
Measure path MTU before increasing the limit. The relay drops oversized
datagrams and counts them rather than forwarding a truncated message.

## Sessions and forwarding

- Create a random session ID for every device connection, including concurrent
  connections under the same user. The server indexes sessions by the pair
  of user and session IDs. It pins the session to the source IP and port of
  its first accepted packet. Reconnecting after a network change creates a
  fresh session. Clients verify both IDs on replies.
- Verify source scope, timestamp, and HMAC before opening a per-session
  backend socket. Keep the backend fixed by the server configuration.
  Dedicated connected UDP sockets ensure that delayed backend replies stay
  with their own sessions, including when clients share a public IP.
- Track a 64-packet replay window separately in each direction so duplicate
  packets can be dropped while allowing limited reordering. Accept timestamps
  within 15 seconds of the receiver's clock. Keep replay state through the
  full acceptance window, and create a fresh session before sequence wrap.
  Review replay handling across server restarts and clock changes before
  calling the protocol ready.
- Bound active sessions and socket buffers. Reuse receive buffers and keep
  writes bounded. Evaluate pacing and queue behavior under load before
  tuning buffer sizes. Report useful bytes, rejected and oversized packets,
  replay drops, socket errors, idle expiry, and active sessions.

## Remaining implementation

1. Complete the Go packet and server review. Review replay-state retention,
   idle expiry, concurrent-session cleanup, and behavior during packet loss.
2. Wire up the Linux commands. The server needs a UDP listen address, a fixed
   backend, an allowed source list, and a private user key file. The client
   needs the server endpoint and its own user ID and key. Replace file-stream
   semantics with datagram I/O and add a small echo diagnostic.
3. Replace Android's TLS and certificate flow with the UDP packet format.
   Verify it against shared Go/Android packet fixtures. Show delivered echo
   count, loss, and RTT. Keep address, key, and session details out of logs.
4. Replace the old TLS tests with UDP loopback tests for multiple users and
   devices, exact payloads, wrong keys, tampering, replay, loss, reordering,
   idle expiry, size limits, shutdown, and per-session isolation.
5. Update the manual qualification workflow for UDP. Compare direct UDP echo
   and relayed echo on the same controlled path. Measure upload and download
   separately and together under delay, loss, and a bandwidth cap. Record
   delivered Mbps, loss, p50/p95/p99 application RTT, and memory use with
   concurrent devices. As an initial target, qualify 5 Mbps each way with
   1,200-byte payloads, about 521 useful datagrams per second per direction.
   Measure interactive RTT under that load. Use 500 ms p95 as a ceiling on
   the declared initial fixture and report the relay's added RTT separately.
   Confirm with a real Android staging test before packaging.

## Checkpoint status

The Go packet codec and server relay are work in progress. The server has
source allowlists, per-user keys, session-to-source binding, per-session
backend sockets, replay windows, and counters. The Linux entry points,
Android app, and tests still target the previous TLS implementation. This
checkpoint is intentionally incomplete and has not been compiled or tested.
Ordinary pushes save source only. Qualification remains manual, and APK and
binary packaging are deferred until the implementation is ready.
