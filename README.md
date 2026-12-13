# MultiDNS 4.2.4-rc5

This field candidate updates the Android and Go clients. The existing 4.2.3
server, profiles and credentials remain compatible. Use the Android artifact
from this branch's Rev4 qualification run. The repository's historical
`dist/` directory does not track candidate builds.

[RC5 upload ramp and field plan](docs/REV4_RC_4.2.4_RC5.md) ·
[RC4 cellular uploads and field plan](docs/REV4_RC_4.2.4_RC4.md) ·
[RC3 upload recovery and field plan](docs/REV4_RC_4.2.4_RC3.md) ·
[RC2 speed tests and field plan](docs/REV4_RC_4.2.4_RC2.md) ·
[RC1 analysis](docs/REV4_RC_4.2.4.md) ·
[4.2.3 release notes](docs/REV4_COMPLETE.md)

MultiDNS is a Go DNS tunnel and Android VPN with resolver groups, profiles,
authenticated health checks and split routing. Rev4.2 authenticates messages
and checks for replay. It provides no payload confidentiality. Use end-to-end
encryption such as HTTPS for sensitive traffic. Keep legacy V1 credentials separate.

## Build and qualify

The qualification workflow pins Go 1.27.1.

```sh
go mod verify
go test -race -p=1 ./...
go vet ./...
bash scripts/build-binaries.sh
```

The Rev4 workflow also repeats integration tests, verifies Go formatting,
builds Linux AMD64/ARM64 and Android, runs local authenticated forwarding and
management smoke tests, and checks Android lint, unit tests, native alignment,
APK signing and artifact checksums. Debug APKs are intended for field tests.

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
use. Configure DNS delegation and UDP/TCP access separately.

For an existing Rev4 installation, use a trusted matching server binary and
`sudo multidns update` (newest compatible root-owned regular file in
`/tmp`) or pass an explicit binary path and verified SHA-256. An ordinary
update retains the existing user registry and supports binary rollback.
A full reinstall generates a new credential. Before measuring, check that the
service is active and an authenticated client probe succeeds.

## Client

Select Rev4 in the Android profile, with the assigned UID and 32 hexadecimal
characters from the server. The CLI provides a local SOCKS5 endpoint.

```sh
multidns-client -profile profile.json -listen 127.0.0.1:1080
```

Profiles use `protocol_version: 4`, `client_id` as the UID, and `key`
as the credential. Existing historical V1 profiles remain explicit controls.
Split routing applies ordered rules (domain suffix/exact, CIDR, port and
protocol). The first match wins with `default_action` as fallback. Android
app exclusion occurs before destination rules.

## Transport

The shared read guard controls the existing receive credits without creating
a new queue or reducing the TX budget. Foreground promotion operates on queued
ordered reads, not by resending already admitted packets. Network changes
invalidate old feedback. Established idle sessions receive bounded authenticated
keepalives. Historical upload pipelining, selective acknowledgement, reorder
bounds and UDP/TCP fallback remain. A server restart or exhausted session
requires reconnection. Live streams stay on one server.

The detailed snapshot includes directional pacing, ordered upload stalls
and late primaries. Compare counter changes over the transfer interval.
Historical diagnostic documents describe the versions they tested.
