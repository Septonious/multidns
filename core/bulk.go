package core

import "time"

// A prompt ACK provides evidence for cellular scheduling decisions.
const cellularServiceMS = 75
const cellularHedgeLimit = 100 * time.Millisecond

func (c *Client) wideCellularPool() bool {
	return c.Profile.ProtocolVersion == 4 && c.onCellular() && cap(c.dataSlots) >= largeUploadWindow
}

// Use the same estimate for sizing the upload window and choosing a path.
// Counting every slow path at full capacity forces ordered streams to wait
// on paths that the dispatcher would otherwise use only as a last resort.
func cellularWriteWeight(rtt, variation float64) float64 {
	service := rtt + 2*variation
	if service <= cellularServiceMS {
		return 1
	}
	ratio := cellularServiceMS / service
	return ratio * ratio * ratio
}

// Payload/time from one exchange is a service rate, not aggregate goodput.
// Multiply by usable parallelism before distributing unique bulk work. Keep
// group redundancy as a delayed hedge rather than duplicating every chunk.
func (c *Client) bulkTargets(targets []string, op byte, bulk ...bool) ([]string, time.Duration) {
	if len(targets) < 2 {
		return targets, 0
	}
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	if c.pathDeficits == nil {
		c.pathDeficits = map[string]float64{}
	}
	interactive := len(bulk) > 0 && !bulk[0]
	bestCost := 1e300
	chosen := 0
	highest := -1e300
	sum := 0.0
	for i, addr := range targets {
		p := c.pathLocked(addr)
		rtt, rate := 100.0, 0.0
		if h := c.health[addr]; h != nil {
			if h.RTTMS > 0 {
				rtt = h.RTTMS
			}
			rate = h.UploadRate
			if op == opRead {
				rate = h.DownloadRate
			}
		}
		if rate <= 0 {
			size := c.uploadSize
			if op == opRead {
				size = chunkSize
			}
			rate = float64(size) * 1000 / rtt
		}
		capacity := p.limit
		if op == opRead {
			capacity = max(1, capacity-2)
		}
		weight := rate * float64(capacity) / (1 + float64(p.flight+p.waiting)/float64(capacity))
		if interactive {
			cost := rtt * (1 + float64(p.flight+p.waiting)/float64(capacity))
			if cost < bestCost {
				bestCost = cost
				chosen = i
			}
			continue
		}
		sum += weight
		c.pathDeficits[addr] += weight
		if c.pathDeficits[addr] > highest {
			highest = c.pathDeficits[addr]
			chosen = i
		}
	}
	if !interactive {
		c.pathDeficits[targets[chosen]] -= sum
	}
	out := append([]string(nil), targets...)
	out[0], out[chosen] = out[chosen], out[0]
	delay := 100 * time.Millisecond
	if h := c.health[out[0]]; h != nil && h.RTTMS > 0 {
		delay = time.Duration(h.RTTMS+max(h.RTTMS*.5, 4*h.RTTVarianceMS)) * time.Millisecond
	}
	if op == opRead {
		delay += 80 * time.Millisecond
	} else if interactive {
		delay = max(20*time.Millisecond, delay/2)
	}
	return out, min(350*time.Millisecond, max(20*time.Millisecond, delay))
}

func (c *Client) dataCapacity(op byte) int {
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	return c.dataCapacityLocked(op, time.Now())
}

// Callers hold adaptiveMu. Diagnostics and flow sizing use the same estimate.
func (c *Client) dataCapacityLocked(op byte, now time.Time) int {
	// Validation and automatic grouping both guarantee unique endpoints.
	timely := op == opWrite && c.wideCellularPool() && now.Sub(c.promptWriteAt) < time.Second
	capacity := 0
	for _, g := range c.groups {
		for _, addr := range g.Resolvers {
			if h := c.health[addr]; h != nil && !h.Healthy {
				continue
			}
			path := c.paths[addr]
			if path == nil {
				// Sampling a window must not create path state before discovery.
				initial := c.initialPath(addr)
				path = &initial
			}
			limit := c.sharedPathLimitLocked(path)
			settings := c.Profile.ResolverSettings[addr]
			if op == opRead {
				if now.Before(path.readRetryAt) || now.Before(path.rx.retryAt) {
					continue
				}
				limit = min(c.readLimitLocked(path), max(1, limit-(path.flight-path.reads)))
				if c.activeUploads.Load() > 0 {
					limit = min(limit, max(1, path.limit/2))
				}
				if settings.RXWorkers > 0 {
					limit = min(limit, settings.RXWorkers)
				}
			} else {
				limit = min(path.limit, max(1, limit-path.reads))
				if timely && now.Sub(path.txChecked) < 10*time.Second {
					// Preserve a probe slot and let fresh ACKs restore the share.
					limit = max(1, int(float64(limit)*cellularWriteWeight(path.txRTT, path.txVariance)))
				}
				if path.preferTCP {
					limit = min(limit, 4)
				}
				if settings.TXWorkers > 0 {
					limit = min(limit, settings.TXWorkers)
				}
			}
			capacity += limit
		}
	}
	if c.Profile.ProtocolVersion == 4 {
		if op == opRead {
			capacity = min(capacity, c.receiveLimitLocked())
		} else {
			capacity = min(capacity, c.transmitLimitLocked())
			if c.wideCellularPool() {
				if window := c.uploadRecovery.activeWindow(now); window > 0 {
					capacity = min(capacity, window)
				}
			}
		}
	}
	return min(cap(c.dataSlots), capacity)
}

// Recompute after shared admission: its chosen primary can be outside the
// originally preferred group, so the old group's RTT is not its hedge timer.
func (c *Client) hedgeDelay(addr string, op byte, bulk bool) time.Duration {
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	delay := 100 * time.Millisecond
	if h := c.health[addr]; h != nil && h.RTTMS > 0 {
		delay = time.Duration(h.RTTMS+max(h.RTTMS*.5, 4*h.RTTVarianceMS)) * time.Millisecond
	}
	if op == opRead {
		delay += 80 * time.Millisecond
	} else if !bulk {
		delay = max(20*time.Millisecond, delay/2)
	}
	// Bulk upload keeps the aggressive hedge. rc5 pushed it out to the stall
	// boundary on the theory that these hedges were wasted wire; field traces
	// disproved it. On a lossy Wi-Fi uplink the hedge is the fast loss recovery
	// that keeps the ordered upload window advancing — without it a dropped chunk
	// waits a full timeout and head-of-line-stalls the whole flow, collapsing
	// in-flight. The few percent of duplicate wire buys far more than it costs.
	// An available low-delay alternative can rescue a late write before
	// the peer reorder window fills. Keep measured deadlines on slow pools.
	if op == opWrite && bulk && c.wideCellularPool() && time.Since(c.promptWriteAt) < time.Second {
		delay = min(cellularHedgeLimit, delay)
	}
	return min(time.Second, max(20*time.Millisecond, delay))
}
