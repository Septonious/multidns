# MultiDNS — Rev4 RC11

Go DNS tunnel and Android VPN with resolver groups, profiles, authenticated
health checks and split routing. This branch is based on the requalified
historical 0.3.5 stream engine, with Rev4 authentication and independent
receive/transmit feedback. The historical control remains available at
commit `1ee0ff4414529847d19643b51d68b879c37582a6`.

Rev4 uses a per-user 128-bit root credential, eight-digit UID, random 64-bit
SID, authenticated handshake and independently derived directional AES-GCM
keys with full 16-byte tags. The server defaults to Rev4 only. Historical V1
is an explicit control mode (`-legacy-v1` on the server); it is not an
automatic downgrade and must not share Rev4 credentials.

## Build and qualify

Use Go 1.27.1, the compiler pinned by the qualification workflow:

```sh
go mod verify
go test -race -p=1 ./...
go vet ./...
bash scripts/build-binaries.sh
```

The Rev4 workflow also repeats integration tests, verifies Go formatting,
builds Linux AMD64/ARM64 and Android, runs local authenticated forwarding and
management smoke tests, and checks Android lint, unit tests, native alignment,
APK signing and artifact checksums. Debug APKs are field-test builds, not
Play Store releases. See [RC11 evidence and limitations](docs/REV4_RC11.md).

## Installation

Use the trusted matching Linux artifact. Verify the archive and extracted
SHA256SUMS before installing. The supplied installer archives the known
previous installation, binds to an explicitly configured address, generates
a random user credential, configures systemd, and restores the previous
installation on startup failure.

```sh
sudo bash install-rev4 t.example.com 192.0.2.10:53 10000001
```

The installer prints the UID and new credential once. The server registry
belongs in a protected environment file (see
[server.env.example](deploy/server.env.example)). Never put real credentials
in source or diagnostics. Use only DNS infrastructure you are authorized to
use; configure DNS delegation and UDP/TCP access separately.

For an existing Rev4 installation, use a trusted matching server binary and
`sudo multidns update` (newest compatible root-owned regular file in
`/tmp`) or pass an explicit binary path and verified SHA-256. An ordinary
update retains the existing user registry and supports binary rollback.
A full reinstall generates a new credential and is not required for RC10
to RC11. The server service must be active and an authenticated client probe
must succeed before field measurement.

## Client

Select Rev4 in the Android profile, with the assigned UID and 32 hexadecimal
characters from the server. RC10 and RC11 use the same production wire format.
The CLI provides a local SOCKS5 endpoint:

```sh
multidns-client -profile profile.json -listen 127.0.0.1:1080
```

Profiles use `protocol_version: 4`, `client_id` as the UID, and `key`
as the credential. Existing historical V1 profiles remain explicit controls.
Split routing applies ordered rules (domain suffix/exact, CIDR, port and
protocol); first match wins with `default_action` as fallback. Android
app exclusion occurs before destination rules.

## Transport

The shared read guard controls the existing receive credits without creating
a new queue or reducing the TX budget. Foreground promotion operates on queued
ordered reads, not by resending already admitted packets. Network changes
invalidate old feedback; established idle sessions receive bounded authenticated
keepalives. Historical upload pipelining, selective acknowledgement, reorder
bounds and UDP/TCP fallback remain. A server restart or exhausted session
requires reconnection; live stream migration across independent servers is
not implemented.

The detailed snapshot includes `receive_guard`, directional RX RTT/reference
and `invalid_reply_detail`. These cumulative diagnostics are not direct
packet-loss rates. Compare phase-aligned physical measurements under matched
conditions; the deterministic model and loopback tests cannot certify
cellular RTT. Historical performance and diagnostics documents describe
their original revisions and may not apply to Rev4.
