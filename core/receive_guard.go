package core

import "time"

// receiveGuard is a direction-specific limit on the existing shared read
// credits. It does not own leases, create workers, or increase the wire cap.
// Independent resolver congestion controllers cannot see a common access
// bottleneck; persistent full-reply delay can be evidence of that bottleneck.
// All fields are owned by Client.adaptiveMu.
type receiveGuard struct {
	limit, samples, high, low  int
	peakUsed, cuts, recoveries int
	epoch, lastAdjustment      time.Time
	lastExcess, duplexBaseMS   float64
}

type receiveGuardStats struct {
	Limit        int     `json:"limit"`
	Cuts         int     `json:"cuts"`
	Recoveries   int     `json:"recoveries"`
	LastExcessMS float64 `json:"last_excess_ms"`
}

func (g *receiveGuard) snapshot(limit int) receiveGuardStats {
	return receiveGuardStats{Limit: limit, Cuts: g.cuts, Recoveries: g.recoveries, LastExcessMS: g.lastExcess}
}

func (c *Client) receiveLimitLocked() int {
	hard := cap(c.readSlots)
	if c.Profile.ProtocolVersion != 4 || !c.Profile.Adaptive || c.readGuard.limit == 0 {
		return hard
	}
	return min(hard, c.readGuard.limit)
}

// Allow enough read credits for a 12 Mbps payload stream at the measured
// path RTT, with room for foreground reads. Uploads use the remaining credit.
// Only lightly loaded timing informs this estimate, so queueing cannot inflate
// the read allowance. The shared congestion guard still sets the upper bound.
func (c *Client) receiveAdmissionLimitLocked() int {
	limit := c.receiveLimitLocked()
	if c.Profile.ProtocolVersion == 4 && c.Profile.Adaptive && c.activeUploads.Load() > 0 {
		credits := int(c.readGuard.duplexBaseMS * 1.5e6 / (1000 * chunkSize))
		limit = min(limit, max(48, credits+4))
	}
	return limit
}

func (c *Client) observeReceiveDelayLocked(p *pathState, elapsed time.Duration, now time.Time) {
	// Full replies can include up to 80 ms of historical server long-poll
	// wait. Discount it conservatively; tiny WAITs and canceled work never
	// enter this estimator. Prefer an independent authenticated probe floor.
	base := p.probeFloor
	if base == 0 {
		for _, v := range []float64{p.minRTT, p.rx.minimum} {
			if v > 0 && (base == 0 || v < base) {
				base = v
			}
		}
	}
	if base <= 0 {
		return
	}
	// Use a low-load floor for each successful read path. Samples may come
	// from different paths, so smooth changes in the active mix.
	if c.readGuard.duplexBaseMS == 0 {
		c.readGuard.duplexBaseMS = base
	} else {
		c.readGuard.duplexBaseMS += (base - c.readGuard.duplexBaseMS) / 128
	}
	ms := float64(elapsed.Microseconds()) / 1000
	excess := max(0, ms-base-80)
	if c.readGuard.observe(now, now.Add(-elapsed), excess, float64(c.Profile.LatencyTargetMS), c.leasedReads, cap(c.readSlots)) {
		c.wakeAdmissionsLocked()
	}
}

// A controller epoch uses a majority of samples and an actual occupancy
// observation, never one delayed packet. Old feedback cannot adjust the new
// epoch. A reduction only blocks new admission; existing leases drain normally.
func (g *receiveGuard) observe(now, sent time.Time, excess, target float64, used, hard int) bool {
	if hard <= 0 || sent.Before(g.lastAdjustment) {
		return false
	}
	if g.epoch.IsZero() || now.Sub(g.epoch) > 2*time.Second {
		g.epoch, g.samples, g.high, g.low, g.peakUsed = now, 0, 0, 0, 0
	}
	g.samples++
	g.peakUsed = max(g.peakUsed, used)
	g.lastExcess = excess
	target = max(5, target)
	if excess > target {
		g.high++
	} else if excess <= target/2 {
		g.low++
	}
	if g.samples < 12 || now.Sub(g.epoch) < 250*time.Millisecond {
		return false
	}
	limit := g.limit
	if limit == 0 {
		limit = hard
	}
	floor := min(24, hard)
	changed := false
	if g.high*3 >= g.samples*2 && g.peakUsed > floor && now.Sub(g.lastAdjustment) >= 300*time.Millisecond {
		next := max(floor, min(limit-1, g.peakUsed*4/5))
		if next < limit {
			g.limit, g.lastAdjustment = next, now
			g.cuts++
			changed = true
		}
	} else if g.low*4 >= g.samples*3 && g.peakUsed >= max(1, limit*3/4) && limit < hard && now.Sub(g.lastAdjustment) >= 750*time.Millisecond {
		g.limit, g.lastAdjustment = min(hard, limit+max(2, limit/16)), now
		g.recoveries++
		changed = true
	}
	g.epoch, g.samples, g.high, g.low, g.peakUsed = now, 0, 0, 0, 0
	return changed
}
