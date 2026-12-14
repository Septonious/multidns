# MultiDNS 4.2.4

MultiDNS provides a Go transport, Android VPN client and Linux server.
The Rev4.2 wire format authenticates messages and checks for replay.
Sensitive traffic requires end-to-end encryption such as TLS.

Start with the [ITOM integration guide](docs/ITOM.md) and
[release notes and field evidence](docs/RELEASE_4.2.4.md).
The final RC10 field set measured 27.9/11.7 Mbps on Wi-Fi. Cellular
uploads ranged from 5.57 to 7.82 Mbps at the same site, with a median of
7.20 Mbps. Sustained 10 Mbps cellular upload remains unverified.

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

- `multidns-server-linux-amd64` is the executable server.
- `multidns-arm64-v8a-debug.apk` is the debug-signed field app.

The build checks both architectures, matching versions, native exports,
signature, alignment and the exact ZIP contents. Compare the ZIP SHA-256
with the matching build log. A different debug signing key can prevent an
in-place APK update. Keep a consistent key across local builds with
`MULTIDNS_DEBUG_KEYSTORE`.

## Installation

The 4.2.4 client retains the Rev4.2 wire format and credentials.
Existing compatible Rev4 servers may stay in place. The packaged mobile
engine passed local bidirectional checks with 4.2.4, RC10 and RC9 servers.

Use only infrastructure you are authorized to use. For a new Linux
installation, verify the release archive and install the server executable
at `/usr/local/bin/multidns-server`. Install [the service](deploy/multidns.service)
in `/etc/systemd/system/` and [the management script](deploy/multidns)
at `/usr/local/bin/multidns`. Create `/etc/multidns/server.env` from
[the template](deploy/server.env.example) as root with mode 0600. Set the
delegated domain, local listen address and unique per-user credentials
outside the repository. Reload systemd, enable and start `multidns.service`,
then check status and an authenticated client probe.

For an existing installation, `sudo multidns update FILE SHA256` accepts
a trusted server binary and its verified binary checksum. The update
retains the user registry. Use `sudo multidns rollback` to restore the
previous binary. Preserve a protected backup of the registry separately.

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
