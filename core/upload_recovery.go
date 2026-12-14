package core

import "time"

// A single radio stall or one consistently slow path should not slow down
// the whole pool. Look for repeated bursts of missed primary deadlines
// across paths, using the cellular hedge interval as the sampling period.
// Client.adaptiveMu protects this state and the path epoch markers.
type uploadRecovery struct {
	start, last, adjusted, pressure time.Time
	epoch, events                   uint64
	peak, previous, late, paths     int
	window, delivered               int
}

const (
	recoveryQuiet    = 5 * cellularHedgeLimit
	recoveryLifetime = 4 * recoveryQuiet
)

func (r *uploadRecovery) activeWindow(now time.Time) int {
	if now.Sub(r.last) > recoveryQuiet || now.Sub(r.adjusted) >= recoveryLifetime {
		return 0
	}
	return r.window
}

func (r *uploadRecovery) sample(now time.Time, flight int) {
	if now.Sub(r.last) > recoveryQuiet {
		*r = uploadRecovery{epoch: r.epoch, events: r.events}
	}
	r.last = now
	if elapsed := now.Sub(r.start); elapsed >= cellularHedgeLimit {
		r.previous, r.peak = r.peak, 0
		if elapsed >= 2*cellularHedgeLimit {
			r.previous = 0
		}
		r.start, r.paths, r.late = now, 0, 0
		r.epoch++
	}
	r.peak = max(flight, r.peak)
}

func (r *uploadRecovery) missed(now time.Time, p *pathState, flight int) {
	r.sample(now, flight)
	r.late++
	if p.lateEpoch != r.epoch {
		p.lateEpoch = r.epoch
		r.paths++
	}
	// Require substantial bulk demand and at least one sixth of a
	// recent flight late. Count a prolonged stall only once per cooldown.
	peak := max(r.previous, r.peak)
	if peak < 64 || r.paths < 5 || 6*r.late < peak || now.Sub(r.pressure) < recoveryQuiet {
		return
	}
	// Widely separated bursts are independent even on a busy transfer.
	gap := now.Sub(r.pressure)
	r.pressure = now
	if gap >= 3*recoveryQuiet {
		return
	}
	// Leave room for repairs. Never raise an existing bound on a miss.
	next := peak * 4 / 5
	if current := r.activeWindow(now); current > 0 {
		next = min(next, current)
	}
	r.window, r.delivered, r.adjusted = next, 0, now
	r.events++
}

func (r *uploadRecovery) acknowledged(now, sent time.Time, flight int) {
	r.sample(now, flight)
	window := r.activeWindow(now)
	if window == 0 || flight*4 < window*3 || sent.Before(r.adjusted) || now.Sub(r.adjusted) < 2*cellularHedgeLimit {
		return
	}
	// Grow by about one percent per delivered flight under demand.
	r.delivered++
	if r.delivered >= window {
		r.window += max(1, window/96)
		r.delivered = 0
	}
}
