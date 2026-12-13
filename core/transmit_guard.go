package core

import "time"

// The upload controller estimates shared queue pressure only from sustained
// bulk traffic. Foreground handshakes, retries, and repairs still affect their
// path's controller. They cannot determine the budget for the next transfer.
// All state is protected by Client.adaptiveMu.
type transmitGuard struct {
	limit, cuts, recoveries             int
	lastAdjustment                      time.Time
	lastExcess                          float64
	lastCutFrom, lastCutTo, lastCutPeak int

	epoch, lastSample            time.Time
	samples, high, low, peakUsed int
}

type transmitGuardStats struct {
	receiveGuardStats
	BulkInFlight int `json:"bulk_in_flight"`
	LastCutFrom  int `json:"last_cut_from,omitempty"`
	LastCutTo    int `json:"last_cut_to,omitempty"`
	LastCutPeak  int `json:"last_cut_bulk_peak,omitempty"`
}

func (g *transmitGuard) snapshot(limit, bulk int) transmitGuardStats {
	return transmitGuardStats{
		receiveGuardStats: receiveGuardStats{Limit: limit, Cuts: g.cuts, Recoveries: g.recoveries, LastExcessMS: g.lastExcess},
		BulkInFlight:      bulk, LastCutFrom: g.lastCutFrom, LastCutTo: g.lastCutTo, LastCutPeak: g.lastCutPeak,
	}
}

func (g *transmitGuard) resetWindow() {
	g.epoch, g.lastSample = time.Time{}, time.Time{}
	g.samples, g.high, g.low, g.peakUsed = 0, 0, 0, 0
}

func (c *Client) observeTransmitDelayLocked(p *pathState, now, sent time.Time) {
	base := p.probeFloor
	if base == 0 {
		base = p.minRTT
	}
	if base <= 0 || !now.After(sent) {
		return
	}
	// The path EWMA also covers older interactive work. Use the actual ACK
	// here, with the majority vote below absorbing individual outliers.
	excess := max(0, float64(now.Sub(sent).Microseconds())/1000-base)
	if c.writeGuard.observe(now, sent, excess, float64(c.Profile.LatencyTargetMS), c.bulkWrites, cap(c.dataSlots)) {
		c.wakeAdmissionsLocked()
	}
}

func (g *transmitGuard) observe(now, sent time.Time, excess, target float64, used, hard int) bool {
	const epoch = 250 * time.Millisecond
	if hard <= 0 || sent.Before(g.lastAdjustment) {
		return false
	}
	if used < 8 || now.Sub(g.lastSample) > epoch/2 {
		g.resetWindow()
	}
	if used < 8 {
		return false
	}
	if g.epoch.IsZero() {
		g.epoch = now
	}
	g.lastSample, g.lastExcess = now, excess
	g.peakUsed = max(g.peakUsed, used)
	g.samples++
	target = max(5, target)
	if excess > target {
		g.high++
	} else if excess <= target/2 {
		g.low++
	}
	if now.Sub(g.epoch) < epoch {
		return false
	}
	// A handful of stragglers cannot stand in for continued demand.
	// Allow slower flights up to a second to supply enough samples. Capping
	// the quorum keeps a congested flight from disabling its own backoff.
	if g.samples < min(96, max(24, (g.peakUsed+1)/2)) {
		if now.Sub(g.epoch) >= time.Second {
			g.resetWindow()
		}
		return false
	}
	defer g.resetWindow()
	limit := min(hard, g.limit)
	if limit == 0 {
		limit = hard
	}
	floor := min(24, hard)
	since := now.Sub(g.lastAdjustment)
	if g.high*3 >= g.samples*2 && g.peakUsed > floor && since >= 300*time.Millisecond {
		// A low-volume transfer tells us little about unused capacity. Bound
		// the cut even when per-path backoff has already drained most leases.
		next := max(floor, (limit+1)/2, min(limit*4/5, g.peakUsed*4/5))
		if next >= limit {
			return false
		}
		g.lastCutFrom, g.lastCutTo, g.lastCutPeak = limit, next, g.peakUsed
		g.limit, g.lastAdjustment = next, now
		g.cuts++
		return true
	}
	// Probe upward only when most credits are used and ACKs are prompt.
	// No clock-based refill during idle, and no bypass of the per-path limits.
	if limit < hard && since >= 500*time.Millisecond && g.low*4 >= g.samples*3 && g.peakUsed*4 >= limit*3 {
		g.limit, g.lastAdjustment = min(hard, limit+min(64, max(4, limit/6))), now
		g.recoveries++
		return true
	}
	return false
}
