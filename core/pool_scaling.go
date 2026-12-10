package core

import "time"

// transmitLimitLocked bounds concurrent upload exchanges across the whole pool,
// mirroring receiveLimitLocked for reads. Upload concurrency may grow with pool
// capacity (cap(dataSlots)), while writeGuard cuts it on sustained aggregate
// upload ACK-RTT excess -- a shared-upstream bottleneck that the independent
// per-path controllers cannot individually observe. Until the guard has made an
// adjustment (limit == 0) the full hard budget is allowed; the guard only ever
// reduces from there and recovers gradually, so it cannot by itself flood.
// Fields are owned by Client.adaptiveMu.
func (c *Client) transmitLimitLocked() int {
	hard := cap(c.dataSlots)
	if c.Profile.ProtocolVersion != 4 || !c.Profile.Adaptive || c.writeGuard.limit == 0 {
		return hard
	}
	return min(hard, c.writeGuard.limit)
}

// observeTransmitDelayLocked feeds smoothed upload ACK latency into the pool-wide
// upload guard. Unlike read replies, upload ACKs carry no deliberate server
// long-poll wait, so no 80 ms discount is applied. The low-load reference is the
// path's authenticated probe floor, or its observed minimum when no floor exists.
func (c *Client) observeTransmitDelayLocked(p *pathState, now, sent time.Time) {
	base := p.probeFloor
	if base == 0 {
		base = p.minRTT
	}
	if base <= 0 || p.txRTT <= 0 {
		return
	}
	excess := max(0, p.txRTT-base)
	if c.writeGuard.observe(now, sent, excess, float64(c.Profile.LatencyTargetMS), c.leasedWrites, cap(c.dataSlots)) {
		c.wakeAdmissionsLocked()
	}
}
