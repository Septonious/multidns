package core

import "time"

// cellularOffer soft-limits new bulk upload work when several independent
// paths lose writes together. It never revokes outstanding leases. The hard
// delay guard, pacing, path windows and negotiated peer limit still apply.
// All accesses are under adaptiveMu.
type cellularOffer struct {
	start, last, adjusted   time.Time
	samples, lost, peak     int
	paths                   [8]*pathState
	limit, cuts, recoveries int
}

// A shared delay cut already limits all writes. Retire the softer
// loss response, and do not count delayed outcomes from the same
// congestion episode towards another cut.
func (g *cellularOffer) onDelayCut(now time.Time) {
	*g = cellularOffer{cuts: g.cuts, recoveries: g.recoveries, adjusted: now.Add(time.Second)}
}

func (g *cellularOffer) current(now time.Time) int {
	if g.limit == 0 || now.Sub(g.last) >= 2*time.Second {
		return 0
	}
	return g.limit
}

func (g *cellularOffer) observe(now, sent time.Time, path *pathState, lost bool, used, flight int) {
	if sent.Before(g.adjusted) {
		return
	}
	if now.Sub(g.last) >= 2*time.Second {
		*g = cellularOffer{cuts: g.cuts, recoveries: g.recoveries}
	}
	if g.start.IsZero() || now.Sub(g.last) > 250*time.Millisecond {
		g.start, g.samples, g.lost, g.peak = now, 0, 0, 0
		clear(g.paths[:])
	}
	g.last = now
	g.samples++
	g.peak = max(used, g.peak)
	if lost {
		g.lost++
		for i, p := range g.paths {
			if p == path || p == nil {
				g.paths[i] = path
				break
			}
		}
	}
	if now.Sub(g.start) < 125*time.Millisecond {
		return
	}
	g.start = time.Time{}
	if g.samples < 128 || g.peak < 100 || now.Sub(g.adjusted) < 500*time.Millisecond {
		return
	}
	// Cut relative to observed use, not the much larger slot array. Below
	// half a flight the individual paths and delay guard own backoff.
	if g.paths[len(g.paths)-1] != nil && g.lost*40 >= g.samples {
		next := max(flight/2, min(flight, g.peak)*2/3)
		if next < g.peak && (g.limit == 0 || next < g.limit) {
			g.limit, g.adjusted = next, now
			g.cuts++
		}
	} else if g.limit > 0 && now.Sub(g.adjusted) >= time.Second && g.lost*100 < g.samples && g.peak*5 >= g.limit*4 {
		g.limit += max(1, flight/32)
		if g.limit >= flight {
			g.limit = 0
		}
		g.adjusted = now
		g.recoveries++
	}
}
