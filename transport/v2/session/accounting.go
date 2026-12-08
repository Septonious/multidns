package session

import "sync/atomic"

// Accounting lives for the client or server lifetime, across individual
// sessions. Byte counts describe mux acceptance, not destination delivery.
type Accounting struct{
 opened,retired,aborted,remoteResets,localResets,protocolResets atomic.Uint64
 submitted,accepted,consumed,retiredUnacked atomic.Uint64
 datagramSubmitted,datagramFramed,datagramExpired,datagramRetired atomic.Uint64
}
type AccountingSnapshot struct{
 Opened uint64 `json:"streams_opened"`
 Retired uint64 `json:"streams_retired"`
 Aborted uint64 `json:"streams_aborted"`
 RemoteResets uint64 `json:"remote_resets"`
 LocalResets uint64 `json:"local_resets"`
 ProtocolResets uint64 `json:"protocol_stream_resets"`
 Submitted uint64 `json:"reliable_submitted_bytes"`
 Accepted uint64 `json:"reliable_accepted_bytes"`
 Consumed uint64 `json:"reliable_consumed_bytes"`
 RetiredUnacked uint64 `json:"retired_without_cumulative_ack_bytes"`
 DatagramSubmitted uint64 `json:"datagram_submitted_bytes"`
 DatagramFramed uint64 `json:"datagram_fully_framed_bytes"`
 DatagramExpired uint64 `json:"datagram_expired_queue_bytes"`
 DatagramRetired uint64 `json:"datagram_retired_queue_bytes"`
}
func(a *Accounting)Snapshot()AccountingSnapshot{
 return AccountingSnapshot{
 Opened:a.opened.Load(),Retired:a.retired.Load(),Aborted:a.aborted.Load(),
 RemoteResets:a.remoteResets.Load(),LocalResets:a.localResets.Load(),ProtocolResets:a.protocolResets.Load(),
 Submitted:a.submitted.Load(),Accepted:a.accepted.Load(),Consumed:a.consumed.Load(),
 RetiredUnacked:a.retiredUnacked.Load(),DatagramSubmitted:a.datagramSubmitted.Load(),
 DatagramFramed:a.datagramFramed.Load(),DatagramExpired:a.datagramExpired.Load(),
 DatagramRetired:a.datagramRetired.Load(),
 }
}
