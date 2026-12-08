# MultiDNS Rev4 RC10 candidate

Baseline: exact historical 0.3.5 source 1ee0ff4414529847d19643b51d68b879c37582a6. No replacement scheduler, second physical admission gate, or increase to historical server/client data credits. Rev4 adds an explicit authenticated session layer around the historical RPC engine, not the RC9 lab wrapper. The client and server share a 12-byte UID/SID identity, 4-byte packet number, independent AES-128-GCM directional keys and full 16-byte tags. The request carries the original 13-byte logical operation/stream/sequence/ack fields. DNS labels h4, p4 and r4 separate handshake, stateless diagnostics and data. A bounded replay window and response cache support identical hedge/TCP retry requests. Server stream namespaces are independent per authenticated session; exact duplicates do not execute twice. Up to ten distinct user credentials; 128 sessions globally and 16 per user; five-minute idle and 24-hour lifetime. On expiry/restart, reconnect rather than silently rekey active streams. Old protocol cannot authenticate to a Rev4 registry server. Explicit historical V1 client/server mode remains for controls.

New Android profiles select Rev4; UID is eight decimal digits; key is 32 hexadecimal characters (128-bit nonzero credential). Existing V1 profiles remain controls; explicitly edit or create a new profile, never reinterpret old credentials. The app preserves the 0.3.5 UI and scanner/transport implementation rather than transplanting the unrelated Rev3 scheduler. Disconnected health probes are authenticated without allocating per-resolver sessions. Debug snapshots identify Rev4 as 4.0.0-rc10. APK debug-signing upgrade compatibility is device-dependent.

## Install / update

Use trusted matching Linux artifact, verify SHA256SUMS independently, extract and run with explicit domain and listen address:
```
sudo bash install-rev4 t.example.com 192.0.2.10:53 10000001
```
The installer archives old MultiDNS files, generates a fresh 128-bit key, installs a root-only registry via systemd EnvironmentFile, binds explicitly, runs unprivileged with only bind capability, checks service PID stability, and prints UID/key only on success. It does not disable systemd-resolved or change DNS delegation/firewall. Failure restores the old config and binary. The original 0.3.5 release remains the reference; this is a field-test candidate only after all build and correctness gates pass.

For ordinary later upgrades, place a trusted unpacked server ELF in /tmp as root (not group/world writable). Then:
```
sudo multidns update
sudo multidns status
sudo multidns logs
```
Update selects newest compatible root-owned regular file by modification time. It checks ELF architecture and Go server build-info identity, excludes symlinks, client/scanner binaries and archives, and uses the matching root-owned /tmp/SHA256SUMS entry if present. A missing checksum is reported, not a proof of provenance. Explicit path and SHA-256 remain supported. Atomic binary replacement and PID stability check roll back on startup failure. Rollback is binary-only for ordinary upgrades; first-time protocol migration must use the installer's full configuration backup.

## Qualification limits
Auth primitives and runtime integration have explicit replay, binding, legacy rejection, user isolation, capacity and local byte-integrity tests. The historical transport's observed throughput is not automatically inherited: new framing changes useful upload room and encryption has CPU cost. No physical Wi-Fi or cellular result is claimed until matching RC10 artifacts pass local qualification and are measured against the immutable 0.3.5 field control. No RTT tuning or admission changes are promoted without matched evidence.
