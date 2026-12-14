// Package core implements the MultiDNS Rev4.2 authenticated transport.
// It authenticates messages and checks for replay. Applications must provide
// end-to-end encryption for sensitive traffic.
//
// # Embedding
//
// Create one [NewRev4Client] per long-lived session. Supply a [Profile]
// parsed with [ParseProfile] or [ParseImportLink] and a [Protector] when
// the host needs to exempt transport sockets from a VPN. The client owns a
// snapshot of its inputs. Treat Client.Profile as read-only.
//
// Use [Client.DialContext] for TCP or connected UDP. The dial context limits
// connection setup. The client context controls established tunnel streams.
// Use [Client.ServeSOCKS] on a trusted loopback listener for proxy handoff.
// [Client.Probe] checks readiness. Report the network kind with
// [Client.SetBearer] and call [Client.ResetSockets] after a route change.
// Replace the client on [ErrSessionExpired]. Close individual connections
// and call [Client.Close] when the host stops.
//
// # Diagnostics
//
// [Client.Stats] and [Client.SummaryJSON] expose current state.
// [Client.SetDiagnostics] enables additional counters. To retain a timeline,
// sample with a bounded [DiagnosticsRecorder] and pass its ExportSamples
// result to [Client.WriteDiagnosticsArchive].
package core
