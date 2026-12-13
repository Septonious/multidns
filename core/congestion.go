package core

import (
	"context"
	"errors"
	"net"
	"time"
)

// All streams share a resolver's capacity. Per-stream windows alone cannot
// prevent ten busy streams from flooding the same recursive resolver.
// Admission happens before global slots and before starting an exchange timer.
type pathState struct {
	txDeficit, rxDeficit                    float64
	txLate, rxLate                          deliveryRisk
	probeFloor                              float64 // authenticated RTT reference in ms
	baselineRetry                           time.Time
	rx                                      readControl
	preferTCP                               bool
	tcpCursor                               uint32
	udpSuccess, udpProbeAt                  time.Time
	udpFailures, probeFailures              int
	streams                                 map[uint32]int
	lastIssue                               time.Time
	lastSuccess                             time.Time
	failureSince                            time.Time
	lastLoss                                time.Time
	lossBurst                               int
	lastCutMild                             bool
	lastFailure, txChecked                  time.Time
	nextSend                                time.Time
	outcomes                                [128]bool
	outcomePos, outcomeCount, outcomeLosses int
	bulkParked                              bool
	budgetCuts                              int
	readRetryAt                             time.Time
	readFailures                            int
	lossCuts, delayCuts, recoveries         int
	txRTT, txVariance                       float64
	delaySamples                            int

	bulk                                     int
	retryAt                                  time.Time
	flight, reads, waiting, limit, successes int
	wake                                     chan struct{}
	lastCut, lastIdleGrowth                  time.Time
	minRTT                                   float64
	baselineAt                               time.Time
}

func (c *Client) initialWriteLimit(addr string) int {
	return min(c.pathCeiling(addr), max(2, min(8, c.Profile.Window)))
}
func (c *Client) pathLocked(addr string) *pathState {
	if c.paths == nil {
		c.paths = make(map[string]*pathState)
	}
	p := c.paths[addr]
	if p == nil {
		p = &pathState{limit: c.initialWriteLimit(addr), wake: make(chan struct{})}
		p.rx.limit = min(8, max(2, c.Profile.Window))
		c.paths[addr] = p
	}
	return p
}
func (p *pathState) signal() { close(p.wake); p.wake = make(chan struct{}) }
func (c *Client) acquirePath(ctx context.Context, addr string, op byte) (func(), error) {
	if !c.Profile.Adaptive || (op != opRead && op != opWrite) {
		return func() {}, nil
	}
	c.adaptiveMu.Lock()
	p := c.pathLocked(addr)
	p.waiting++
	for {
		if err := ctx.Err(); err != nil {
			p.waiting--
			c.adaptiveMu.Unlock()
			return nil, err
		}
		if err := c.ctx.Err(); err != nil {
			p.waiting--
			c.adaptiveMu.Unlock()
			return nil, net.ErrClosed
		}
		if p.flight < p.limit && (op != opRead || p.reads < max(1, p.limit-2)) {
			p.waiting--
			p.flight++
			if op == opRead {
				p.reads++
			}
			c.adaptiveMu.Unlock()
			return func() {
				c.adaptiveMu.Lock()
				p.flight--
				if op == opRead {
					p.reads--
				}
				p.signal()
				c.adaptiveMu.Unlock()
			}, nil
		}
		wake := p.wake
		c.adaptiveMu.Unlock()
		select {
		case <-wake:
		case <-ctx.Done():
		case <-c.ctx.Done():
		}
		c.adaptiveMu.Lock()
	}
}
func (c *Client) updateCapacityLocked(addr string, size int, op byte, err error, elapsed time.Duration) {
	if !c.Profile.Adaptive || (op != opRead && op != opWrite) {
		return
	}
	p := c.pathLocked(addr)
	now := time.Now()
	if size <= 0 && err == nil {
		// WAIT is not a congestion sample, but it can cautiously restore the
		// startup floor when real queued work is starved after an old loss cut.
		startup := c.initialWriteLimit(addr)
		if (c.Profile.ProtocolVersion != 4 || op == opWrite) && (p.waiting > 0 || len(c.admissions) > 0) && p.limit < startup && now.Sub(p.lastCut) > time.Second && now.Sub(p.lastIdleGrowth) > 500*time.Millisecond {
			p.limit++
			p.recoveries++
			p.lastIdleGrowth = now
			p.signal()
			c.wakeAdmissionsLocked()
		}
		return
	}
	if op == opRead {
		if c.Profile.ProtocolVersion == 4 && err == nil && size >= chunkSize/2 {
			c.observeReceiveDelayLocked(p, elapsed, now)
		}
		c.updateReadCapacityLocked(addr, p, size, err, elapsed, now)
		return
	}
	p.observeOutcome(err != nil)
	if err != nil {
		// A lost read or one lost write cannot invalidate contemporaneous
		// successful upload ACKs. Expire the clock only when write progress stops.
		if op == opWrite && now.Sub(p.txChecked) > max(100*time.Millisecond, time.Duration(2*p.txRTT*float64(time.Millisecond))) {
			p.lastFailure = now
		}
		var ne net.Error
		var de dnsFailure
		if !errors.Is(err, context.DeadlineExceeded) && !(errors.As(err, &ne) && ne.Timeout()) && !(errors.As(err, &de) && de.code == 2) {
			return
		}
		if now.Sub(p.lastLoss) > max(20*time.Millisecond, time.Duration(p.txRTT*float64(time.Millisecond))) {
			p.lossBurst = 0
		}
		p.lossBurst++
		p.lastLoss = now
		// Several losses within one ACK clock reveal a burst before the rolling
		// loss fraction catches up. Escalate a mild cut once, including old packets.
		if p.lastCutMild && p.lossBurst >= 3 {
			p.limit = max(2, p.limit/2)
			p.lastCutMild = false
			p.lossCuts++
			p.successes = 0
			p.lastCut = now
			p.signal()
			c.wakeAdmissionsLocked()
			return
		}
		// Sparse path loss is recoverable ARQ overhead, not proof of queue growth.
		// Unknown/high loss and inflated ACK delay still cause strong backoff.
		mild := p.lossBurst < 3 && p.outcomeCount >= 64 && p.outcomeLosses*100 <= 4*p.outcomeCount && p.txRTT > 0 && p.txRTT < c.writeRTTLimit()
		cooldown := 200 * time.Millisecond
		if mild {
			cooldown = 500 * time.Millisecond
		}
		if now.Sub(p.lastCut) < cooldown || now.Add(-elapsed).Before(p.lastCut) {
			return
		}
		if mild {
			step := 8
			if c.stableCellularUpload(p) {
				step = 16
			}
			p.limit = max(2, p.limit-max(1, (p.limit+step-1)/step))
		} else {
			p.limit = max(2, p.limit/2)
		}
		p.lastCutMild = mild
		p.lossCuts++
		p.successes = 0
		p.lastCut = now
		p.signal()
		return
	}
	// Read replies, including nonempty ones, can include the server's deliberate
	// 80 ms wait. They cannot identify network congestion. Use smoothed write ACK
	// timing, sustained samples and a jitter allowance instead of individual reads.
	if op == opWrite {
		if now.Add(-elapsed).After(p.lastFailure) {
			p.txChecked = now
		}
		rtt := float64(elapsed.Microseconds()) / 1000
		if p.minRTT == 0 || rtt < p.minRTT || now.Sub(p.baselineAt) > 30*time.Second {
			p.minRTT = rtt
			p.baselineAt = now
		}
		if p.txRTT == 0 {
			p.txRTT = rtt
		} else {
			p.txVariance = .75*p.txVariance + .25*absFloat(rtt-p.txRTT)
			p.txRTT = .875*p.txRTT + .125*rtt
		}
		if c.wideCellularPool() && p.txRTT <= cellularServiceMS && c.stableCellularUpload(p) {
			c.promptWriteAt = now
		}
		// A variance allowance cannot override the absolute loaded-RTT guard.
		hard := c.writeRTTLimit()
		if p.txRTT > hard && now.Sub(p.lastCut) > 200*time.Millisecond && !now.Add(-elapsed).Before(p.lastCut) {
			p.limit = max(2, p.limit/2)
			p.budgetCuts++
			p.lastCutMild = false
			p.lastCut = now
			p.successes = 0
			p.signal()
			c.wakeAdmissionsLocked()
			return
		}
		threshold := min(hard, p.minRTT+max(c.writeDelayTargetMS(p), 4*p.txVariance))
		if p.txRTT > threshold {
			p.delaySamples++
		} else {
			p.delaySamples = 0
		}
		if p.delaySamples >= 4 && now.Sub(p.lastCut) > max(500*time.Millisecond, time.Duration(4*p.minRTT)*time.Millisecond) && !now.Add(-elapsed).Before(p.lastCut) {
			p.limit = max(2, p.limit-max(1, p.limit/5))
			p.delayCuts++
			p.lastCutMild = false
			p.successes = 0
			p.delaySamples = 0
			p.lastCut = now
			p.signal()
			c.wakeAdmissionsLocked()
			return
		}
	}

	// Replies from requests sent before a cut cannot immediately regrow the
	// reduced budget. Require new evidence after the old burst has drained.
	if now.Sub(p.lastCut) < 200*time.Millisecond || now.Add(-elapsed).Before(p.lastCut) {
		return
	}
	p.successes++
	// A busy, clean path can earn its first few credits before a full
	// history is available. The normal loss and delay cuts above still win.
	round := p.limit
	if p.flight-p.reads >= p.limit/2 {
		if c.stableCellularUpload(p) {
			round = max(4, (round+1)/2)
			if c.wideCellularPool() && p.limit < 40 && p.outcomeLosses == 0 {
				round = max(4, (p.limit+3)/4)
			}
		} else if c.wideCellularPool() && p.bulk > 0 && p.limit < 20 && p.outcomeCount >= 8 && p.outcomeCount < 64 &&
			p.outcomeLosses == 0 && p.lastCut.IsZero() && p.txRTT <= cellularServiceMS && p.txLate.score(now) < .02 && c.promptUpload(p) {
			round = max(4, (p.limit+3)/4)
		}
	}
	if p.successes >= round && p.limit < c.pathCeiling(addr) {
		p.limit++
		p.successes = 0
		p.signal()
	}
}

// cellularBulkDelaySlack widens the soft delay-cut latency target for a clean
// cellular bulk path. Cellular pairs a high, variable base RTT with deep carrier
// buffers, so the default tight target reads baseline carrier latency as queue
// growth and cuts the window of a path that is losing nothing, capping bulk
// upload far below the link. Loss cuts and the absolute loaded-RTT guard still
// bound it, and local app-side bufferbloat is bounded separately by the upload
// receive-buffer cap, so tolerating more queueing here is a throughput win with
// its downside contained.
//
// This slack is deliberately NOT extended to Wi-Fi. rc5 tried a ×2 Wi-Fi slack on
// the theory that the Wi-Fi in-flight sawtooth was spurious cutting; field traces
// disproved it. Wi-Fi uplink buffers are shallow, so the tight delay-cut was
// holding the window just below the loss cliff (in-flight ~400); widening it let
// the window overshoot to ~800, where the uplink drops a whole burst at once (a
// single sample showed ~600 timeouts), and the ordered upload window then stalls.
// The sawtooth was the controller working, not misfiring; Wi-Fi keeps the tight
// target.
const cellularBulkDelaySlack = 3.0

// writeDelayTargetMS is the added latency, over a path's own baseline RTT, that
// the soft delay cut tolerates before backing off. It is the configured latency
// target except on a clean cellular bulk path, where it is widened.
func (c *Client) writeDelayTargetMS(p *pathState) float64 {
	target := float64(c.Profile.LatencyTargetMS)
	if c.onCellular() && p.bulk > 0 && p.outcomeCount >= 32 && p.outcomeLosses*100 <= 2*p.outcomeCount {
		target *= cellularBulkDelaySlack
	}
	return target
}

// A busy downloader can increase its read window independently. The larger
// directional window determines the shared wire ceiling, while each direction
// still has to earn its own credits.
func (c *Client) sharedPathLimitLocked(p *pathState) int {
	if c.Profile.ProtocolVersion == 4 {
		return max(p.limit, c.readLimitLocked(p)+2)
	}
	return p.limit
}

func (c *Client) pathCeiling(addr string) int {
	settings := c.resolverSettings(addr)
	if settings.TXWorkers > 0 && settings.RXWorkers > 0 {
		return max(2, max(settings.TXWorkers, settings.RXWorkers))
	}
	return 64
}

func absFloat(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

// Keep the two-way application estimate (two DNS RTTs plus server wait) within
// the configured budget. This cannot promise a bound on arbitrary Internet RTT.
func (c *Client) writeRTTLimit() float64 { return max(10, float64(c.Profile.LoadedRTTLimitMS-80)/2) }
func (p *pathState) observeOutcome(failed bool) {
	if p.outcomeCount == len(p.outcomes) {
		if p.outcomes[p.outcomePos] {
			p.outcomeLosses--
		}
	} else {
		p.outcomeCount++
	}
	p.outcomes[p.outcomePos] = failed
	if failed {
		p.outcomeLosses++
	}
	p.outcomePos = (p.outcomePos + 1) % len(p.outcomes)
}

// Recent send-loss fraction over the rolling outcome window, once enough samples
// exist to be meaningful. Rate-limited resolvers surface here as sustained loss
// even while their idle-load RTT stays low.
func (c *Client) pathRecentLoss(p *pathState) float64 {
	if p.outcomeCount < 32 {
		return 0
	}
	return float64(p.outcomeLosses) / float64(p.outcomeCount)
}

// bulkLossGate is the recent-loss fraction past which a resolver is treated as
// rate-limited and parked from bulk dispatch while clean paths can carry the
// load. The congestion controller already treats sustained loss above ~4% as a
// strong backoff signal; 12% is well clear of ARQ noise and marks a path whose
// drops cost the shared window more than its goodput returns. bulkUnparkGate is
// the lower edge of the hysteresis band: a parked path is only readmitted once
// its loss falls under it, so a resolver that is lossy only when flooded does
// not flap back in the moment parking lets its measured loss decay.
const (
	bulkLossGate   = 0.12
	bulkUnparkGate = 0.08
)

// pathBulkParkedLocked latches whether a path is excluded from bulk dispatch,
// with hysteresis around the loss gate, and returns the latched state.
func (c *Client) pathBulkParkedLocked(p *pathState) bool {
	loss := c.pathRecentLoss(p)
	if p.bulkParked {
		if loss < bulkUnparkGate {
			p.bulkParked = false
		}
	} else if loss >= bulkLossGate {
		p.bulkParked = true
	}
	return p.bulkParked
}

// Isolated loss on an otherwise clean, busy cellular path still cuts its
// window. A complete pause on top of that cut drains an entire ACK clock.
func (c *Client) stableCellularUpload(p *pathState) bool {
	return c.Profile.ProtocolVersion == 4 && c.onCellular() &&
		p.outcomeCount >= 64 && p.outcomeLosses*100 <= 2*p.outcomeCount &&
		c.promptUpload(p)
}

func (c *Client) promptUpload(p *pathState) bool {
	return p.txRTT > 0 && p.minRTT > 0 && p.txRTT <= p.minRTT+float64(c.Profile.LatencyTargetMS) &&
		p.txRTT < c.writeRTTLimit() && !p.preferTCP
}

// A primary that lost a race was often cancelled before it could report a
// timeout. Keep that evidence separate from confirmed loss and AIMD. Count
// service deadline misses and errors, decay on replies and forget idle history.
// This is a scheduling signal, not a packet loss estimate.
type deliveryRisk struct {
	value float64
	at    time.Time
}

func (r *deliveryRisk) score(now time.Time) float64 {
	if now.Sub(r.at) > 5*time.Second {
		return 0
	}
	return r.value
}
func (r *deliveryRisk) observe(now time.Time, late bool) {
	r.value = r.score(now) * 31 / 32
	if late {
		r.value += 1.0 / 32
	}
	r.at = now
}
func (p *pathState) risk(op byte) *deliveryRisk {
	if op == opRead {
		return &p.rxLate
	}
	return &p.txLate
}
