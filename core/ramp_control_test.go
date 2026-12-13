package core

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestRev4OfferRequiresSharedLoss(t *testing.T) {
	var g cellularOffer
	var paths [8]pathState
	start := time.Unix(1000, 0)
	epoch := func(ms, used, n, losses int) {
		for i := range 251 {
			now := start.Add(time.Duration(ms)*time.Millisecond + time.Duration(i)*500*time.Microsecond)
			g.observe(now, now.Add(-50*time.Millisecond), &paths[i%n], i < losses, used, 810)
		}
	}
	epoch(0, 750, 1, 30)
	epoch(200, 750, 8, 4)
	epoch(400, 60, 8, 40)
	if g.limit != 0 {
		t.Fatal("isolated loss, light loss or idle traffic cut the whole pool")
	}
	epoch(600, 750, 8, 20)
	if g.limit != 500 || g.cuts != 1 {
		t.Fatalf("shared pressure ignored: %+v", g)
	}
	for i := range 251 {
		g.observe(start.Add(810*time.Millisecond), start, &paths[i%8], true, 750, 810)
	}
	epoch(850, 500, 8, 50)
	epoch(1500, 500, 8, 0)
	epoch(1800, 120, 8, 0)
	if g.limit != 500 || g.cuts != 1 {
		t.Fatal("stale loss, cooldown or low demand changed the limit")
	}
	epoch(2200, 490, 8, 0)
	if g.limit != 525 || g.recoveries != 1 {
		t.Fatalf("expected one recovery: %+v", g)
	}
	if g.current(start.Add(5*time.Second)) != 0 {
		t.Fatal("idle offer did not expire")
	}
	epoch(5500, 700, 8, 0)
	if g.limit != 0 || g.cuts != 1 {
		t.Fatal("idle restart kept limit or lost cumulative diagnostics")
	}
}

func TestRev4OfferOnlyFreshBulkPrimaries(t *testing.T) {
	c := largeCellularClient(t)
	addr := c.groups[0].Resolvers[0]
	ack := func(meta exchangeFeedback, ok bool, size int, err error) {
		c.recordStart(addr)
		c.recordEnd(addr, 45*time.Millisecond, size, opWrite, err, !ok, meta)
	}
	fresh := exchangeFeedback{bulkPrimary: true}
	ack(fresh, false, 123, nil)
	ack(fresh, true, 0, nil)
	ack(exchangeFeedback{}, true, 123, nil)
	ack(exchangeFeedback{bulkPrimary: true, generation: 1}, true, 123, nil)
	ack(fresh, true, 0, context.Canceled)
	c.SetBearer("wifi")
	ack(fresh, true, 123, nil)
	c.SetBearer("cellular")
	ack(fresh, true, 123, nil)
	ack(fresh, true, 0, context.DeadlineExceeded)
	if c.writeOffer.samples != 2 || c.writeOffer.lost != 1 {
		t.Fatalf("incorrect samples: %+v", c.writeOffer)
	}
}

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
	c.writeOffer = cellularOffer{limit: 440, last: time.Now()}
	c.adaptiveMu.Unlock()
	c.recordStart(addr)
	c.ResetSockets()
	c.recordEnd(addr, 30*time.Millisecond, 123, opWrite, nil, false, exchangeFeedback{bulkPrimary: true})
	c.recordTCPFallback(addr, context.DeadlineExceeded, false, 0)
	if p.limit != 8 || p.rx.limit != 8 || p.successes+p.rx.successes != 0 || p.txRTT+p.rx.rtt != 0 || !p.lastCut.IsZero() || !p.retryAt.IsZero() || !p.readRetryAt.IsZero() || p.udpFailures != 0 || p.preferTCP || c.writeOffer != (cellularOffer{}) {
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
	c.writeOffer = cellularOffer{limit: 120, last: time.Now(), cuts: 1}
	if c.dataCapacity(opWrite) != 120 || s.transferWindow(opWrite, true) != 32 {
		t.Fatal("offer or flow share ignored")
	}
	var snap struct {
		Bearer string
		Guard  transmitGuardStats `json:"transmit_guard"`
	}
	if err := json.Unmarshal([]byte(c.StatsJSON()), &snap); err != nil || snap.Bearer != "cellular" || snap.Guard.OfferLimit != 120 || snap.Guard.OfferCuts != 1 {
		t.Fatal("missing offer diagnostics", err, snap)
	}
	c.writeGuard.limit = 80
	if c.dataCapacity(opWrite) != 80 {
		t.Fatal("offer overrode delay guard")
	}
	c.writeGuard.limit = 0
	c.SetBearer("wifi")
	if c.dataCapacity(opWrite) <= 120 {
		t.Fatal("cellular limit leaked into Wi-Fi")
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
	c.writeOffer = cellularOffer{samples: 200, limit: 500, cuts: 2, last: start}
	for i := range 260 {
		now := start.Add(time.Duration(i) * time.Millisecond)
		c.observeTransmitDelayLocked(path, now, now.Add(-170*time.Millisecond))
	}
	if c.writeGuard.cuts != 1 || c.writeOffer.limit != 0 || c.writeOffer.samples != 0 || c.writeOffer.cuts != 2 {
		t.Fatal("delay and loss cuts stacked", c.writeGuard, c.writeOffer)
	}
	for i := range 800 {
		now := c.writeGuard.lastCut.Add(time.Duration(i+10) * time.Millisecond)
		c.writeOffer.observe(now, now.Add(-50*time.Millisecond), path, true, 700, 810)
	}
	if c.writeOffer.samples != 0 {
		t.Fatal("old burst survived delay cut")
	}
	now := c.writeGuard.lastCut.Add(1200 * time.Millisecond)
	c.writeOffer.observe(now, now.Add(-50*time.Millisecond), path, false, 700, 810)
	if c.writeOffer.samples != 1 || c.writeOffer.cuts != 2 {
		t.Fatal("new samples or counters lost")
	}
}

func TestRev4CellularRecoveryRequiresDemonstratedCapacity(t *testing.T) {
	var paths [8]pathState
	start := time.Unix(1000, 0)
	epoch := func(g *cellularOffer, ms, used, losses, delay int) {
		for i := range 251 {
			now := start.Add(time.Duration(ms)*time.Millisecond + time.Duration(i)*500*time.Microsecond)
			g.observe(now, now.Add(-time.Duration(delay)*time.Millisecond), &paths[i%8], i < losses, used, 810)
		}
	}
	var g cellularOffer
	epoch(&g, 0, 750, 0, 55)
	epoch(&g, 150, 700, 0, 55)
	epoch(&g, 300, 740, 0, 55)
	if g.proven != 700 {
		t.Fatal("peak was treated as sustainable", g)
	}
	epoch(&g, 450, 750, 20, 55)
	if g.limit != 500 || g.cuts != 1 {
		t.Fatal("loss response was weakened", g)
	}
	for _, test := range []struct {
		name                      string
		delay, used, losses, want int
	}{
		{"prompt", 55, 490, 0, 562},
		{"late", 105, 490, 0, 500},
		{"idle", 55, 320, 0, 500},
		{"renewed loss", 55, 490, 4, 500},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := g
			for i := range 3 {
				epoch(&f, 650+i*175, test.used, test.losses, test.delay)
			}
			if f.limit != test.want {
				t.Fatal("unexpected recovery", f)
			}
		})
	}
	near := g
	near.proven = 510
	for i := range 3 {
		epoch(&near, 650+i*175, 490, 0, 55)
	}
	if near.limit != 510 {
		t.Fatal("overshot previous capacity", near)
	}
	epoch(&g, 1100, 500, 18, 55)
	if g.proven != 0 || g.limit != 405 {
		t.Fatal("second burst kept old capacity", g)
	}
	for i := range 3 {
		epoch(&g, 1300+i*175, 400, 0, 55)
	}
	if g.limit != 405 {
		t.Fatal("accelerated growth after second burst", g)
	}
	g.onDelayCut(start.Add(2 * time.Second))
	if g.proven != 0 || g.clean != 0 || g.limit != 0 {
		t.Fatal("delay cut kept recovery history", g)
	}
}
