package core

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"
)

var errPathBusy = errors.New("resolver has no spare capacity")

type admission struct {
	wake       chan struct{}
	stream     uint32
	bulk       bool
	op         byte
	started    time.Time
	foreground func() bool
	credit     *flowCredit
}

func (a *admission) isBulk() bool {
	return a.bulk && (a.foreground == nil || !a.foreground())
}

// Wake the selected waiter, not every pending request. Broadcasting here made
// a large pool spend most of its CPU repeatedly contending for adaptiveMu.
func (c *Client) wakeAdmissionsLocked() {
	c.admissionChoiceValid = false
	if next := c.nextAdmissionLocked(); next != nil {
		select {
		case next.wake <- struct{}{}:
		default:
		}
	}
	if len(c.admissions) > 0 && c.admissionTimer == nil && c.ctx.Err() == nil {
		// One timer covers cooldown expiry and aging when no exchange can
		// make progress. Waiting chunks sleep until selected or canceled.
		c.admissionTimer = time.AfterFunc(20*time.Millisecond, func() {
			c.adaptiveMu.Lock()
			defer c.adaptiveMu.Unlock()
			c.admissionTimer = nil
			if c.ctx.Err() == nil && len(c.admissions) > 0 {
				c.wakeAdmissionsLocked()
			}
		})
	}

}
func (c *Client) pathAvailableLocked(addr string, op byte, bulk bool) bool {
	return c.globalAvailableLocked(op, bulk) &&
		c.pathSpareLocked(addr, c.pathLocked(addr), c.health[addr], op, bulk, time.Now()) > 0
}

func (c *Client) globalAvailableLocked(op byte, bulk bool) bool {
	limit := cap(c.dataSlots)
	if bulk && limit > 32 {
		limit -= 8 // keep wire room for short requests
	}
	if limit > 0 && c.leasedData >= limit {
		return false
	}
	if op == opWrite && c.Profile.ProtocolVersion == 4 && cap(c.dataSlots) > 0 {
		tx := c.transmitAdmissionLimitLocked()
		if bulk && tx >= 16 {
			tx -= min(4, tx/16)
		}
		return c.leasedData-c.leasedReads < tx
	}
	if op == opRead && cap(c.readSlots) > 0 {
		limit := c.receiveAdmissionLimitLocked()
		if bulk && c.Profile.ProtocolVersion == 4 && limit >= 16 {
			limit -= min(4, limit/16)
		}
		return c.leasedReads < limit
	}
	return true
}

// Return the exact directional headroom used for both eligibility and
// weighted distribution. A slow or recovering path can borrow fewer credits.
func (c *Client) pathSpareLocked(addr string, p *pathState, health *ResolverHealth, op byte, bulk bool, now time.Time) int {
	if now.Before(p.retryAt) || health != nil && !health.Healthy {
		return 0
	}
	limit := p.limit
	if p.preferTCP {
		limit = min(limit, 5)
	}
	if bulk && limit > 8 {
		limit--
	}
	spare := limit - p.flight
	if spare <= 0 {
		return 0
	}
	settings := c.Profile.ResolverSettings[addr]
	if op == opRead {
		if now.Before(p.readRetryAt) || now.Before(p.rx.retryAt) {
			return 0
		}
		rx := c.readLimitLocked(p)
		if settings.RXWorkers > 0 {
			rx = min(rx, settings.RXWorkers)
		}
		if c.waitingWrites > 0 {
			rx = min(rx, max(1, p.limit/2))
		}
		return min(spare, rx-p.reads)
	}
	limit = settings.TXWorkers
	if p.preferTCP && (limit == 0 || limit > 4) {
		limit = 4
	}
	if limit > 0 {
		spare = min(spare, limit-(p.flight-p.reads))
	}
	return spare
}

func dispatchRTT(p *pathState, h *ResolverHealth, op byte) float64 {
	if op == opRead && p.rx.rtt > 0 {
		return p.rx.rtt
	}
	if op == opWrite && p.txRTT > 0 {
		return p.txRTT
	}
	if h != nil && h.RTTMS > 0 {
		return h.RTTMS
	}
	return 100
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
	}
	p.signal()
	c.wakeAdmissionsLocked()
}

func (c *Client) leasePathLocked(addr string, op byte, bulk bool) func() {
	p := c.reservePathLocked(addr, op, bulk)
	return func() {
		c.adaptiveMu.Lock()
		c.releasePathLocked(p, op, bulk)
		c.adaptiveMu.Unlock()
	}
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

// Bulk redundancy yields to queued unique work. A bounded number of ordered
// heads can use the interactive reserve so loss cannot stall short transfers.
func (c *Client) tryAlternative(primary string, op byte, stream uint32, interactive bool) (string, func(), error) {
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	if interactive {
		if c.interactiveHedges >= 8 {
			return "", nil, errPathBusy
		}
	} else if len(c.admissions) > 0 {
		return "", nil, errPathBusy
	}
	if !c.globalAvailableLocked(op, !interactive) {
		return "", nil, errPathBusy
	}
	best, cost := "", math.MaxFloat64
	now := time.Now()
	for _, g := range c.groups {
		for _, addr := range g.Resolvers {
			h := c.health[addr]
			if addr == primary || h != nil && !h.Healthy {
				continue
			}
			p := c.pathLocked(addr)
			if c.pathSpareLocked(addr, p, h, op, !interactive, now) <= 0 {
				continue
			}
			v := dispatchRTT(p, h, op) * (1 + float64(p.flight)/float64(max(1, p.limit)))
			if v < cost {
				best, cost = addr, v
			}
		}
	}
	if best == "" {
		return "", nil, errPathBusy
	}
	if interactive {
		c.interactiveHedges++
	}
	return best, c.leaseFlowLocked(best, op, !interactive, stream, interactive), nil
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

func (c *Client) acquirePriorityPath(ctx context.Context, preferred []string, op byte, bulk bool, stream uint32, foreground func() bool) (string, func(), error) {
	a := &admission{wake: make(chan struct{}, 1), stream: stream, bulk: bulk, op: op, started: time.Now(), foreground: foreground}
	c.adaptiveMu.Lock()
	key := flowKey{stream, op}
	a.credit = c.flowCreditLocked(key)
	a.credit.waiters++
	c.admissions = append(c.admissions, a)
	if op == opWrite {
		c.waitingWrites++
	}
	c.wakeAdmissionsLocked()
	remove := func() {
		for i, v := range c.admissions {
			if v == a {
				c.admissions = append(c.admissions[:i], c.admissions[i+1:]...)
				break
			}
		}
		if op == opWrite {
			c.waitingWrites--
		}
		a.credit.waiters--
		if a.credit.waiters == 0 && a.credit.flight == 0 {
			delete(c.flowCredits, key)
		}
		c.admissionChoiceValid = false
	}
	for {
		if err := ctx.Err(); err != nil {
			remove()
			c.wakeAdmissionsLocked()
			c.adaptiveMu.Unlock()
			return "", nil, err
		}
		if err := c.ctx.Err(); err != nil {
			remove()
			c.wakeAdmissionsLocked()
			c.adaptiveMu.Unlock()
			return "", nil, err
		}
		turn := c.nextAdmissionLocked() == a
		bulk := a.isBulk()

		chosen := ""
		var chosenPath *pathState
		best, sum := math.MaxFloat64, 0.0
		dir := 0
		if op == opRead {
			dir = 1
		}
		if turn && c.globalAvailableLocked(op, bulk) {
			var inline [100]string
			candidates := inline[:0]
			if len(preferred) == 0 {
				for _, g := range c.groups {
					candidates = append(candidates, g.Resolvers...)
				}
			} else {
				candidates = append(candidates, preferred...)
				for _, g := range c.groups {
					for _, addr := range g.Resolvers {
						if !slices.Contains(preferred, addr) {
							candidates = append(candidates, addr)
						}
					}
				}
			}
			now := time.Now()
			for _, addr := range candidates {
				p, h := c.pathLocked(addr), c.health[addr]
				spare := c.pathSpareLocked(addr, p, h, op, bulk, now)
				if spare <= 0 {
					continue
				}
				rtt := max(1, dispatchRTT(p, h, op))
				cost := rtt * (1 + float64(p.flight)/float64(max(1, p.limit)))
				if bulk {
					weight := float64(spare) / rtt
					sum += weight
					p.dispatchDebt[dir] += weight
					cost = -p.dispatchDebt[dir]
				}
				if cost < best {
					chosen, chosenPath, best = addr, p, cost
				}
			}
		}
		if chosenPath != nil {
			if bulk {
				chosenPath.dispatchDebt[dir] -= sum
			}
			release := c.leaseFlowLocked(chosen, op, bulk, stream, false)
			remove()
			c.wakeAdmissionsLocked()
			if h := c.health[chosen]; h != nil && c.diagnostics.Load() {
				ms := float64(time.Since(a.started).Microseconds()) / 1000
				h.QueueMS = .875*h.QueueMS + .125*ms
				h.MaxQueueMS = max(h.MaxQueueMS, ms)
			}
			c.adaptiveMu.Unlock()
			return chosen, release, nil
		}
		wake := a.wake
		c.adaptiveMu.Unlock()
		select {
		case <-wake:
		case <-ctx.Done():
		case <-c.ctx.Done():
		}
		c.adaptiveMu.Lock()
	}
}

// Flows with fewer requests on the wire get the next available credit. At equal
// credit counts, aged bulk work wins over fresh interactive work. Blocked reads must
// not prevent a writer from using the reserved TX room.
func (c *Client) nextAdmissionLocked() *admission {
	now := time.Now()
	if c.admissionChoiceValid && now.Sub(c.admissionChoiceAt) < 10*time.Millisecond {
		return c.admissionChoice
	}
	var available, checked [4]bool
	ready := func(a *admission, bulk bool) bool {
		class := 0
		if a.op == opRead {
			class = 2
		}
		if bulk {
			class++
		}
		if !checked[class] {
			checked[class] = true
			if !c.globalAvailableLocked(a.op, bulk) {
				return false
			}
			for _, g := range c.groups {
				for _, addr := range g.Resolvers {
					if c.pathSpareLocked(addr, c.pathLocked(addr), c.health[addr], a.op, bulk, now) > 0 {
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
		credit := a.credit
		if credit == nil {
			credit = c.flowCredits[flowKey{a.stream, a.op}]
		}
		score := 0
		if credit != nil {
			score = 2 * credit.flight
		}
		if score >= best {
			continue
		}
		bulk := a.isBulk()
		if bulk && now.Sub(a.started) < 50*time.Millisecond {
			score++
		}
		if score < best && ready(a, bulk) {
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

func (c *Client) leaseFlowLocked(addr string, op byte, bulk bool, stream uint32, interactiveHedge bool) func() {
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
		if interactiveHedge {
			c.interactiveHedges--
		}
		p.streams[stream]--
		if p.streams[stream] == 0 {
			delete(p.streams, stream)
		}
		if credit.flight == 0 && credit.waiters == 0 {
			delete(c.flowCredits, key)
		}
		// Publish both credits before handing off to another waiter.
		c.releasePathLocked(p, op, bulk)
		c.adaptiveMu.Unlock()
	}
}
