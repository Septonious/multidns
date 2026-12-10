# Rev4-second experiments

This branch is based on RC11 `b0afcfb`. It keeps the Rev4 authenticated
DNS wire format and runs experiments separately from `transport-rev4`.

## What the branches show

- `transport-v3` is the separate direct UDP carrier. It cannot answer how
  recursive resolver pools scale.
- `transport-v3-dns` and the RC2–RC9 qualification branches document
  congestion and multiplexing experiments. RC8 reduced local write queue
  occupancy without substantially improving upload in the same workload.
  The RC9 authenticated historical engine reached 2.90 Mbps upload alone
  and 1.55 Mbps alongside downloads on 50 isolated simulated paths.
- `transport-rev4` runs the historical stream engine behind authenticated
  sessions. RC11 preserves the 101/768-byte upload/download payload at
  `t.atmosl.ink` and adds shared RX congestion feedback. Its ITOM branch
  exports the same source with offline dependencies.
- At 101 bytes per successful write, 10 Mbps upload takes about 12,400
  successful writes per second before any read polls, retransmissions, or
  controls. More endpoints alone cannot overcome a shared link or that
  request volume.

## Local full-duplex fixture

`BenchmarkRev4Duplex` drives eight live SOCKS connections in both directions
through the authenticated client, local UDP frontends, and one shared server.
It counts useful bytes at the destinations and samples an independent
application echo under load. It checks every received byte for stream mixing
or corruption. This measures a synthetic two-CPU fixture with injected delay,
rather than Internet recursive DNS or a physical Android device.

```sh
GOMAXPROCS=2 go test ./core -run '^$' -bench '^BenchmarkRev4Duplex' -benchtime=1x
```

The default measurement is 10 seconds after a 3-second warmup. Set
`MULTIDNS_DUPLEX_SECONDS`, `MULTIDNS_DUPLEX_DELAY_MS`, and optionally
`MULTIDNS_DUPLEX_DROP_EVERY` to change the fixture.

| 48-path source | Down Mbps | Up Mbps | Echo p95 ms |
| --- | ---: | ---: | ---: |
| RC11 baseline | 17.12 | 2.46 | 56.21 |
| One admission timer and one credit release | 20.84 | 2.95 | 46.16 |
| Direct pool selection and fewer allocations | 26.12 | 3.82 | 38.63 |
| Read limit during active uploads, two runs | 10.88–10.92 | 7.54–7.66 | 36.17–36.77 |

Delay is 15–19 ms per resolver exchange, with no deliberately injected loss
in these runs. Peak and minimum one-second rates still vary. A measurement-end
deadline counted as an echo failure in the first timer experiment; the
measurement harness now gives the last in-flight echo its normal deadline.
These are preliminary comparisons. The 10 Mbps upload gate is still open.
