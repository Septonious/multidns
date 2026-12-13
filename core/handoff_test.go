package core

import (
	"encoding/json"
	"testing"
	"time"
)

// Model the gap between bulk tests, with two short bursts of foreground
// traffic. The chosen peaks reproduce the old 682 -> 44 -> 24 adjustment.
// This is a deterministic controller fixture, not a packet capture.
func foregroundHandoff(c *Client, start time.Time) [2]int {
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	c.writeGuard.limit = 682
	before := c.leasedWrites
	defer func() { c.leasedWrites = before }()
	p := &pathState{probeFloor: 50, txRTT: 115}
	var limits [2]int
	for i, peak := range []int{55, 30} {
		c.leasedWrites = peak
		for j := range 30 {
			now := start.Add(time.Duration(i)*2*time.Second + time.Duration(j)*10*time.Millisecond)
			c.observeTransmitDelayLocked(p, now, now.Add(-115*time.Millisecond))
		}
		limits[i] = c.transmitLimitLocked()
	}
	return limits
}

func TestRev4ForegroundHandoff(t *testing.T) {
	c := fieldClient(t, "127.0.0.1")
	c.dataSlots = make(chan struct{}, 2048)
	if got := foregroundHandoff(c, time.Unix(1000, 0)); got != [2]int{682, 682} {
		t.Fatalf("foreground bursts changed upload limit from 682 to %v", got)
	}
}

func TestRev4TransmitGuardEvidenceAndReset(t *testing.T) {
	c := fieldClient(t, "127.0.0.1")
	addr := c.groups[0].Resolvers[0]
	c.adaptiveMu.Lock()
	p := c.reservePathLocked(addr, opRead, true)
	c.reservePathLocked(addr, opWrite, false)
	for range 12 {
		c.reservePathLocked(addr, opWrite, true)
	}
	p.probeFloor = 50
	p.txRTT = 160
	c.adaptiveMu.Unlock()
	ack := func(meta exchangeFeedback, size int, canceled bool) {
		c.recordStart(addr)
		c.recordEnd(addr, 55*time.Millisecond, size, opWrite, nil, canceled, meta)
	}
	primary := exchangeFeedback{bulkPrimary: true}
	ack(exchangeFeedback{}, 123, false)
	ack(primary, 0, false)
	ack(primary, 123, true)
	ack(exchangeFeedback{bulkPrimary: true, generation: 1}, 123, false)
	if c.writeGuard.samples != 0 {
		t.Fatal("foreground, WAIT, canceled or stale ACK counted")
	}
	ack(primary, 123, false)
	if c.writeGuard.samples != 1 || c.writeGuard.lastExcess != 5 || c.writeGuard.peakUsed != 12 {
		t.Fatalf("expected one fresh primary, excluding reads and foreground writes: %+v", c.writeGuard)
	}
	c.adaptiveMu.Lock()
	for range 12 {
		c.releasePathLocked(p, opWrite, true)
	}
	if c.bulkWrites != 0 || c.writeGuard.samples != 0 || c.leasedWrites != 1 || c.leasedReads != 1 {
		t.Error("bulk drain contaminated next window")
	}
	c.releasePathLocked(p, opRead, true)
	c.releasePathLocked(p, opWrite, false)
	c.writeGuard.limit = 120
	c.adaptiveMu.Unlock()
	c.ResetSockets()
	if c.writeGuard != (transmitGuard{}) {
		t.Fatal("old network state retained")
	}
}

func TestRev4TransmitGuardWindows(t *testing.T) {
	g := transmitGuard{limit: 682}
	start := time.Unix(1000, 0)
	observe := func(ms, used int, excess float64) bool {
		now := start.Add(time.Duration(ms) * time.Millisecond)
		return g.observe(now, now.Add(-time.Duration(40+excess)*time.Millisecond), excess, 30, used, 2048)
	}
	// Neither disconnected bursts nor a thin tail constitutes sustained load.
	for _, offset := range []int{0, 500, 1000} {
		for i := range 80 {
			observe(offset+i, 55, 80)
		}
	}
	for i := range 26 {
		observe(2000+10*i, 500, 80)
	}
	if g.limit != 682 || g.cuts != 0 {
		t.Fatal("sparse evidence caused a cut", g)
	}
	for i := range 251 {
		observe(3000+i, 70, 80)
	}
	if g.limit != 341 || g.cuts != 1 || g.lastCutPeak != 70 || g.lastCutTo != 341 || g.lastCutFrom != 682 {
		t.Fatal("expected a bounded reduction under sustained congestion", g)
	}
	for i := range 100 {
		observe(3251+i, 300, 80)
	}
	if g.samples != 0 {
		t.Fatal("stale ACKs changed the next measurement")
	}
	for i := range 251 {
		observe(5000+i, 50, 5)
	}
	if g.limit != 341 {
		t.Fatal("idle headroom refilled budget", g)
	}
	for i := range 251 {
		observe(6000+i, 320, 5)
	}
	if g.limit != 397 || g.recoveries != 1 {
		t.Fatal("timely saturated writes did not recover", g)
	}
}

func TestRev4TransmitGuardSharedQueue(t *testing.T) {
	// A correlated bottleneck appears on all paths together, then clears.
	// Keep demand saturated and require both backoff and renewed use of room.
	g := transmitGuard{limit: 800}
	start := time.Unix(1000, 0)
	var low int
	for ms := range 14000 {
		now := start.Add(time.Duration(ms) * time.Millisecond)
		flight := g.limit
		excess := 0
		if ms < 5000 {
			excess = max(0, (flight-240)/2)
		}
		g.observe(now, now.Add(-time.Duration(50+excess)*time.Millisecond), float64(excess), 30, flight, 800)
		if g.limit < 24 || g.limit > 800 {
			t.Fatal("invalid limit", g)
		}
		if ms == 4999 {
			low = g.limit
		}
	}
	t.Logf("shared bottleneck limit %d, after recovery %d, cuts %d, recoveries %d", low, g.limit, g.cuts, g.recoveries)
	if low < 200 || low > 300 || g.cuts == 0 || g.recoveries == 0 || g.limit != 800 {
		t.Fatal("failed to track shared pressure", g)
	}
}

func TestRev4TransmitGuardReport(t *testing.T) {
	c := fieldClient(t, "127.0.0.1")
	c.adaptiveMu.Lock()
	c.writeGuard = transmitGuard{limit: 96, cuts: 1, recoveries: 0, lastExcess: 41, lastCutFrom: 120, lastCutTo: 96, lastCutPeak: 120}
	c.bulkWrites = 75
	c.adaptiveMu.Unlock()
	var stats struct {
		TX map[string]float64 `json:"transmit_guard"`
		RX map[string]float64 `json:"receive_guard"`
	}
	if err := json.Unmarshal([]byte(c.StatsJSON()), &stats); err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{"limit": 96, "cuts": 1, "recoveries": 0, "last_excess_ms": 41, "bulk_in_flight": 75, "last_cut_from": 120, "last_cut_to": 96, "last_cut_bulk_peak": 120}
	for key, value := range want {
		if got, ok := stats.TX[key]; !ok || got != value {
			t.Errorf("missing or incorrect %s in %v", key, stats.TX)
		}
	}
	if _, ok := stats.RX["bulk_in_flight"]; ok {
		t.Error("write counters in read guard")
	}
}

func TestRev4TransmitGuardRecoveryFromFloor(t *testing.T) {
	g := transmitGuard{limit: 24}
	start := time.Unix(1000, 0)
	for ms := range 12000 {
		now := start.Add(time.Duration(ms) * time.Millisecond)
		g.observe(now, now.Add(-50*time.Millisecond), 5, 30, g.limit-4, 600)
		if g.limit > 600 {
			t.Fatal("exceeded hard limit")
		}
	}
	if g.limit < 450 || g.cuts != 0 {
		t.Fatal("recovery stuck after pressure cleared", g)
	}
}
