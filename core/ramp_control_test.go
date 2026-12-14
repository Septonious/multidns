package core

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestRev4HandoverRetainsLeasesOnly(t *testing.T) {
	c := largeCellularClient(t)
	addr := c.groups[0].Resolvers[0]
	c.adaptiveMu.Lock()
	p := c.reservePathLocked(addr, opWrite, true)
	c.reservePathLocked(addr, opRead, true)
	p.limit, p.successes, p.rx.limit, p.rx.successes = 55, 48, 30, 29
	p.txRTT, p.rx.rtt, p.udpFailures, p.preferTCP = 65, 85, 5, true
	p.lossCuts, p.rx.lossCuts, p.rx.delayCuts = 10, 9, 7
	p.lastCut, p.retryAt, p.readRetryAt = time.Now(), time.Now(), time.Now()
	c.adaptiveMu.Unlock()
	c.recordStart(addr)
	c.ResetSockets()
	c.recordEnd(addr, 30*time.Millisecond, 123, opWrite, nil, false, exchangeFeedback{bulkPrimary: true})
	c.recordTCPFallback(addr, context.DeadlineExceeded, false, 0)
	if p.limit != 8 || p.rx.limit != 8 || p.successes+p.rx.successes != 0 || p.txRTT+p.rx.rtt != 0 || !p.lastCut.IsZero() || !p.retryAt.IsZero() || !p.readRetryAt.IsZero() || p.udpFailures != 0 || p.preferTCP {
		t.Fatal("prior network state survived handover")
	}
	if p.lossCuts != 10 || p.rx.lossCuts != 9 || p.rx.delayCuts != 7 || p.flight != 2 || p.reads != 1 || c.bulkWrites != 1 {
		t.Fatal("handover discarded counters or leases")
	}
	c.adaptiveMu.Lock()
	c.releasePathLocked(p, opWrite, true)
	c.releasePathLocked(p, opRead, true)
	c.adaptiveMu.Unlock()
	if p.flight != 0 || c.leasedData != 0 || c.bulkWrites != 0 {
		t.Fatal("old work did not drain")
	}
}

func TestRev4EarlyUploadWindow(t *testing.T) {
	c := largeCellularClient(t)
	s := &Conn{client: c, writeLimit: 64}
	if s.queuedUpload(8192) {
		t.Fatal("old peer got expanded startup")
	}
	s.writeLimit = largeUploadWindow
	if s.queuedUpload(4095) || !s.queuedUpload(4096) || s.window(opWrite) != 8 {
		t.Fatal("unexpected startup classification")
	}
	s.traffic.Store(1 << 20)
	s.readBytes.Store(1 << 20)
	if n := s.transferWindow(opWrite, true); n != 48 {
		t.Fatalf("download inflated upload startup: %d", n)
	}
	s.traffic.Add(1024)
	if n := s.transferWindow(opWrite, true); n != 56 {
		t.Fatalf("first KiB: %d", n)
	}
	c.activeUploads.Store(4)
	c.writeGuard.limit = 120
	if c.dataCapacity(opWrite) != 120 || s.transferWindow(opWrite, true) != 32 {
		t.Fatal("delay guard or flow share ignored")
	}
	var snap struct {
		Bearer string
		Guard  transmitGuardStats `json:"transmit_guard"`
	}
	if err := json.Unmarshal([]byte(c.StatsJSON()), &snap); err != nil || snap.Bearer != "cellular" || snap.Guard.Limit != 120 {
		t.Fatal("missing delay guard diagnostics", err, snap)
	}
}

func TestRev4EarlyPathGrowthNeedsCleanBusyCellular(t *testing.T) {
	for _, test := range []struct {
		name             string
		bearer           string
		busy, loss, late bool
		want             int
	}{
		{"clean", "cellular", true, false, false, 10},
		{"idle", "cellular", false, false, false, 9},
		{"loss", "cellular", true, true, false, 9},
		{"late", "cellular", true, false, true, 9},
		{"wifi", "wifi", true, false, false, 9},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := largeCellularClient(t)
			c.SetBearer(test.bearer)
			addr := c.groups[0].Resolvers[0]
			c.adaptiveMu.Lock()
			defer c.adaptiveMu.Unlock()
			p := c.pathLocked(addr)
			if test.busy {
				p.flight, p.bulk = 6, 6
			}
			if test.loss {
				p.observeOutcome(true)
			}
			if test.late {
				p.txLate = deliveryRisk{value: .1, at: time.Now()}
			}
			for range 12 {
				c.updateCapacityLocked(addr, 123, opWrite, nil, 50*time.Millisecond)
			}
			if p.limit != test.want {
				t.Fatalf("got %d, want %d", p.limit, test.want)
			}
		})
	}
}

func TestRev4SharedDelayOwnsBackoff(t *testing.T) {
	c := largeCellularClient(t)
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	start := time.Unix(1000, 0)
	path := &pathState{probeFloor: 40}
	c.bulkWrites = 700
	for i := range 260 {
		now := start.Add(time.Duration(i) * time.Millisecond)
		c.observeTransmitDelayLocked(path, now, now.Add(-170*time.Millisecond))
	}
	if c.writeGuard.cuts != 1 || c.transmitLimitLocked() >= cap(c.dataSlots) {
		t.Fatal("sustained delay did not reduce the shared window", c.writeGuard)
	}
}

func TestRev4CellularCapacityUsesRecentWriteFeedback(t *testing.T) {
	c := largeCellularClient(t)
	now := time.Now()
	for _, addr := range c.Profile.ResolverPool() {
		p := c.pathLocked(addr)
		p.limit, p.txRTT, p.txChecked = 48, 50, now
	}
	c.promptWriteAt = now
	full := c.dataCapacity(opWrite)
	if full != 48*len(c.Profile.ResolverPool()) {
		t.Fatal("clean pool lost earned capacity", full)
	}
	rx := c.dataCapacity(opRead)
	p := c.paths[c.groups[0].Resolvers[0]]
	p.txVariance = 35
	reduced := c.dataCapacity(opWrite)
	if reduced >= full || reduced <= full-p.limit || c.dataCapacity(opRead) != rx || p.limit != 48 {
		t.Fatal("unstable writes must keep a probe without consuming the whole window", reduced)
	}
	p.txChecked = now.Add(-time.Minute)
	if c.dataCapacity(opWrite) != full {
		t.Fatal("stale RTT penalized a new upload")
	}
	p.txChecked, p.txVariance, p.txRTT = now, 0, 130
	if c.dataCapacity(opWrite) >= full {
		t.Fatal("slow writes counted at full capacity")
	}
	c.SetBearer("wifi")
	if c.dataCapacity(opWrite) != full {
		t.Fatal("cellular scheduling affected Wi-Fi")
	}
	c.SetBearer("cellular")
	c.promptWriteAt = now.Add(-time.Minute)
	if c.dataCapacity(opWrite) != full {
		t.Fatal("discounted paths without a prompt alternative")
	}
	c.promptWriteAt = now
	p.txRTT = 48
	if c.dataCapacity(opWrite) != full {
		t.Fatal("prompt writes did not restore the share")
	}
}

func TestRev4CellularRecoveryAfterBurst(t *testing.T) {
	c := largeCellularClient(t)
	addr := c.groups[0].Resolvers[0]
	seedLoss(c, addr, 0, 50)
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	p := c.paths[addr]
	p.flight, p.bulk, p.limit = 32, 32, 48
	p.txRTT, p.minRTT = 50, 50
	p.lastLoss = time.Now()
	p.observeOutcome(true)
	ack := func() {
		for range 8 {
			c.updateCapacityLocked(addr, 123, opWrite, nil, 50*time.Millisecond)
		}
	}
	ack()
	if p.limit != 48 {
		t.Fatal("grew immediately after loss")
	}
	p.lastLoss = time.Now().Add(-time.Second)
	p.txLate = deliveryRisk{value: .2, at: time.Now()}
	p.successes = 0
	ack()
	if p.limit != 48 {
		t.Fatal("ignored missed write deadlines")
	}
	p.txLate = deliveryRisk{}
	p.successes = 0
	ack()
	if p.limit <= 48 {
		t.Fatal("timely busy writes failed to recover")
	}
}
