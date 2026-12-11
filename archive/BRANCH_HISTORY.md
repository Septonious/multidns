# MultiDNS branch history & archive

This `archive` branch is the permanent record of every development branch that
existed before the transport was finalized as **Rev4.2 `4.2.3`**, `main` was
realigned to it, and all other branches were deleted.

The working tree of this branch is the **historical `0.3.8` baseline** (commit
`deb255d`, "Restore upload capacity and repair missing prefixes") — the stable
stream engine the later lines diverged from, preserved here because `main` moved
off it to `4.2.3`. Every retired branch is stored as one self-contained patch
under `archive/patches/`, taken against this `0.3.8` base, so **any branch is
reconstructed with a single `git apply`** (see *Reconstructing a branch*).

## Lineage at a glance

```
0.3.8 (deb255d)  ── stable stream engine; old main; = this archive's working tree
  │
  ├── v2 line (early Android/scanner line, close to the 0.3.x base)
  │     transport-v2                         9e8f748
  │       └ transport-v2-integration         bae1db0   mixed IP/CIDR E2E scanning
  │
  ├── v3 line (Rev3 SOCKS transport — the controller/qualification era)
  │     transport-v3 (= transport-v3-qualification)   aa272ae   v3 root
  │       └ transport-v3-dns-qualification    898e48e  RC2 sustained qualification
  │         └ transport-v3-dns-matrix         cad0e46  RC3 source-matched evidence
  │           └ transport-v3-rc4-bounded-qualification  bac5575  RC4 saturation
  │             └ transport-v3-rc5-qualification        e332d03  RC5 compatibility
  │               ├ transport-v3-rc5-controller-lab     ed42321  RC5 controller lab
  │               └ transport-v3-rc6-local-controller   a5e8b72  RC6 RTT reference
  │                 └ transport-v3-rc7-qualification     dd426b7  RC7 4-stream upload
  │                   └ transport-v3-rc8-qualification   b0dfd55  RC8 queue/receiver
  │                     ├ transport-v3-dns                b13f375  RC8 adaptive backlog
  │                     └ transport-v3-rc9-qualification  886377a  RC9 Rev1/RC9/Rev3
  │                       ├ transport-v3-rc9-bulk-qualification  6e7044b  RC9 bulk
  │                       └ transport-v3-rc9-rev1                 6a2f379  RC9 rev1
  │
  └── Rev4 line (authenticated transport)
        transport-rev4            b0afcfb   4.0.0-rc11   RC11 source finalized
          ├ rev4-second            15e58fe   4.0.0-rc11   duplex/recovery qualification
          ├ integration/itom-rc11-source  afebb1c  4.0.0-rc11  RC11 export for ITOM
          └ transport-rev4-0.4.0   73831d8   4.2.1-rc6    Rev4.2 begins
            └ transport-rev4-rc7   3fd1230   4.2.2-rc7    directional handoff fixes
              └ transport-rev4-rc8 8125e9e   4.2.3        FINAL — now `main`
```

## All branches (as of archival)

| Branch | Tip | Ver | Role | Patch |
| --- | --- | --- | --- | --- |
| `main` (old) | `deb255d` | 0.3.8 | Stable stream-engine baseline | = this branch's tree |
| `transport-v2` | `9e8f748` | — | Early line; verified APK preserved before Android lint split | `transport-v2.patch` |
| `transport-v2-integration` | `bae1db0` | — | E2E scanning for mixed IP/CIDR lists | `transport-v2-integration.patch` |
| `transport-v3` | `aa272ae` | — | Rev3 root; standalone Android Gradle project | `transport-v3.patch` |
| `transport-v3-qualification` | `aa272ae` | — | Alias of `transport-v3` (identical tip) | (use `transport-v3.patch`) |
| `transport-v3-dns-qualification` | `898e48e` | — | Rev3 RC2 sustained qualification | `transport-v3-dns-qualification.patch` |
| `transport-v3-dns-matrix` | `cad0e46` | — | Rev3 RC3 source-matched qualification evidence | `transport-v3-dns-matrix.patch` |
| `transport-v3-rc4-bounded-qualification` | `bac5575` | — | Rev3 RC4 bounded saturation qualification | `transport-v3-rc4-bounded-qualification.patch` |
| `transport-v3-rc5-qualification` | `e332d03` | — | Rev3 RC5 verified compatibility + mixed perf | `transport-v3-rc5-qualification.patch` |
| `transport-v3-rc5-controller-lab` | `ed42321` | — | Rev3 RC5 isolated controller experiment | `transport-v3-rc5-controller-lab.patch` |
| `transport-v3-rc6-local-controller` | `a5e8b72` | — | Rev3 RC6 low-load RTT reference, loopback controller | `transport-v3-rc6-local-controller.patch` |
| `transport-v3-rc7-qualification` | `dd426b7` | — | Rev3 RC7 upload progress, 4 independent sink streams | `transport-v3-rc7-qualification.patch` |
| `transport-v3-rc8-qualification` | `b0dfd55` | — | Rev3 RC8 queue & receiver perf, RC7 regression | `transport-v3-rc8-qualification.patch` |
| `transport-v3-dns` | `b13f375` | — | Rev3 RC8 adaptive shared upload backlog variant | `transport-v3-dns.patch` |
| `transport-v3-rc9-qualification` | `886377a` | — | Rev3 RC9 Rev1/RC9/Rev3 comparison, 50-path fixture | `transport-v3-rc9-qualification.patch` |
| `transport-v3-rc9-bulk-qualification` | `6e7044b` | — | Rev3 RC9 authenticated bulk + failed preliminaries | `transport-v3-rc9-bulk-qualification.patch` |
| `transport-v3-rc9-rev1` | `6a2f379` | — | Rev3 RC9 historical cross-read upload pipeline | `transport-v3-rc9-rev1.patch` |
| `transport-rev4` | `b0afcfb` | 4.0.0-rc11 | Rev4 RC11 source finalized (auth, GCM envelope) | `transport-rev4.patch` |
| `rev4-second` | `15e58fe` | 4.0.0-rc11 | Sustained Rev4 duplex + resolver-recovery qualification | `rev4-second.patch` |
| `integration/itom-rc11-source` | `afebb1c` | 4.0.0-rc11 | Exact RC11 source + offline Go deps exported for ITOM | `integration_itom-rc11-source.patch` |
| `transport-rev4-0.4.0` | `73831d8` | 4.2.1-rc6 | Rev4.2 begins: GCM dropped, 24→16B envelope, directional AIMD | `transport-rev4-0.4.0.patch` |
| `transport-rev4-rc7` | `3fd1230` | 4.2.2-rc7 | Directional download→upload handoff fixes | `transport-rev4-rc7.patch` |
| `transport-rev4-rc8` | `8125e9e` | 4.2.3 | **Final**: batch admission pump; promoted to release | **= `main`** |

## What each line contributed

**`0.3.x` / v2** — the stable stream engine (resolver groups, profiles,
authenticated health checks, split routing) and early Android/scanner work. The
`0.3.8` tip here is close to the `transport-v2` tree; `4.2.3` still descends from
this requalified stream engine.

**Rev3 (v3) line** — the controller/qualification era (RC2→RC9). Built the
measurement methodology: sustained qualification, source-matched evidence,
bounded saturation, isolated controller labs, local RTT references, multi-stream
upload pipelining, queue/receiver performance, and authenticated bulk results on
isolated 50-path fixtures. A different, pre-authentication-envelope wire; fully
superseded by Rev4.

**Rev4 (`4.0.0-rc11`)** — the authenticated transport: per-user 128-bit root
credential, 8-digit UID, random 64-bit SID, authenticated handshake,
independently derived directional keys, AES-128-GCM confidentiality (16-byte
tags) at RC11.

**Rev4.2 (`4.2.1-rc6` → `4.2.3`)** — the throughput/overhead era. Dropped GCM
(redundant with TLS/QUIC), shrank the per-frame envelope 24→16 B, added
independent receive/transmit AIMD, 15 Mbps-per-direction pacing, loss-aware
dispatch weighting, lossy-path parking, and (rc8) the batch admission pump that
removed the upload dispatch stall. `4.2.3` is field-validated (Wi-Fi clears the
10 Mbps upload target; cellular at its RTT + rate-limit ceiling) and is the
accepted final transport.

## Reconstructing a branch

Each patch is a complete `git diff` from this branch's `0.3.8` tree to the target
branch tip (`dist/` build artifacts excluded — source only). One apply, no
chaining:

```sh
git switch archive
git apply --3way archive/patches/transport-rev4-rc7.patch   # reconstructs rc7's source tree
```

`transport-rev4-rc8` (`4.2.3`) is not stored as a patch — it is the live content
of `main`. The original branch tip SHAs are listed above; while GitHub retains
the objects they also remain fetchable by SHA.
