package core

import (
	"context"
	"crypto/rand"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"
)

type ResolverHealth struct {
	TXDelayTargetMS     float64 `json:"tx_delay_target_ms,omitempty"`
	TXRTTMS             float64 `json:"tx_rtt_ms,omitempty"`
	TXVarianceMS        float64 `json:"tx_rtt_variance_ms,omitempty"`
	TXMinMS             float64 `json:"tx_min_rtt_ms,omitempty"`
	TXLatePrimaries     uint64  `json:"tx_late_primaries,omitempty"`
	RXLatePrimaries     uint64  `json:"rx_late_primaries,omitempty"`
	RXRTTMS             float64 `json:"rx_rtt_ms,omitempty"`
	RXMinRTTMS          float64 `json:"rx_min_rtt_ms,omitempty"`
	ProbeFloorMS        float64 `json:"probe_floor_ms,omitempty"`
	Transport           string  `json:"transport"`
	UDPTimeouts         uint64  `json:"udp_timeouts"`
	UDPSocketErrors     uint64  `json:"udp_socket_errors"`
	TransportSwitches   uint64  `json:"transport_switches"`
	RXCapacity          int     `json:"rx_capacity"`
	TXCapacity          int     `json:"tx_capacity"`
	RXCapacityLossCuts  int     `json:"rx_capacity_loss_cuts"`
	RXCapacityDelayCuts int     `json:"rx_capacity_delay_cuts"`
	AssignedStreams     int     `json:"assigned_streams"`
	TXQueries           uint64  `json:"tx_queries"`
	RXQueries           uint64  `json:"rx_queries"`
	TXTimeouts          uint64  `json:"tx_timeouts"`
	RXTimeouts          uint64  `json:"rx_timeouts"`
	HealthDowns         uint64  `json:"health_downs"`
	SlotWaitMS          float64 `json:"slot_wait_ms"`
	MaxSlotWaitMS       float64 `json:"max_slot_wait_ms"`

	PacingWaitMS        float64 `json:"pacing_wait_ms"`
	PacedQueries        uint64  `json:"paced_queries"`
	RecentLossPercent   float64 `json:"recent_loss_percent"`
	CapacityBudgetCuts  int     `json:"capacity_budget_cuts"`
	TCPFallbackFailures uint64  `json:"tcp_fallback_failures"`
	ReadCooldownMS      int64   `json:"read_cooldown_ms"`

	CapacityLossCuts   int `json:"capacity_loss_cuts"`
	CapacityDelayCuts  int `json:"capacity_delay_cuts"`
	CapacityRecoveries int `json:"capacity_recoveries"`

	Queries         uint64  `json:"queries"`
	Replies         uint64  `json:"replies"`
	Retransmissions uint64  `json:"retransmissions"`
	Hedges          uint64  `json:"hedges"`
	Reconnections   uint64  `json:"reconnections"`
	Connections     uint64  `json:"connections"`
	Recoveries      uint64  `json:"recoveries"`
	TCPFallbacks    uint64  `json:"tcp_fallbacks"`
	Uploaded        uint64  `json:"uploaded"`
	Downloaded      uint64  `json:"downloaded"`
	QueueMS         float64 `json:"queue_ms"`
	MaxQueueMS      float64 `json:"max_queue_ms"`
	MinRTTMS        float64 `json:"min_rtt_ms"`
	MTU             int     `json:"mtu"`
	TXWorkers       int     `json:"tx_workers"`
	RXWorkers       int     `json:"rx_workers"`

	Timeouts       uint64    `json:"timeouts"`
	DNSErrors      uint64    `json:"dns_errors"`
	InvalidReplies uint64    `json:"invalid_replies"`
	SocketErrors   uint64    `json:"socket_errors"`
	LastError      string    `json:"last_error,omitempty"`
	Capacity       int       `json:"capacity"`
	WireInFlight   int       `json:"wire_in_flight"`
	Queued         int       `json:"queued"`
	RTTVarianceMS  float64   `json:"rtt_variance_ms"`
	Endpoint       string    `json:"endpoint"`
	RTTMS          float64   `json:"rtt_ms"`
	Goodput        float64   `json:"goodput_bytes_per_second"`
	UploadRate     float64   `json:"upload_bytes_per_second"`
	DownloadRate   float64   `json:"download_bytes_per_second"`
	Failures       int       `json:"failures"`
	Healthy        bool      `json:"healthy"`
	InFlight       int       `json:"in_flight"`
	Checked        time.Time `json:"checked"`
}

func (c *Client) groupsSnapshot() []Group {
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	return append([]Group(nil), c.groups...)
}

func (c *Client) raceTargets(g Group, bulk bool) []string {
	if !c.Profile.Adaptive {
		return g.Resolvers
	}
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	best := math.MaxFloat64
	for _, addr := range g.Resolvers {
		if h := c.health[addr]; h != nil && h.Healthy && h.RTTMS > 0 {
			best = math.Min(best, h.RTTMS)
		}
	}
	out := []string{}
	for _, addr := range g.Resolvers {
		h := c.health[addr]
		if h != nil && !h.Healthy {
			continue
		}
		if !bulk && h != nil && h.RTTMS > math.Max(200, best*4) {
			continue
		}
		out = append(out, addr)
	}
	// If every path is currently down, keep recovery possible while health probes run.
	if len(out) == 0 {
		return g.Resolvers
	}
	return out
}
func (c *Client) healthSnapshot() []ResolverHealth {
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	out := []ResolverHealth{}
	for _, h := range c.health {
		copy := *h
		settings := c.resolverSettings(h.Endpoint)
		copy.MTU = settings.MTU
		if copy.MTU == 0 {
			copy.MTU = 1232
		}
		copy.TXWorkers = settings.TXWorkers
		copy.RXWorkers = settings.RXWorkers
		if p := c.paths[h.Endpoint]; p != nil {
			copy.Transport = "udp"
			if p.preferTCP {
				copy.Transport = "tcp"
			}
			copy.RXCapacity = c.readLimitLocked(p)
			copy.RXRTTMS, copy.RXMinRTTMS, copy.ProbeFloorMS = p.rx.rtt, p.rx.minimum, p.probeFloor
			copy.TXCapacity = p.limit
			copy.TXDelayTargetMS = c.writeDelayTargetMS(p)
			copy.TXRTTMS, copy.TXVarianceMS, copy.TXMinMS = p.txRTT, p.txVariance, p.minRTT
			if p.preferTCP {
				copy.TXCapacity = min(copy.TXCapacity, 4)
			}
			if settings.TXWorkers > 0 {
				copy.TXCapacity = min(copy.TXCapacity, settings.TXWorkers)
			}
			copy.RXCapacityLossCuts = p.rx.lossCuts
			copy.RXCapacityDelayCuts = p.rx.delayCuts
			copy.AssignedStreams = len(p.streams)
			copy.CapacityBudgetCuts = p.budgetCuts
			if p.outcomeCount > 0 {
				copy.RecentLossPercent = 100 * float64(p.outcomeLosses) / float64(p.outcomeCount)
			}
			copy.ReadCooldownMS = max(int64(0), time.Until(p.readRetryAt).Milliseconds())
			copy.Capacity = p.limit
			copy.CapacityLossCuts = p.lossCuts
			copy.CapacityDelayCuts = p.delayCuts
			copy.CapacityRecoveries = p.recoveries
			copy.WireInFlight = p.flight
			copy.Queued = p.waiting
		}
		out = append(out, copy)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Endpoint < out[j].Endpoint })
	return out
}

// A lost packet should not hold an ordered window for the full 1.5 s default
// on a healthy 40 ms path. Keep a jitter/long-poll allowance and the configured
// timeout as a ceiling; unknown or failing paths retain that full timeout.
func (c *Client) exchangeTimeout(addr string, op byte) time.Duration {
	ceiling := time.Duration(c.Profile.TimeoutMS) * time.Millisecond
	if op == opProbe {
		return min(ceiling, 700*time.Millisecond)
	}
	c.adaptiveMu.Lock()
	h := c.health[addr]
	rtt, variance := 0.0, 0.0
	if h != nil && h.Healthy {
		rtt = h.RTTMS
		variance = h.RTTVarianceMS
		if op == opWrite {
			if path := c.paths[addr]; path != nil && path.txRTT > 0 && path.txChecked.After(path.lastFailure) && time.Since(path.txChecked) < 10*time.Second {
				rtt = path.txRTT
				variance = path.txVariance
			}
		}
	}
	c.adaptiveMu.Unlock()
	if !c.Profile.Adaptive || rtt <= 0 {
		return ceiling
	}
	if op == opWrite {
		return min(ceiling, max(160*time.Millisecond, time.Duration(2*rtt+max(25, 4*variance))*time.Millisecond))
	}
	if op == opRead {
		return min(ceiling, max(350*time.Millisecond, time.Duration(2*rtt+max(50, 4*variance)+80)*time.Millisecond))
	}
	allowance := 100 * time.Millisecond
	estimate := max(300*time.Millisecond, time.Duration(max(4*rtt, rtt+4*variance))*time.Millisecond+allowance)
	return min(ceiling, estimate)
}

func (c *Client) recordStart(addr string) {
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	h := c.health[addr]
	if h == nil {
		h = &ResolverHealth{Endpoint: addr, Healthy: true}
		c.health[addr] = h
	}
	h.InFlight++
	h.Queries++
}

type exchangeFeedback struct {
	generation  uint64
	bulkPrimary bool
}

func (c *Client) recordEnd(addr string, elapsed time.Duration, size int, op byte, err error, canceled bool, feedback ...exchangeFeedback) {
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	h := c.health[addr]
	if h == nil {
		return
	}
	h.InFlight = max(0, h.InFlight-1)
	if canceled || c.Profile.ProtocolVersion == 4 && len(feedback) > 0 && feedback[0].generation != c.networkChanges.Load() {
		return
	}
	h.Checked = time.Now()
	if c.Profile.ProtocolVersion == 4 && (op == opWrite || op == opRead) {
		c.pathLocked(addr).risk(op).observe(h.Checked, err != nil)
	}
	c.updateCapacityLocked(addr, size, op, err, elapsed)
	if op == opWrite && len(feedback) > 0 && feedback[0].bulkPrimary && c.Profile.ProtocolVersion == 4 && c.Profile.Adaptive {
		path, sent := c.pathLocked(addr), h.Checked.Add(-elapsed)
		ack := err == nil && size > 0
		if ack {
			c.observeTransmitDelayLocked(path, h.Checked, sent)
		}
		if c.wideCellularPool() && (ack || err != nil && failureKind(err) == "timeout") {
			c.writeOffer.observe(h.Checked, sent, path, !ack, c.bulkWrites, c.cellularWriteFlight())
		}
	}
	if err != nil {
		h.Failures++
		h.LastError = failureSummary(err)
		switch failureKind(err) {
		case "timeout":
			h.Timeouts++
			if op == opWrite {
				h.TXTimeouts++
			} else if op == opRead {
				h.RXTimeouts++
			}
		case "dns":
			h.DNSErrors++
		case "invalid":
			h.InvalidReplies++
		default:
			h.SocketErrors++
		}
		// Reachability is not a per-packet loss flag. Other authenticated ACKs
		// prove that a resolver is still alive even while one datagram expires.
		// Three failed exchanges with no recent progress open the circuit;
		// their ARQ retries are already free to use every other live path.
		path := c.pathLocked(addr)
		path.lastIssue = time.Now()
		if path.failureSince.IsZero() {
			path.failureSince = time.Now()
		}
		// Briefly route new work elsewhere without displaying a disconnect.
		// This also stops an overloaded recursor accumulating a fresh burst.
		isolated := op == opWrite && h.Failures == 1 && path.lossBurst == 1 &&
			failureKind(err) == "timeout" && c.stableCellularUpload(path) &&
			time.Since(path.txChecked) < time.Duration(path.txRTT*float64(time.Millisecond))
		if op != opRead && !isolated {
			path.retryAt = time.Now().Add(time.Duration(min(100, max(25, h.RTTMS/2)) * float64(time.Millisecond)))
		}
		quiet := max(150*time.Millisecond, time.Duration(3*h.RTTMS*float64(time.Millisecond)))
		if h.Failures >= 3 && time.Since(path.lastSuccess) >= quiet && time.Since(path.failureSince) >= min(quiet, 150*time.Millisecond) {
			if h.Healthy {
				h.HealthDowns++
			}
			h.Healthy = false
			path.retryAt = time.Now().Add(300 * time.Millisecond)
		}
		c.wakeAdmissionsLocked()
		return
	}
	if !h.Healthy {
		h.Recoveries++
	}
	h.Healthy = true
	c.pathLocked(addr).lastSuccess = time.Now()
	c.pathLocked(addr).failureSince = time.Time{}
	c.pathLocked(addr).probeFailures = 0
	h.Replies++
	if op == opWrite {
		h.Uploaded += uint64(size)
	}
	if op == opRead {
		h.Downloaded += uint64(size)
	}
	h.Failures = 0
	// Physical lease release wakes the next waiter; do not broadcast twice.
	// A successful idle long-poll includes server wait time, not network RTT.
	if op != opRead || size > 0 {
		rtt := float64(elapsed.Microseconds()) / 1000
		if h.MinRTTMS == 0 || rtt < h.MinRTTMS {
			h.MinRTTMS = rtt
		}
		if h.RTTMS == 0 {
			h.RTTMS = rtt
			h.RTTVarianceMS = rtt / 2
		} else {
			h.RTTVarianceMS = .75*h.RTTVarianceMS + .25*math.Abs(rtt-h.RTTMS)
			h.RTTMS = .875*h.RTTMS + .125*rtt
		}
	}
	if size > 0 && elapsed > 0 {
		rate := float64(size) / elapsed.Seconds()
		value := &h.UploadRate
		if op == opRead {
			value = &h.DownloadRate
		}
		if *value == 0 {
			*value = rate
		} else {
			*value = .8*(*value) + .2*rate
		}
		h.Goodput = math.Max(h.UploadRate, h.DownloadRate)
	}
}
func (c *Client) chooseGroup(base int, bulk bool, operation ...byte) int {
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	n := len(c.groups)
	if n <= 1 {
		return 0
	}
	if !c.Profile.Adaptive {
		return base % n
	}
	weights := make([]float64, n)
	best := -1
	bestCost := math.MaxFloat64
	sum := 0.0
	for i, g := range c.groups {
		cost := math.MaxFloat64
		rate := 0.0
		for _, addr := range g.Resolvers {
			h := c.health[addr]
			if h != nil && !h.Healthy {
				continue
			}
			rtt := 100.0
			pending := 0
			throughput := 0.0
			if h != nil {
				if h.RTTMS > 0 {
					rtt = h.RTTMS
				}
				pending = h.InFlight
				throughput = h.Goodput
				if len(operation) > 0 && operation[0] == opRead {
					throughput = h.DownloadRate
				} else if len(operation) > 0 && operation[0] == opWrite {
					throughput = h.UploadRate
				}
			}
			capacity := c.Profile.Window
			if path := c.paths[addr]; path != nil {
				capacity = path.limit
				pending = max(pending, path.flight) + path.waiting
			}
			candidate := rtt * (1 + float64(pending)/float64(capacity))
			cost = math.Min(cost, candidate)
			if throughput == 0 {
				capacity := float64(chunkSize)
				if len(operation) > 0 && operation[0] == opWrite {
					capacity = float64(c.uploadSize)
				}
				throughput = capacity * 1000 / math.Max(rtt, 1)
			}
			rate += throughput * float64(capacity) / (1 + float64(pending)/float64(capacity))
		}
		if cost < bestCost {
			bestCost = cost
			best = i
		}
		weights[i] = rate
		sum += rate
	}
	if best < 0 {
		return base % n
	}
	if !bulk {
		return best
	}
	if len(c.deficits) != n {
		c.deficits = make([]float64, n)
	}
	chosen := best
	highest := -math.MaxFloat64
	for i, w := range weights {
		c.deficits[i] += w
		if w > 0 && c.deficits[i] > highest {
			highest = c.deficits[i]
			chosen = i
		}
	}
	c.deficits[chosen] -= sum
	return chosen
}
func (c *Client) measure(ctx context.Context, addr string) ResolverHealth {
	if c.Profile.ProtocolVersion == 4 {
		return c.measureRev4(ctx, addr)
	}
	h := ResolverHealth{Endpoint: addr, Checked: time.Now()}
	var total time.Duration
	success := 0
	for attempt := 0; attempt < 2; attempt++ {
		data := make([]byte, 12)
		_, _ = rand.Read(data)
		f := frame{Op: opProbe, Session: c.session, Nonce: freshNonce(), Data: data}
		m, e := query(f, c.Profile)
		if e != nil {
			h.Failures = 3
			return h
		}
		probeCtx, cancel := context.WithTimeout(ctx, time.Duration(2*min(c.Profile.TimeoutMS, 700))*time.Millisecond)
		// Reuse the protected resolver socket. The tracked transport interrupts
		// a canceled probe immediately, unlike a fresh DNS Client read deadline.
		attempt := c.exchangePathDNS(probeCtx, m, addr, opProbe)
		reply, e := attempt.message, attempt.err
		cancel()
		if e == nil {
			r, err := parseResponse(reply, c.Profile.Key)
			if err != nil || reply.Rcode != 0 || r.Op != f.Op || r.Stream != f.Stream || r.Seq != f.Seq || r.Nonce != f.Nonce || r.Session != f.Session || len(r.Data) != len(data)+1 || r.Data[0] != statusOK || string(r.Data[1:]) != string(data) {
				e = fmt.Errorf("invalid tunnel probe")
			}
		}
		if e == nil {
			c.recordTransportSuccess(addr, attempt)
			total += attempt.elapsed
			success++
		}
		// A failed UDP+TCP pair already checked both transports. Repeating it
		// would let a large dead pool consume the entire startup/recovery sweep
		// before later healthy candidates get a turn.
		if e != nil && attempt.udpUnavailable {
			break
		}
		if ctx.Err() != nil {
			break
		}
	}
	h.Healthy = success > 0
	if success > 0 {
		h.RTTMS = float64(total.Microseconds()) / 1000 / float64(success)
	} else {
		h.Failures = 3
	}
	return h
}

// TestLatency concurrently checks the whole pool and streams completed results.
func (c *Client) TestLatency(ctx context.Context, emit func(ResolverHealth)) {
	c.testLatency(ctx, emit, false)
}
func (c *Client) testLatency(ctx context.Context, emit func(ResolverHealth), skipActive bool) {
	pool := c.Profile.ResolverPool()
	jobs := make(chan string)
	var wg sync.WaitGroup
	for range min(16, len(pool)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for addr := range jobs {
				generation := c.networkChanges.Load()
				h := c.measure(ctx, addr)
				if ctx.Err() != nil {
					continue
				}
				c.adaptiveMu.Lock()
				if c.Profile.ProtocolVersion == 4 && generation != c.networkChanges.Load() {
					c.adaptiveMu.Unlock()
					continue
				}
				if h.Healthy {
					path := c.pathLocked(addr)
					path.lastSuccess, path.failureSince = time.Now(), time.Time{}
					path.probeFailures = 0
					if c.Profile.ProtocolVersion == 4 && h.RTTMS > 0 && (path.probeFloor == 0 || h.RTTMS < path.probeFloor || c.leasedReads <= 2 && c.leasedData <= 2) {
						path.probeFloor = h.RTTMS
					}
				}
				old := c.health[addr]
				if old != nil {
					path := c.pathLocked(addr)
					if skipActive && !h.Healthy {
						path.probeFailures++
						// One post-load pair of lost canaries is not an outage.
						if path.probeFailures < 2 {
							h.Healthy = old.Healthy
						}
					} else if h.Healthy {
						path.probeFailures = 0
					}
					// A tiny health probe must not erase accumulated loss diagnostics
					// or replace the loaded-path RTT estimator.
					if !old.Healthy && h.Healthy {
						old.Failures = 0
						old.Recoveries++
					}
					// Do not let two tiny lost probes erase concurrent payload
					// progress (or a reply newer than this probe run).
					if !h.Healthy && time.Since(c.pathLocked(addr).lastSuccess) < time.Second {
						h.Healthy = old.Healthy
					}
					if old.Healthy && !h.Healthy {
						old.HealthDowns++
					}
					old.Healthy = h.Healthy
					if h.Healthy {
						old.Failures = 0
					}
					if old.RTTMS == 0 {
						old.RTTMS = h.RTTMS
						old.RTTVarianceMS = h.RTTMS / 2
					}
					old.Checked = h.Checked
					h = *old
				}
				// Publish a separate copy. A concurrent RPC can update the
				// live entry while the callback is consuming its result.
				live := h
				c.health[addr] = &live
				c.wakeAdmissionsLocked()
				c.adaptiveMu.Unlock()
				if emit != nil {
					emit(h)
				}
			}
		}()
	}
loop:
	for _, addr := range pool {
		if skipActive {
			c.adaptiveMu.Lock()
			h, p := c.health[addr], c.paths[addr]
			now := time.Now()
			recent := h != nil && h.Healthy && p != nil && now.Sub(p.lastSuccess) < 3*time.Second && !(p.preferTCP && !now.Before(p.udpProbeAt))
			// A busy path may have carried data before the first maintenance
			// pass. Acquire its missing reference once. Rate-limit retries
			// independently of ordinary inactive-path and TCP health checks.
			if recent && c.Profile.ProtocolVersion == 4 && c.onCellular() && p.probeFloor == 0 && !now.Before(p.baselineRetry) {
				p.baselineRetry = now.Add(10 * time.Second)
				recent = false
			}
			c.adaptiveMu.Unlock()
			if recent {
				continue
			}
		}
		select {
		case jobs <- addr:
		case <-ctx.Done():
			break loop
		}
	}
	close(jobs)
	wg.Wait()
}
func FormGroups(pool []ResolverHealth, size, count int) ([]Group, []string) {
	if size < 1 || count < 1 {
		return nil, nil
	}
	healthy := []ResolverHealth{}
	for _, h := range pool {
		if h.Healthy {
			healthy = append(healthy, h)
		}
	}
	sort.SliceStable(healthy, func(i, j int) bool {
		if healthy[i].RTTMS == healthy[j].RTTMS {
			return healthy[i].Endpoint < healthy[j].Endpoint
		}
		return healthy[i].RTTMS < healthy[j].RTTMS
	})
	n := min(len(healthy), size*count)
	if n == 0 {
		return nil, nil
	}
	count = min(count, (n+size-1)/size)
	groups := make([]Group, count)
	for i := range groups {
		groups[i].Name = fmt.Sprintf("Auto %d", i+1)
	}
	for i := 0; i < n; i++ {
		groups[i%count].Resolvers = append(groups[i%count].Resolvers, healthy[i].Endpoint)
	}
	spares := []string{}
	for _, h := range healthy[n:] {
		spares = append(spares, h.Endpoint)
	}
	return groups, spares
}

// startDiscovery publishes the first verified path without waiting for a
// slow tail. One consumer serializes regrouping and coalesces simultaneous
// completions. Maintenance takes over only when the initial workers exit.
func (c *Client) startDiscovery() error {
	updates := make(chan struct{}, 1)
	ready := make(chan bool, 1)
	go func() {
		defer close(updates)
		ctx, cancel := context.WithTimeout(c.ctx, 15*time.Second)
		defer cancel()
		c.TestLatency(ctx, func(h ResolverHealth) {
			if h.Healthy {
				select {
				case updates <- struct{}{}:
				default:
				}
			}
		})
		c.sweepUS.Store(time.Since(c.started).Microseconds())
	}()
	go func() {
		started := false
		for range updates {
			if c.ctx.Err() != nil {
				return
			}
			ok := c.regroup()
			if !started && ok {
				c.firstPathUS.Store(time.Since(c.started).Microseconds())
				ready <- true
				started = true
			}
		}
		if !started {
			ready <- false
			return
		}
		c.maintain()
	}()
	select {
	case ok := <-ready:
		if err := c.ctx.Err(); err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("no healthy resolvers passed startup checks")
		}
		return nil
	case <-c.ctx.Done():
		return c.ctx.Err()
	}
}

func (c *Client) regroup() bool {
	pool := c.healthSnapshot()
	if c.Profile.ProtocolVersion == 4 {
		// Opening a socket creates an optimistic health row. Never select
		// that row while the authenticated check is still outstanding.
		for i := range pool {
			if pool[i].Checked.IsZero() {
				pool[i].Healthy = false
			}
		}
	}
	groups, spares := FormGroups(pool, c.Profile.GroupSize, c.Profile.GroupCount)
	if len(groups) == 0 {
		return false
	}
	c.adaptiveMu.Lock()
	c.groups = groups
	c.spares = spares
	c.deficits = nil
	c.wakeAdmissionsLocked()
	c.adaptiveMu.Unlock()
	return true
}
func (c *Client) maintain() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(c.ctx, 12*time.Second)
			c.testLatency(ctx, nil, true)
			cancel()
			if c.Profile.Automatic {
				c.regroup()
			}
		}
	}
}

// The timer starts at admission. This is a local service deadline, including
// pacing time, and can elapse even if the primary ultimately succeeds.
func (c *Client) recordLatePrimary(ctx context.Context, addr string, op byte, generation uint64) {
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	if ctx.Err() != nil || generation != c.networkChanges.Load() {
		return
	}
	p := c.pathLocked(addr)
	p.risk(op).observe(time.Now(), true)
	if h := c.health[addr]; h != nil && c.diagnostics.Load() {
		if op == opRead {
			h.RXLatePrimaries++
		} else {
			h.TXLatePrimaries++
		}
	}
}
