# MultiDNS Rev3 UDP development checkpoint

Standalone authenticated UDP relay to one fixed operator-configured loopback
service. No DNS tunneling, VPN, arbitrary destination selection, ITOM adapter,
encryption, handshake, retransmission, or TCP fallback.

## Shared identity

ITOM's eight-digit decimal user ID is encoded as unsigned big-endian uint32.
A profile supports at most ten users. A new device association uses a nonzero
cryptographically random uint64 session ID. Credentials are 16 random bytes
(32 hex digits); HKDF-SHA256 with empty salt and context
multidns-direct/3/udp/auth derives a 32-byte working key. ITOM will use a
different derivation label. Credentials never travel in packets.

| Offset | Bytes | Field |
|---:|---:|---|
| 0 | 4 | User ID |
| 4 | 8 | Session ID |
| 12 | 4 | Unix seconds |
| 16 | 4 | Directional sequence, starting at 1 |
| 20 | 8 | First eight bytes of HMAC-SHA256 |
| 28 | Variable | Application payload |

HMAC covers ASCII multidns-direct/3/udp, direction byte (request 0, reply 1),
first 20 header bytes and payload. Default payload 1200 bytes; no truncation.
64-packet replay window, timestamp tolerance 15 seconds. Idle expiry minimum
31 seconds. The Linux server waits 31 seconds before binding on startup so
previously accepted timestamps expire with synchronized clocks; this does not
solve clock rollback or simultaneous servers sharing credentials. A fresh
session is required after idle expiry, network changes or sequence exhaustion.
Payload is authenticated, not confidential; only use generated diagnostic
data or an application that supplies its own confidentiality.

## Qualification status

Go client and Linux commands, Android echo screen and shared packet fixture
are source checkpoints. No verified build or real device qualification yet.
The previous TLS tests remain available in git history. Qualification uses manual workflow dispatch or an explicitly advanced
transport-v3-qualification branch; ordinary development pushes are source-only.
Artifacts are unpromoted diagnostics, not automatically published releases. The controlled paced echo suite measures verified round-trip delivered
payload under load; independent one-way goodput is still unverified. Complete those controlled tests, clock/restart review and Android
device validation before declaring field-ready.
