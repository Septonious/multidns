// Package core implements the MultiDNS Rev4 authenticated DNS transport: an
// ordered, reliable byte stream carried over DNS TXT exchanges that are raced
// across a pool of recursive resolvers.
//
// # Integration surface
//
// A host application drives the transport through a single [Client]. Construct
// one from a [Profile] (domain, credentials and resolver pool, usually parsed
// with [ParseProfile] or [ParseImportLink]) and a [Protector] that shields the
// transport's own UDP sockets from any enclosing VPN:
//
//	client, err := core.NewClientContext(ctx, profile, protector)
//
// There are two ways to move traffic, and a host such as itom picks whichever
// matches how it already routes connections:
//
//   - [Client.DialContext] has the standard dialer signature
//     func(ctx, network, address) (net.Conn, error). Anything that accepts a
//     DialContext — an http.Transport, a SOCKS/HTTP proxy library, a custom
//     router — can send a connection through MultiDNS by calling it. The
//     returned value is a [Conn], a full net.Conn (deadlines and CloseWrite
//     included), so callers never touch transport internals.
//   - [Client.ServeSOCKS] runs a SOCKS5 front end on a listener for hosts that
//     prefer to hand off at the proxy boundary rather than per dial.
//
// [Client.Probe] optionally warms resolver health before first use;
// [Client.Close] tears the client down and releases its sockets. Bearer changes
// (Wi-Fi/cellular handoff) are reported with [Client.SetBearer] so the
// congestion controllers can adapt.
//
// # Observability
//
// [Client.Stats] (and its [Client.StatsJSON]/[Client.SummaryJSON] renderings)
// expose live counters; enabling [Client.SetDiagnostics] records a rolling
// [DiagSample] timeline that [Client.WriteDiagnosticsArchive] serializes into a
// portable bundle for field analysis.
//
// # Scope
//
// This package owns transport scheduling only: admission, per-path AIMD
// capacity, hedging and reassembly. The host handles application routing,
// DNS filtering and policy. [TransportVersion] identifies the build.
// RC9 keeps the Rev4.2 wire format.
package core
