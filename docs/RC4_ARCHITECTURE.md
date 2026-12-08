# RC4 architecture and qualification

RC3 field observations: upload 0.31 Mbps, download 2.21 Mbps; idle/loaded RTT 61/84/63 ms. Jitter 30 ms. The snapshot combines TCP, UDP and multiple phases. It cannot establish sink delivery or a causal packet-loss rate.

RC4 keeps the DNS wire format, pacing and authorized transaction ceilings unchanged. It separates reliable byte accounting from datagram accounting and records stream retirement and reset outcomes across sessions. Stream context is per stream so a reset cancels its own destination dial/socket without tearing down unrelated streams. Idle historical samples use a neutral state; the display distinguishes observed loss, delay and cooldown. No status change is used to relax admission.

## ITOM architecture decision

Use a transport-independent application interface with distinct control and bulk roles. The application owns byte delivery, deduplication and deadlines. The bulk path should use a conventional authenticated TLS/QUIC or other approved direct connection to an owned endpoint, not rely on third-party DNS resolvers to carry sustained bulk data. Use ordinary DNS for resolution and diagnostics. Do not silently downgrade transport security or bypass network operator restrictions. If an approved bulk path is unavailable, report the capacity limitation.

At the current configured 500 transaction/s and 124 envelope payload bytes, the single-path theoretical upload ceiling is 0.496 Mbps before logical framing. RC4 does not attempt to exceed the configured budget. At least 1.5 Mbps both ways must be qualified on an authorized bulk transport with sink-verified bytes, bounded queues and measured loaded RTT. The bulk adapter is a separate implementation task and is not included in RC4.

## Accounting

Reliable submitted bytes include protocol stream metadata. Cumulative accepted and consumed bytes describe peer buffer and application read progress, not successful destination writes. Retired without cumulative ACK means unresolved at retirement, not proven lost. Datagram framed means local framing only, not delivered. The sum of cumulative acceptance, live pending bytes and retired unacknowledged bytes should reconcile with reliable submissions at quiescence. Independent atomic snapshots can briefly differ during active traffic. No secrets or payloads are exported. 

Server journal reports cumulative bytes accepted by destination TCP socket writes, bytes read from destination TCP sockets, bridge/dial errors and current sessions/streams every 30 seconds when active. These are aggregate local socket counters, not remote application receipts. UDP is excluded. No destination addresses, keys or payloads are logged.
