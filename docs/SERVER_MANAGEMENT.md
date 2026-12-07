# Server management

The installed service is `multidns.service`, running
`/usr/local/bin/multidns-server -listen :53 -domain ${MULTIDNS_DOMAIN}`.
The existing root-owned `/etc/multidns/server.env` and DNS delegation are
unchanged. Never upload that environment file or its authentication key.

Install the management helper once from the source or matching artifact:

    sudo install -m 0755 multidns /usr/local/bin/multidns
    sudo multidns status

Copy the appropriate Linux binary (amd64 for x86_64, arm64 for aarch64)
from a trusted build to `/tmp/multidns-server`. Verify its SHA256SUMS entry.
Then:

    sudo multidns update /tmp/multidns-server EXPECTED_SHA256
    sudo multidns status
    sudo multidns logs

The checksum argument is optional but recommended. A successful update saves
the previous executable as /usr/local/bin/multidns-server.previous. The updater
stages on the same filesystem, replaces the executable atomically, restarts
multidns.service, and checks that it remains active for five seconds. A failed
startup restores the old executable. This does not constitute end-to-end DNS
or application health qualification: run an authenticated client probe after
an update. If it fails, run `sudo multidns rollback`.

    sudo multidns logs --follow
    sudo multidns restart
    sudo multidns rollback

Existing connections are interrupted by any server restart; no migration of
live in-memory sessions is attempted. No changes are made to firewall rules,
DNS delegation, service privileges, or secrets. The helper uses standard
Linux systemd tools, flock, install, mv, and sha256sum; readelf is optional.
Only install binaries that you have independently obtained from a trusted source.
