# Embedding MultiDNS 4.2.4 in ITOM

Import `github.com/Septonious/multidns/core` at the reviewed release
commit. The module requires Go 1.25 or newer. The host owns account
provisioning, VPN routing, network callbacks and end-to-end encryption.
Rev4.2 provides authentication and replay checks without confidentiality.
Protect the UID, credential, import link and profile JSON as account data.
Use only trusted server and resolver infrastructure.

## Session ownership

```go
// The service owns lifetime. Keep it alive until shutdown or replacement.
func openTransport(lifetime context.Context, profile core.Profile,
    protector core.Protector, bearer string) (*core.Client, error) {
    c, err := core.NewRev4Client(lifetime, profile, protector)
    if err != nil {
        return nil, err
    }
    c.SetBearer(bearer)
    probe, cancel := context.WithTimeout(lifetime, 15*time.Second)
    defer cancel()
    if err := c.Probe(probe); err != nil {
        c.Close()
        return nil, err
    }
    return c, nil
}
```

* Use `core.ParseProfile` for JSON or `core.ParseImportLink` for a trusted
  import link. A profile requires protocol 4, a delegated domain, an
  eight-digit UID, a server-issued nonzero 128-bit hexadecimal credential
  and up to 100 resolver endpoints. Discovery pairs reachable addresses
  automatically. The constructor copies the profile. Treat the client's
  copy as read-only. Recreate it for a configuration change.
* If ITOM owns all destination policy, supply no profile rules and use
  `DefaultAction: "tunnel"`. Explicit direct rules use the local dialer.
  The caller must close direct connections as well as tunnel streams.
* Supply a concurrent-safe `Protect(fd int) bool` callback when a VPN would
  capture the transport's sockets. Return true only after successful
  protection. A nil protector is suitable outside such a VPN. Keep the
  callback valid for the session, including startup.
* Prefer `client.DialContext(ctx, network, address)` with `tcp` or `udp`
  and a host plus numeric port. Apply per-request deadlines on the returned
  connection. The dial context ends at open. Clear an expired read deadline
  with `SetReadDeadline(time.Time{})`. After a failed dispatched write,
  close the stream. Previously sent bytes may have arrived. Only the
  application can decide if replay is safe.
* For a SOCKS handoff use a private loopback listener with
  `client.ServeSOCKS(listener)`. This endpoint has no authentication.
  Expect a closed-listener error on shutdown. Do not expose it externally.
* Report `wifi` or `cellular` using `SetBearer`. Call `ResetSockets` after
  the underlying route changes to rebind sockets and clear stale feedback.
  A change in the server or credentials requires a new client.
* Refresh before the 24-hour session lifetime or 65,535 allocated stream
  IDs. Failed opens can also consume IDs. On `errors.Is(err,
  core.ErrSessionExpired)`, route future dials through a new client.
  Never migrate a live byte stream or replay a write automatically.
  Drain the previous client while still valid, then call `Close`.
  Parent cancellation also shuts down the client. Repeated closes are safe.

## Observability and release checks

`Stats` provides counters and `SummaryJSON` provides a smaller dashboard
view. Detailed diagnostics start disabled. For opt-in captures use
`SetDiagnostics(true)` and a bounded `NewDiagnosticsRecorder` per session.
Run `go recorder.Run(ctx, client)` to sample every 250 ms and capture a full
snapshot every two seconds. Stop that context when disabling diagnostics.
Pass `ExportSamples(client)` to `WriteDiagnosticsArchive`.
Archives may reveal endpoints and timings. Keep them private.

Run `go test -race ./core -run '^TestRev4Embedding'` for the host lifecycle
tests. Before shipping the integrated application, verify the host's actual
socket protection, connect and disconnect, live network changes, background
resume, session replacement, routing policy and signing on a device.
The standalone ARM64 APK is a test harness. ITOM supplies its own release
signing and app lifecycle.
