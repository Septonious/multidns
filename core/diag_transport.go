package core

import (
	"encoding/json"
	"time"
)

// TransportSample provides sub-second timing without copying the resolver list.
// Byte, query, timeout and wait counters are cumulative within a session.
type TransportSample struct {
	SessionMS      int64   `json:"session_ms"`
	Uploaded       uint64  `json:"uploaded"`
	Downloaded     uint64  `json:"downloaded"`
	Pending        int64   `json:"proxy_upload_pending_bytes"`
	Uploads        int64   `json:"active_uploads"`
	WriteQueue     int     `json:"queued_writes"`
	Writes         int     `json:"leased_writes"`
	Reads          int     `json:"leased_reads"`
	Capacity       int     `json:"healthy_tx_capacity"`
	BulkWrites     int     `json:"bulk_in_flight"`
	TXLate         uint64  `json:"tx_late_primaries"`
	ReorderWaits   uint64  `json:"tx_reorder_waits"`
	ReorderMS      float64 `json:"tx_reorder_wait_ms"`
	Guard          int     `json:"transmit_limit"`
	TXQueries      uint64  `json:"tx_queries"`
	TXTimeouts     uint64  `json:"tx_timeouts"`
	RXQueries      uint64  `json:"rx_queries"`
	RXTimeouts     uint64  `json:"rx_timeouts"`
	RXWaits        uint64  `json:"rx_waits"`
	LimitedReplies uint64  `json:"progress_replies_limited"`
}

func (c *Client) transportSample() TransportSample {
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	now := time.Now()
	s := TransportSample{
		SessionMS: now.Sub(c.started).Milliseconds(), Uploaded: c.uploaded.Load(), Downloaded: c.downloaded.Load(),
		Pending: c.proxyUploadPending.Load(), Uploads: c.activeUploads.Load(), WriteQueue: c.waitingWrites,
		Writes: c.leasedWrites, Reads: c.leasedReads, BulkWrites: c.bulkWrites, Guard: c.transmitLimitLocked(),
		ReorderWaits: c.reorderWaits.Load(), ReorderMS: float64(c.reorderWaitUS.Load()) / 1000,
		RXWaits: c.rxWaits.Load(), LimitedReplies: c.limitedReplies.Load(),
	}
	for addr, h := range c.health {
		s.TXQueries += h.TXQueries
		s.TXTimeouts += h.TXTimeouts
		s.TXLate += h.TXLatePrimaries
		s.RXQueries += h.RXQueries
		s.RXTimeouts += h.RXTimeouts
		if p := c.paths[addr]; h.Healthy && p != nil {
			capacity := p.limit
			if p.preferTCP {
				capacity = min(capacity, 4)
			}
			s.Capacity += capacity
		}
	}
	return s
}

// RecordTransport collects at most eight points between full snapshots.
func (r *DiagnosticsRecorder) RecordTransport(c *Client) {
	if r == nil || !c.DiagnosticsEnabled() {
		return
	}
	s := c.transportSample()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.pending) < 8 {
		r.pending = append(r.pending, s)
	}
}

// ExportSamples includes the unfinished interval without changing the recorder.
// A partial interval is paired with an actual snapshot, including on early export.
func (r *DiagnosticsRecorder) ExportSamples(c *Client) []DiagSample {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	samples := append([]DiagSample(nil), r.samples...)
	pending := append([]TransportSample(nil), r.pending...)
	r.mu.Unlock()
	if len(pending) > 0 {
		if len(samples) == r.limit {
			samples = samples[1:]
		}
		samples = append(samples, DiagSample{TMS: time.Since(r.start).Milliseconds(), Snapshot: json.RawMessage(c.StatsJSON()), Transport: pending})
	}
	return samples
}
