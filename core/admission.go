package core

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"
)

var errPathBusy = errors.New("resolver has no spare capacity")

// How many waiters one wake event may admit in a single lock hold. A completion
// or capacity recovery previously woke exactly one waiter, which then re-scanned
// the queue and leased itself; in-flight could only grow by one admit per
// goroutine wakeup and per contended adaptiveMu handoff. With a deep queue and
// plenty of idle per-path capacity that drains far slower than the pool can
// carry, so clean resolvers sit nearly idle while upload stalls. The pump below
// instead leases up to this many waiters under the one lock it already holds and
// hands each its chosen path, so the woken goroutines return immediately without
// re-scanning. The bound keeps any single lock hold short.
const admissionPumpBatch = 16

type admission struct {
	wake         chan struct{}
	stream       uint32
	bulk         bool
	op           byte
	started      time.Time
	foreground   func() bool
	bytes        int
	credit       *flowCredit
	preferred    []string
	grantAddr    string
	grantRelease func()
}

func (a *admission) isBulk() bool {
	return a.bulk && (a.foreground == nil || !a.foreground())
}

// Admit as many queued waiters as free capacity allows, up to admissionPumpBatch,
// in the single lock hold the caller already owns. Each iteration picks the next
// waiter in nextAdmissionLocked fairness order, leases its path here, and hands it
// the result through its grant fields before signalling it; the woken goroutine
// returns immediately without re-scanning the queue. This replaces the old
// one-waiter-per-wake handoff, which could only grow in-flight by a single admit
// per goroutine wakeup. Broadcasting every waiter is still avoided — only waiters
// that actually get a lease are woken, so there is no re-scan storm on adaptiveMu.
func (c *Client) wakeAdmissionsLocked() {
	c.admissionChoiceValid = false
	for i := 0; c.ctx.Err() == nil && i < admissionPumpBatch; i++ {
		a := c.nextAdmissionLocked()
		if a == nil {
			break
		}
		// Only a waiter with a wake channel has a goroutine parked to consume the
		// grant and eventually release the lease; every queued waiter from
		// acquirePriorityPath has one. Leasing for a detached admission would leak
		// the lease, so stop the pass rather than skip it (the same waiter would be
		// re-selected and spin).
		if a.wake == nil {
			break
		}
		addr, release, ok := c.selectAndLeaseLocked(a)
		if !ok {
			break
		}
		a.grantAddr, a.grantRelease = addr, release
		if h := c.health[addr]; h != nil && c.diagnostics.Load() {
			ms := float64(time.Since(a.started).Microseconds()) / 1000
			h.QueueMS = .875*h.QueueMS + .125*ms
			h.MaxQueueMS = max(h.MaxQueueMS, ms)
		}
		c.removeAdmissionLocked(a)
		select {
		case a.wake <- struct{}{}:
		default:
		}
	}
	c.armAdmissionTimerLocked()
}

// removeAdmissionLocked drops a from the shared queue and releases its waiter and
// flow-credit bookkeeping. It is called exactly once per admission — by the pump
// when the waiter is granted a path, or by the waiter itself when its context ends
// before a grant.
func (c *Client) removeAdmissionLocked(a *admission) {
	for i, v := range c.admissions {
		if v == a {
			copy(c.admissions[i:], c.admissions[i+1:])
			c.admissions[len(c.admissions)-1] = nil
			c.admissions = c.admissions[:len(c.admissions)-1]
			break
		}
	}
	if a.op == opWrite {
		c.waitingWrites--
	}
	credit := a.credit
	if credit == nil {
		credit = c.flowCredits[flowKey{a.stream, a.op}]
	}
	if credit != nil {
		credit.waiters--
		if credit.flight == 0 && credit.waiters == 0 {
			delete(c.flowCredits, flowKey{a.stream, a.op})
		}
	}
	c.admissionChoiceValid = false
}

// selectAndLeaseLocked chooses a path for an admission the pump has already
// selected and leases it, returning ok=false if the direction pacer is not yet
// satisfied or no path has spare capacity (e.g. every clean path is parked). It
// carries the same per-flow fairness, loss-aware deficit weighting, lossy-path
// parking and pacer accounting the waiter used to run inline.
func (c *Client) selectAndLeaseLocked(a *admission) (string, func(), bool) {
	op, bulk := a.op, a.isBulk()
	now := time.Now()
	if p := c.directionPacer(op); p != nil && a.bytes > 0 && p.wait(now, a.bytes, bulk) > 0 {
		return "", nil, false
	}
	var inline [100]string
	candidates := append(inline[:0], a.preferred...)
	for _, group := range c.groups {
		for _, addr := range group.Resolvers {
			if !slices.Contains(a.preferred, addr) {
				candidates = append(candidates, addr)
			}
		}
	}
	// Snapshot eligibility once. Both dispatch passes run with adaptiveMu
	// held, so the clock and the available slots must agree across passes.
	eligible := candidates[:0]
	healthy, lossy := 0, 0
	for _, addr := range candidates {
		if !c.pathAvailableAtLocked(addr, op, bulk, now) {
			continue
		}
		eligible = append(eligible, addr)
		if bulk && op == opWrite {
			if c.pathBulkParkedLocked(c.paths[addr]) {
				lossy++
			} else {
				healthy++
			}
		}
	}
	parkLossy := healthy >= 3 && healthy >= lossy
	chosen := ""
	best := math.MaxFloat64
	sum := 0.0
	var selected *float64
	for _, addr := range eligible {
		p := c.paths[addr]
		h := c.health[addr]
		rtt := 100.0
		if h != nil && h.RTTMS > 0 {
			rtt = h.RTTMS
		}
		var cost float64
		var deficit *float64
		if bulk {
			if parkLossy && p.bulkParked {
				continue
			}
			free, deliver := max(1, p.limit-p.flight), max(.05, 1-c.pathRecentLoss(p))
			deficit = &p.txDeficit
			if c.Profile.ProtocolVersion == 4 {
				// Do not spend one direction's scheduling credit on the other.
				// Prefer a path ready to send over one with a pacing backlog.
				next := p.nextSend
				if op == opRead {
					deficit = &p.rxDeficit
					free = max(1, c.readLimitLocked(p)-p.reads)
					deliver = 1
					next = p.rx.nextSend
					if p.rx.rtt > 0 && now.Sub(p.rx.checked) < 10*time.Second {
						rtt = p.rx.rtt
					}
				} else if p.txRTT > 0 && now.Sub(p.txChecked) < 10*time.Second {
					rtt = p.txRTT
				}
				deliver /= 1 + 6*p.risk(op).score(now)
				if next.After(now) {
					rtt += float64(next.Sub(now)) / float64(time.Millisecond)
				}
			}
			// Favor paths likely to complete within one upload flight. Retain
			// positive weight for every eligible path when the fast ones fill.
			if op == opWrite && c.wideCellularPool() && now.Sub(c.promptWriteAt) < time.Second {
				if service := rtt + 2*p.txVariance; service > cellularServiceMS {
					ratio := cellularServiceMS / service
					cube := ratio * ratio * ratio
					deliver *= cube * cube
				}
			}
			weight := float64(free) * deliver * deliver / rtt
			sum += weight
			*deficit += weight
			cost = -*deficit
		} else {
			cost = c.foregroundCostLocked(p, h, rtt, now, op)
		}
		if cost < best {
			chosen, best, selected = addr, cost, deficit
		}
	}
	if chosen == "" {
		return "", nil, false
	}
	if selected != nil {
		*selected -= sum
	}
	if pacer := c.directionPacer(op); pacer != nil {
		pacer.bytes -= float64(a.bytes)
	}
	return chosen, c.leaseFlowLocked(chosen, op, bulk, a.stream, false), true
}

func (c *Client) armAdmissionTimerLocked() {
	if len(c.admissions) == 0 || c.ctx.Err() != nil {
		if c.admissionTimer != nil {
			c.admissionTimer.Stop()
			c.admissionTimer = nil
		}
		return
	}
	now := time.Now()
	delay := 20 * time.Millisecond
	for _, p := range []*directionPacer{&c.txPacer, &c.rxPacer} {
		if !p.wakeAt.IsZero() {
			delay = min(delay, max(time.Millisecond, p.wakeAt.Sub(now)))
		}
	}
	at := now.Add(delay)
	if c.admissionTimer != nil {
		if !at.Before(c.admissionWakeAt) {
			return
		}
		c.admissionTimer.Stop()
	}
	c.admissionWakeAt = at
	if delay < 20*time.Millisecond && c.diagnostics.Load() {
		for _, p := range []*directionPacer{&c.txPacer, &c.rxPacer} {
			if !p.wakeAt.IsZero() && !p.wakeAt.After(at) {
				p.delayed++
			}
		}
	}
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		c.adaptiveMu.Lock()
		defer c.adaptiveMu.Unlock()
		if c.admissionTimer != timer {
			return
		}
		c.admissionTimer = nil
		if c.ctx.Err() == nil && len(c.admissions) > 0 {
			c.wakeAdmissionsLocked()
		}
	})
	c.admissionTimer = timer
}

// Permit one repair per 16 active writes above the eight-slot baseline.
// Keep the existing per-path, global and byte limits.
func (c *Client) repairLimitLocked(op byte) int {
	if op == opWrite && c.wideCellularPool() && time.Since(c.promptWriteAt) < time.Second {
		return max(8, min(48, c.leasedWrites/16))
	}
	return 8
}

func (c *Client) foregroundReserve(limit int, op byte) int {
	if op == opWrite && c.wideCellularPool() {
		return max(1, min(3, limit/8))
	}
	return 1
}

func (c *Client) pathAvailableLocked(addr string, op byte, bulk bool) bool {
	return c.pathAvailableAtLocked(addr, op, bulk, time.Now())
}

func (c *Client) pathAvailableAtLocked(addr string, op byte, bulk bool, now time.Time) bool {
	// Reserve global credits in the fair queue, before assigning a resolver.
	// Otherwise unsent reads can occupy path leases behind the global RX cap.
	if cap(c.dataSlots) > 0 && c.leasedData >= cap(c.dataSlots) {
		return false
	}
	// Leave a small amount of real wire room for interactive traffic rather
	// than placing its next packet behind a complete bulk window.
	if bulk && cap(c.dataSlots) > 32 && c.leasedData >= cap(c.dataSlots)-8 {
		return false
	}
	if op == opRead && cap(c.readSlots) > 0 {
		limit := c.receiveLimitLocked()
		if bulk && c.Profile.ProtocolVersion == 4 && limit >= 16 {
			limit -= min(4, limit/16)
		}
		if c.leasedReads >= limit {
			return false
		}
	}
	if op == opWrite {
		limit := c.transmitLimitLocked()
		// After a delay cut the write limit can sit far below dataSlots.
		// Preserve a small reserve *inside* that limit so a missing ordered
		// write or interactive request need not wait behind a full bulk flight.
		if bulk && limit < cap(c.dataSlots) && limit >= 32 {
			limit -= min(8, limit/32)
		}
		if c.leasedWrites >= limit {
			return false
		}
	}
	p := c.pathLocked(addr)
	if now.Before(p.retryAt) {
		return false
	}
	if h := c.health[addr]; h != nil && !h.Healthy {
		if p.flight > 0 {
			return false
		}
	}
	settings := c.resolverSettings(addr)
	// Small windows retain all their credits; larger windows keep a small reserve
	// available for a short foreground request.
	limit := c.sharedPathLimitLocked(p)
	if p.preferTCP {
		limit = min(limit, 5)
	}
	if bulk && limit > 8 {
		limit -= c.foregroundReserve(limit, op)
	}
	if p.flight >= limit {
		return false
	}
	if op == opRead {
		if now.Before(p.readRetryAt) || now.Before(p.rx.retryAt) {
			return false
		}
		rx := c.readLimitLocked(p)
		if settings.RXWorkers > 0 {
			rx = min(rx, settings.RXWorkers)
		}
		// A read long-poll carries no upstream data. Reserve half the path for
		// upload whenever writers are waiting, rather than starving their ACKs.
		if c.waitingWrites > 0 {
			rx = min(rx, max(1, p.limit/2))
		}
		return p.reads < rx
	}
	if c.Profile.ProtocolVersion == 4 {
		tx := p.limit
		if bulk && tx > 8 {
			tx -= c.foregroundReserve(tx, op)
		}
		if p.flight-p.reads >= tx {
			return false
		}
	}
	if p.preferTCP && p.flight-p.reads >= 4 {
		return false
	}
	return settings.TXWorkers == 0 || p.flight-p.reads < settings.TXWorkers
}
func (c *Client) leasePathLocked(addr string, op byte, bulk bool) func() {
	p := c.reservePathLocked(addr, op, bulk)
	return func() {
		c.adaptiveMu.Lock()
		c.releasePathLocked(p, op, bulk)
		c.adaptiveMu.Unlock()
	}
}

func (c *Client) reservePathLocked(addr string, op byte, bulk bool) *pathState {
	p := c.pathLocked(addr)
	c.leasedData++
	p.flight++
	if bulk {
		p.bulk++
	}
	if op == opRead {
		p.reads++
		c.leasedReads++
	} else if op == opWrite {
		c.leasedWrites++
		if bulk {
			c.bulkWrites++
		}
	}
	return p
}

func (c *Client) releasePathLocked(p *pathState, op byte, bulk bool) {
	p.flight--
	c.leasedData--
	if bulk {
		p.bulk--
	}
	if op == opRead {
		p.reads--
		c.leasedReads--
	} else if op == opWrite {
		c.leasedWrites--
		if bulk {
			c.bulkWrites--
			if c.bulkWrites == 0 {
				c.writeGuard.resetWindow()
			}
		}
	}
	if p.waiting > 0 {
		p.signal()
	}
	c.wakeAdmissionsLocked()
}

func (c *Client) tryPath(addr string, op byte, streams ...uint32) (func(), error) {
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	if len(c.admissions) > 0 || !c.pathAvailableLocked(addr, op, true) {
		return nil, errPathBusy
	}
	stream := uint32(0)
	if len(streams) > 0 {
		stream = streams[0]
	}
	return c.leaseFlowLocked(addr, op, true, stream, false), nil
}

// Bulk redundancy yields to queued unique work. A few ordered heads can
// use the foreground reserve to prevent a single drop from stalling a flow.
func (c *Client) tryAlternative(primary string, op byte, stream uint32, bytes int, foreground bool) (string, func(), error) {
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	if foreground && c.orderedHedges >= c.repairLimitLocked(op) || !foreground && len(c.admissions) > 0 {
		return "", nil, errPathBusy
	}
	pacer := c.directionPacer(op)
	if pacer != nil && bytes > 0 && pacer.wait(time.Now(), bytes, !foreground) > 0 {
		return "", nil, errPathBusy
	}
	now := time.Now()
	best, cost := "", math.MaxFloat64
	for _, g := range c.groups {
		for _, addr := range g.Resolvers {
			if addr == primary || !c.pathAvailableAtLocked(addr, op, !foreground, now) {
				continue
			}
			p := c.pathLocked(addr)
			rtt := 100.0
			if h := c.health[addr]; h != nil {
				if !h.Healthy {
					continue
				}
				if h.RTTMS > 0 {
					rtt = h.RTTMS
				}
			}
			v := c.foregroundCostLocked(p, c.health[addr], rtt, now, op)
			// Avoid using the final interactive slot for a backup if possible.
			if op == opWrite && c.wideCellularPool() && p.limit >= 12 && p.flight >= p.limit-2 {
				v += 100
			}
			if v < cost {
				best, cost = addr, v
			}
		}
	}
	if best == "" {
		return "", nil, errPathBusy
	}
	if pacer != nil {
		pacer.bytes -= float64(bytes)
	}
	if foreground {
		c.orderedHedges++
	}
	return best, c.leaseFlowLocked(best, op, !foreground, stream, foreground), nil
}

// One shared admission queue with per-flow fairness replaces hundreds of requests
// pinned to individual resolvers. A waiting chunk has no resolver ownership:
// removal of any failed path immediately redistributes its waiting work.
func (c *Client) acquireAnyPath(ctx context.Context, preferred []string, op byte, bulk bool, streams ...uint32) (string, func(), error) {
	stream := uint32(0)
	if len(streams) > 0 {
		stream = streams[0]
	}
	return c.acquirePriorityPath(ctx, preferred, op, bulk, stream, nil)
}

func (c *Client) acquirePriorityPath(ctx context.Context, preferred []string, op byte, bulk bool, stream uint32, foreground func() bool, charge ...int) (string, func(), error) {
	a := &admission{wake: make(chan struct{}, 1), stream: stream, bulk: bulk, op: op, started: time.Now(), foreground: foreground, preferred: preferred}
	if len(charge) > 0 {
		a.bytes = charge[0]
	}
	c.adaptiveMu.Lock()
	a.credit = c.flowCreditLocked(flowKey{stream, op})
	a.credit.waiters++
	c.admissions = append(c.admissions, a)
	if op == opWrite {
		c.waitingWrites++
	}
	// The pump may lease a path for this waiter straight away, so check the grant
	// before sleeping.
	c.wakeAdmissionsLocked()
	for {
		if a.grantRelease != nil {
			release, addr := a.grantRelease, a.grantAddr
			if err := ctx.Err(); err != nil {
				c.releaseLeaseLocked(release)
				c.adaptiveMu.Unlock()
				return "", nil, err
			}
			if err := c.ctx.Err(); err != nil {
				c.releaseLeaseLocked(release)
				c.adaptiveMu.Unlock()
				return "", nil, err
			}
			c.adaptiveMu.Unlock()
			return addr, release, nil
		}
		if err := ctx.Err(); err != nil {
			c.removeAdmissionLocked(a)
			c.wakeAdmissionsLocked()
			c.adaptiveMu.Unlock()
			return "", nil, err
		}
		if err := c.ctx.Err(); err != nil {
			c.removeAdmissionLocked(a)
			c.wakeAdmissionsLocked()
			c.adaptiveMu.Unlock()
			return "", nil, err
		}
		wake := a.wake
		c.armAdmissionTimerLocked()
		c.adaptiveMu.Unlock()
		select {
		case <-wake:
		case <-ctx.Done():
		case <-c.ctx.Done():
		}
		c.adaptiveMu.Lock()
	}
}

// releaseLeaseLocked runs a lease's release function while the caller already
// holds adaptiveMu, used when a waiter is granted a path but its context has
// already ended so the lease must be handed straight back.
func (c *Client) releaseLeaseLocked(release func()) {
	c.adaptiveMu.Unlock()
	release()
	c.adaptiveMu.Lock()
}

// Flows with fewer requests on the wire get the next available credit. At equal
// credit counts, aged bulk work wins over fresh interactive work. Blocked reads must
// not prevent a writer from using the reserved TX room.
func (c *Client) nextAdmissionLocked() *admission {
	now := time.Now()
	if c.admissionChoiceValid && now.Sub(c.admissionChoiceAt) < 10*time.Millisecond {
		return c.admissionChoice
	}
	var available, checked [16]bool
	c.txPacer.wakeAt, c.rxPacer.wakeAt = time.Time{}, time.Time{}
	ready := func(a *admission) bool {
		class := int(a.op) * 2
		bulk := a.isBulk()
		if bulk {
			class++
		}
		if !checked[class] {
			checked[class] = true
			for _, g := range c.groups {
				for _, addr := range g.Resolvers {
					if c.pathAvailableAtLocked(addr, a.op, bulk, now) {
						available[class] = true
						return true
					}
				}
			}
		}
		return available[class]
	}
	var chosen *admission
	best := int(^uint(0) >> 1)
	for _, a := range c.admissions {
		if p := c.directionPacer(a.op); p != nil && a.bytes > 0 {
			if delay := p.wait(now, a.bytes, a.isBulk()); delay > 0 {
				at := now.Add(delay)
				if p.wakeAt.IsZero() || at.Before(p.wakeAt) {
					p.wakeAt = at
				}
				continue
			}
		}
		credit := a.credit
		if credit == nil {
			credit = c.flowCredits[flowKey{a.stream, a.op}]
		}
		score := 0
		if credit != nil {
			score = 2 * credit.flight
		}
		if a.isBulk() && now.Sub(a.started) < 50*time.Millisecond {
			score++
		}
		if score < best && ready(a) {
			chosen, best = a, score
			if score == 0 {
				break
			}
		}
	}

	c.admissionChoice = chosen
	c.admissionChoiceAt = now
	c.admissionChoiceValid = true
	return chosen
}

type flowCredit struct {
	flight  int
	waiters int
}

func (c *Client) flowCreditLocked(key flowKey) *flowCredit {
	if c.flowCredits == nil {
		c.flowCredits = make(map[flowKey]*flowCredit)
	}
	credit := c.flowCredits[key]
	if credit == nil {
		credit = new(flowCredit)
		c.flowCredits[key] = credit
	}
	return credit
}

func (c *Client) leaseFlowLocked(addr string, op byte, bulk bool, stream uint32, hedge bool) func() {
	p := c.reservePathLocked(addr, op, bulk)
	key := flowKey{stream, op}
	credit := c.flowCreditLocked(key)
	credit.flight++
	if p.streams == nil {
		p.streams = map[uint32]int{}
	}
	p.streams[stream]++
	return func() {
		c.adaptiveMu.Lock()
		credit.flight--
		if hedge {
			c.orderedHedges--
		}
		p.streams[stream]--
		if p.streams[stream] == 0 {
			delete(p.streams, stream)
		}
		if credit.flight == 0 && credit.waiters == 0 {
			delete(c.flowCredits, key)
		}
		c.releasePathLocked(p, op, bulk)
		c.adaptiveMu.Unlock()
	}
}

// Include variability and delivery risk when choosing an ordered head or
// backup. An unreliable but fast resolver stays eligible as a last resort.
// A recent failure decays with time, so recovered paths can earn traffic.
func (c *Client) foregroundCostLocked(p *pathState, h *ResolverHealth, rtt float64, now time.Time, op byte) float64 {
	load := float64(p.flight) / float64(max(1, p.limit))
	if c.wideCellularPool() && op != opWrite {
		load *= .2
	}
	cost := rtt * (1 + load)
	if c.Profile.ProtocolVersion != 4 {
		return cost
	}
	if h != nil {
		cost += min(rtt, 2*h.RTTVarianceMS)
		if !h.Healthy {
			cost += 1000
		}
	}
	cost += 600 * p.risk(op).score(now)
	// On large cellular pools the write-loss window can be dominated by
	// long upload questions. Read failures already feed their own risk score.
	if op != opRead || !c.wideCellularPool() {
		cost += 600 * c.pathRecentLoss(p)
		if age := now.Sub(p.lastIssue); age < time.Second {
			cost += 80 * (1 - age.Seconds())
		}
	}
	if p.preferTCP {
		cost += 50
	}
	return cost
}
