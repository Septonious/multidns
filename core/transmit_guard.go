package core

import "time"

// The upload controller estimates shared queue pressure only from sustained
// bulk traffic. Foreground handshakes, retries, and repairs still affect their
// path's controller. They cannot determine the budget for the next transfer.
// All state is protected by Client.adaptiveMu.
type transmitGuard struct {
	limit, cuts, recoveries                          int
	lastAdjustment, lastCut                          time.Time
	lastExcess                                       float64
	lastCutFrom, lastCutTo, lastCutPeak, lastCutUsed int

	drained                      int
	epoch, lastSample            time.Time
	samples, high, low, peakUsed int
}

type transmitGuardStats struct {
	receiveGuardStats
	OfferLimit      int `json:"offer_limit,omitempty"`
	OfferCuts       int `json:"offer_cuts,omitempty"`
	OfferRecoveries int `json:"offer_recoveries,omitempty"`
	DrainingWindows int `json:"draining_windows,omitempty"`
	BulkInFlight    int `json:"bulk_in_flight"`
	LastCutFrom     int `json:"last_cut_from,omitempty"`
	LastCutTo       int `json:"last_cut_to,omitempty"`
	LastCutPeak     int `json:"last_cut_bulk_peak,omitempty"`
	LastCutUsed     int `json:"last_cut_bulk_in_flight,omitempty"`
}

func (g *transmitGuard) snapshot(limit, bulk int) transmitGuardStats {
	return transmitGuardStats{
		receiveGuardStats: receiveGuardStats{Limit: limit, Cuts: g.cuts, Recoveries: g.recoveries, LastExcessMS: g.lastExcess},
		DrainingWindows:   g.drained, BulkInFlight: bulk,
		LastCutFrom: g.lastCutFrom, LastCutTo: g.lastCutTo,
		LastCutPeak: g.lastCutPeak, LastCutUsed: g.lastCutUsed,
	}
}

func (g *transmitGuard) resetWindow() {
	g.epoch, g.lastSample = time.Time{}, time.Time{}
	g.samples, g.high, g.low, g.peakUsed = 0, 0, 0, 0
}

func (c *Client) observeTransmitDelayLocked(p *pathState, now, sent time.Time) {
	base := p.probeFloor
	target := float64(c.Profile.LatencyTargetMS)
	wide := c.wideCellularPool()
	if base == 0 {
		base = p.minRTT
	} else if wide && p.minRTT > 0 {
		// Calibration may itself have taken place under load. A high
		// probe must not mask arbitrary queue growth on this path.
		base = min(base, p.minRTT+target)
	}
	if base <= 0 || !now.After(sent) {
		return
	}
	// The path EWMA also covers older interactive work. Use the actual ACK
	// here, with the majority vote below absorbing individual outliers.
	excess := max(0, float64(now.Sub(sent).Microseconds())/1000-base)
	if c.writeGuard.observeFlight(now, sent, excess, target, c.bulkWrites, cap(c.dataSlots), wide) {
		if wide && c.writeGuard.lastCut.Equal(now) {
			c.writeOffer.onDelayCut(now)
		}
		c.wakeAdmissionsLocked()
	}
}

func (g *transmitGuard) observe(now, sent time.Time, excess, target float64, used, hard int) bool {
	return g.observeFlight(now, sent, excess, target, used, hard, false)
}

func (g *transmitGuard) observeFlight(now, sent time.Time, excess, target float64, used, hard int, cellular bool) bool {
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
	canCut := since >= 300*time.Millisecond
	if cellular {
		// A single radio stall can span multiple ACK windows. Let the
		// per-path controllers react immediately, but allow the shared
		// budget time to drain before reducing it again.
		canCut = canCut && now.Sub(g.lastCut) >= 800*time.Millisecond
		if used*2 < g.peakUsed {
			g.drained++
			return false
		}
	}
	if g.high*3 >= g.samples*2 && g.peakUsed > floor && canCut {
		// A low-volume transfer tells us little about unused capacity. Bound
		// the cut even when per-path backoff has already drained most leases.
		next := max(floor, (limit+1)/2, min(limit*4/5, g.peakUsed*4/5))
		if next >= limit {
			return false
		}
		g.lastCutFrom, g.lastCutTo, g.lastCutPeak = limit, next, g.peakUsed
		g.limit, g.lastAdjustment, g.lastCut = next, now, now
		g.lastCutUsed = used
		g.cuts++
		return true
	}
	// Probe upward only when most credits are used and ACKs are prompt.
	// No clock-based refill during idle, and no bypass of the per-path limits.
	if limit < hard && since >= 500*time.Millisecond && g.low*4 >= g.samples*3 && g.peakUsed*4 >= limit*3 {
		step := min(64, max(4, limit/6))
		if cellular {
			step = min(64, max(4, limit/5))
		}
		g.limit, g.lastAdjustment = min(hard, limit+step), now
		g.recoveries++
		return true
	}
	return false
}
