# MultiDNS 4.2.4-rc10

This field candidate targets Android ARM64 and Linux amd64. It keeps the
Rev4.2 wire format and existing Rev4 credentials. The app and packaged server
accept Rev4 only. Existing 4.2.3 Rev4 servers can remain in place.

RC10 adjusts how many new writes the client schedules during repeated
cellular stalls. Wi-Fi keeps the RC9 policy. The dashboard displays live
traffic and pending uploads. Use an external test for field comparisons
and enable debug capture before connecting.

[RC10 cellular upload recovery and trace guide](docs/REV4_RC_4.2.4_RC10.md) ·
[RC9 cellular upload recovery and field results](docs/REV4_RC_4.2.4_RC9.md) ·
[RC8 throughput settings and 15-pair field results](docs/REV4_RC_4.2.4_RC8.md) ·
[RC7 automatic pairing and cellular test results](docs/REV4_RC_4.2.4_RC7.md) ·
[RC6 upload queues, measurement and integration](docs/REV4_RC_4.2.4_RC6.md) ·
[RC5 upload ramp and field plan](docs/REV4_RC_4.2.4_RC5.md) ·
[RC4 cellular uploads and field plan](docs/REV4_RC_4.2.4_RC4.md) ·
[RC3 upload recovery and field plan](docs/REV4_RC_4.2.4_RC3.md) ·
[RC2 speed tests and field plan](docs/REV4_RC_4.2.4_RC2.md) ·
[RC1 analysis](docs/REV4_RC_4.2.4.md) ·
[4.2.3 release notes](docs/REV4_COMPLETE.md)

MultiDNS is a Go DNS tunnel and Android VPN with resolver groups, profiles,
authenticated health checks and split routing. Rev4.2 authenticates messages
and checks for replay. It provides no payload confidentiality. Use end-to-end
encryption such as HTTPS for sensitive traffic.

## Build and qualify

The qualification workflow pins Go 1.27.1.

```sh
go mod verify
go test -race -p=1 ./...
go vet ./...
bash scripts/build-bundle.sh
```

Both workflows publish one ZIP named
`multidns-<version>-amd64-arm64-v8a.zip`. Local builds put it in `build/`.
Use a Linux host with Java 17+, Android SDK 35, build tools 35.0.0, NDK
28.0.13004108, Python 3, Git, zip and unzip. Set `ANDROID_HOME` to the SDK.
The historical files in `dist/` are excluded.

- `multidns-server-linux-amd64` is the executable server.
- `multidns-arm64-v8a-debug.apk` is the debug-signed field app.

The build checks both architectures, matching versions, native exports,
signature, alignment and the exact ZIP contents. Compare the ZIP SHA-256
with the matching build log. A different debug signing key can prevent an
in-place APK update. Keep a consistent key across local builds with
`MULTIDNS_DEBUG_KEYSTORE`.

## Installation

The historical `deploy/install-rev4` requires a different release layout
and version. Do not use it with this ZIP. Keep server credentials in a
protected registry outside the repository. Use DNS infrastructure you
are authorized to use.

For an existing Rev4 installation, use a trusted matching server binary and
`sudo multidns update` (newest compatible root-owned regular file in
`/tmp`) or pass an explicit binary path and verified SHA-256. An ordinary
update retains the existing user registry and supports binary rollback.
A full reinstall generates a new credential. Before measuring, check that the
service is active and an authenticated client probe succeeds.

## Client

Use an eight-digit UID and the server-issued 32-character hexadecimal
credential. Existing V1 profiles require new Rev4 credentials. The editor
accepts one list of up to 100 resolver addresses. The client
pairs reachable resolvers automatically. One may operate alone if the count
is odd. Older groups and spares are combined into a single list. Routing
rules and app selections remain in place. Review old spares before connecting
if some addresses should stay unused. The [example profile](examples/profile.json)
uses documentation addresses and placeholders.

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

The client sizes transfers using available path capacity and observed delays.
Congestion control, per-path pacing and the peer's reorder window still apply.
With debug capture enabled, the app records 250 ms samples of writes in flight,
late primary requests, pending bytes, retries and the effective upload window.
See the [upload timeline fields](docs/DIAGNOSTICS.md#upload-timeline).
Use counter differences over the transfer interval. The offline archive checker
accepts diagnostic schemas 2 and 3. Historical release notes describe the
versions they tested.
