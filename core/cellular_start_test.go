package core

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestRev4BusyPathGetsMissingReference(t *testing.T) {
	backend := rev4TestServer(t)
	var n atomic.Int64
	addr := testDNS(t, dns.HandlerFunc(func(w dns.ResponseWriter, m *dns.Msg) {
		n.Add(1)
		backend.ServeDNS(w, m)
	}))
	c := fieldClient(t, addr)
	c.SetBearer("cellular")
	c.recordStart(addr)
	c.recordEnd(addr, 40*time.Millisecond, 123, opWrite, nil, false)
	c.testLatency(context.Background(), nil, true)
	if n.Load() != 2 || c.healthSnapshot()[0].ProbeFloorMS <= 0 {
		t.Fatal("busy path still missing its first baseline", n.Load())
	}
	c.testLatency(context.Background(), nil, true)
	if n.Load() != 2 {
		t.Fatal("maintenance repeated a successful calibration", n.Load())
	}
	c.TestLatency(context.Background(), nil)
	if n.Load() != 4 {
		t.Fatal("explicit test skipped a recently measured path")
	}
}

func largeCellularClient(t *testing.T) *Client {
	t.Helper()
	var paths []string
	for i := range 38 {
		paths = append(paths, fmt.Sprintf("127.0.0.1:%d", 9500+i))
	}
	c := fieldClient(t, paths...)
	c.SetBearer("cellular")
	return c
}

func TestRev4CellularWritePressure(t *testing.T) {
	c := largeCellularClient(t)
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	c.writeGuard.limit = 682
	p := &pathState{probeFloor: 50, txRTT: 115}
	start := time.Unix(1000, 0)
	send := func(i, ms, used int) {
		now := start.Add(time.Duration(i) * time.Millisecond)
		c.bulkWrites = used
		c.observeTransmitDelayLocked(p, now, now.Add(-time.Duration(ms)*time.Millisecond))
	}
	// A single correlated radio delay episode lasts longer than two sampling windows.
	for i := range 850 {
		send(i, 115, c.transmitLimitLocked()-8)
	}
	if c.writeGuard.cuts != 1 {
		t.Errorf("one transient led to %d cuts, limit %d", c.writeGuard.cuts, c.transmitLimitLocked())
	}
	// Real sustained queuing must still reduce the window.
	for i := 850; i < 3200; i++ {
		send(i, 115, c.transmitLimitLocked()-8)
	}
	if c.writeGuard.cuts < 3 || c.transmitLimitLocked() > 375 {
		t.Errorf("sustained pressure ignored, limit %d", c.transmitLimitLocked())
	}
	for i := 3200; i < 8000; i++ {
		send(i, 55, c.transmitLimitLocked()-8)
	}
	if c.transmitLimitLocked() < 682 {
		t.Errorf("recovery stuck at %d", c.transmitLimitLocked())
	}
}

func TestRev4CellularDrainingWindow(t *testing.T) {
	c := largeCellularClient(t)
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	c.writeGuard.limit = 428
	p := &pathState{probeFloor: 50, txRTT: 115}
	start := time.Unix(1000, 0)
	for i := range 251 {
		now := start.Add(time.Duration(i) * time.Millisecond)
		c.bulkWrites = 180 - i/2
		c.observeTransmitDelayLocked(p, now, now.Add(-115*time.Millisecond))
	}
	if c.transmitLimitLocked() != 428 {
		t.Fatal("draining requests set the budget for the next upload", c.transmitLimitLocked())
	}
}

func TestRev4CellularPressureAfterRecovery(t *testing.T) {
	now := time.Unix(1000, 0)
	g := transmitGuard{limit: 400, lastAdjustment: now, lastCut: now.Add(-time.Second)}
	for ms := 100; ms <= 350; ms++ {
		at := now.Add(time.Duration(ms) * time.Millisecond)
		g.observeFlight(at, at.Add(-90*time.Millisecond), 50, 30, 390, 1024, true)
	}
	if g.cuts != 1 || g.snapshot(g.limit, 0).LastCutUsed != 390 {
		t.Fatal("recent recovery prevented a cut under renewed pressure", g)
	}
}

func TestRev4CellularLoadedCalibration(t *testing.T) {
	c := largeCellularClient(t)
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	c.bulkWrites = 420
	p := &pathState{probeFloor: 220, minRTT: 45}
	start := time.Unix(1000, 0)
	for i := range 251 {
		now := start.Add(time.Duration(i) * time.Millisecond)
		c.observeTransmitDelayLocked(p, now, now.Add(-200*time.Millisecond))
	}
	if c.writeGuard.cuts != 1 {
		t.Fatal("calibration during a stall masked sustained congestion")
	}
}
