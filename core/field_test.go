package core

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func fieldClient(t testing.TB, paths ...string) *Client {
	t.Helper()
	c, err := NewClient(rev4TestProfile(paths...), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestRev4DeliveryRiskAgesAndResets(t *testing.T) {
	c := fieldClient(t, "127.0.0.1:53")
	addr := c.groups[0].Resolvers[0]
	c.recordStart(addr)
	c.recordEnd(addr, 30*time.Millisecond, 123, opWrite, nil, false)
	ctx, cancel := context.WithCancel(context.Background())
	c.recordLatePrimary(ctx, addr, opWrite, 0)
	cancel()
	c.recordLatePrimary(ctx, addr, opWrite, 0)
	c.adaptiveMu.Lock()
	p := c.paths[addr]
	now := time.Now()
	if p.txLate.score(now) == 0 || p.rxLate.score(now) != 0 || p.txLate.score(now.Add(6*time.Second)) != 0 || c.health[addr].TXLatePrimaries != 1 || c.health[addr].Timeouts != 0 {
		t.Error("late primary must affect only recent write scheduling")
	}
	p.txDeficit, p.rxDeficit = 20, -20
	c.adaptiveMu.Unlock()
	c.ResetSockets()
	c.recordLatePrimary(context.Background(), addr, opWrite, 0)
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	if p.txLate.value != 0 || p.txDeficit != 0 || p.rxDeficit != 0 {
		t.Error("previous network contaminated scheduling")
	}
}

func TestRev4ForegroundAndBackupRisk(t *testing.T) {
	const slow = "127.0.0.1:5301"
	const good = "127.0.0.1:5302"
	const bad = "127.0.0.1:5303"
	c := fieldClient(t, slow, good, bad)
	seedLoss(c, slow, 0, 85)
	seedLoss(c, good, 0, 45)
	seedLoss(c, bad, .25, 20)
	primary, release, err := c.acquireAnyPath(context.Background(), nil, opWrite, false, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if primary != good {
		t.Fatalf("ordered head chose %s", primary)
	}
	backup, releaseBackup, err := c.tryAlternative(primary, opWrite, 1, 123, true)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseBackup()
	if backup != slow {
		t.Fatalf("backup chose %s", backup)
	}
	targets, _ := c.controlTargets(nil)
	if len(targets) != 2 || targets[0] != good || targets[1] != slow {
		t.Fatalf("control order %v", targets)
	}
}

func TestRev4DirectionCreditsAndReadDemand(t *testing.T) {
	c := fieldClient(t, "127.0.0.1:5301", "127.0.0.1:5302")
	a, b := c.groups[0].Resolvers[0], c.groups[0].Resolvers[1]
	seedLoss(c, a, 0, 50)
	seedLoss(c, b, 0, 50)
	c.adaptiveMu.Lock()
	pa, pb := c.paths[a], c.paths[b]
	pa.limit, pb.limit = 64, 4
	pa.rx.limit, pb.rx.limit = 3, 32
	pa.txDeficit = 50
	c.adaptiveMu.Unlock()
	addr, release, err := c.acquireAnyPath(context.Background(), nil, opRead, true, 1)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if addr != b {
		t.Fatal("read picked the high TX path over the high RX path")
	}
	c.adaptiveMu.Lock()
	if pa.txDeficit != 50 {
		t.Error("read spent upload credits")
	}
	c.adaptiveMu.Unlock()
	conn := &Conn{client: c, writeLimit: largeUploadWindow, readSize: chunkSize}
	conn.traffic.Store(1 << 20)
	if got := conn.window(opRead); got > 2 {
		t.Fatalf("upload inflated receive speculation: %d", got)
	}
	conn.readBytes.Store(1 << 16)
	if got := conn.window(opRead); got < 20 {
		t.Fatalf("real download did not expand: %d", got)
	}
}

func TestRev4CellularLossAndBurst(t *testing.T) {
	for _, bearer := range []string{"cellular", "wifi"} {
		t.Run(bearer, func(t *testing.T) {
			c := fieldClient(t, "127.0.0.1:5301")
			c.SetBearer(bearer)
			addr := c.groups[0].Resolvers[0]
			seedLoss(c, addr, 0, 50)
			c.adaptiveMu.Lock()
			path := c.paths[addr]
			path.limit, path.txRTT, path.minRTT, path.txChecked = 48, 50, 45, time.Now()
			c.adaptiveMu.Unlock()
			fail := func() {
				c.recordStart(addr)
				c.recordEnd(addr, 160*time.Millisecond, 0, opWrite, context.DeadlineExceeded, false)
			}
			fail()
			c.adaptiveMu.Lock()
			if path.limit >= 48 || (bearer == "cellular") != path.retryAt.IsZero() {
				t.Errorf("first loss on %s: window %d, cooldown %v", bearer, path.limit, path.retryAt)
			}
			first := path.limit
			c.adaptiveMu.Unlock()
			fail()
			fail()
			c.adaptiveMu.Lock()
			defer c.adaptiveMu.Unlock()
			if path.limit > first/2 || path.retryAt.IsZero() {
				t.Error("burst failed to back off")
			}
		})
	}
}

func TestRev4RepairReserveIsBoundedAndCharged(t *testing.T) {
	c := fieldClient(t, "127.0.0.1:5301", "127.0.0.1:5302")
	conn := &Conn{client: c, writeLimit: largeUploadWindow}
	f := frame{Seq: 200, Bulk: true}
	conn.trackWrite(&f)
	if f.repair() || !f.isBulk() {
		t.Fatal("distant write marked urgent")
	}
	conn.writeHead.Store(140)
	if !f.repair() || !f.isBulk() {
		t.Fatal("near-head write must remain bulk for the primary")
	}
	conn.writeHead.Store(200)
	if f.isBulk() {
		t.Fatal("head not promoted")
	}
	addr := c.groups[0].Resolvers[0]
	for i := range 8 {
		_, release, err := c.tryAlternative(addr, opWrite, uint32(i), 123, true)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
	}
	if _, _, err := c.tryAlternative(addr, opWrite, 10, 123, true); err != errPathBusy {
		t.Fatal("repair reserve exceeded")
	}
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	if c.txPacer.at.IsZero() || c.txPacer.bytes > directionBurst-123 || !c.rxPacer.at.IsZero() {
		t.Error("repair missed directional pacing")
	}
}

func TestRev4IndependentPayloadCeilings(t *testing.T) {
	c := fieldClient(t, "127.0.0.1:5301")
	const rate = 15_000_000 / 8
	c.adaptiveMu.Lock()
	var up, down int
	for i := range 1000 {
		now := time.Unix(1000, int64(i)*1_000_000)
		for _, op := range []byte{opWrite, opRead} {
			p := c.directionPacer(op)
			size, total := 123, &up
			if op == opRead {
				size, total = chunkSize, &down
			}
			for p.wait(now, size, true) == 0 {
				p.bytes -= float64(size)
				*total += size
			}
		}
	}
	c.adaptiveMu.Unlock()
	for _, total := range []int{up, down} {
		if total < rate*99/100 || total > rate+directionBurst {
			t.Fatalf("one-second directional budget %d", total)
		}
	}
	var s struct {
		Limit int `json:"direction_limit_mbps"`
	}
	if err := json.Unmarshal([]byte(c.StatsJSON()), &s); err != nil || s.Limit != 15 {
		t.Fatal("incorrect diagnostic ceiling", err, s.Limit)
	}
}

func TestRev4DeliveryBackpressurePreservesBytes(t *testing.T) {
	c := fieldClient(t, "127.0.0.1:5301")
	// Freeze refill for this read and expire its deadline.
	c.delivery.at = time.Now().Add(time.Second)
	conn := &Conn{client: c, ctx: c.ctx, buffer: []byte("hello"), readDeadline: time.Now().Add(-time.Second)}
	var out [5]byte
	if n, err := conn.Read(out[:]); n != 0 || err != context.DeadlineExceeded || conn.readSeq.Load() != 0 {
		t.Fatalf("read returned %d, %v", n, err)
	}
	c.delivery = directionPacer{}
	conn.SetReadDeadline(time.Time{})
	if n, err := conn.Read(out[:]); n != 5 || err != nil || string(out[:]) != "hello" || conn.readSeq.Load() != 1 {
		t.Fatalf("retry returned %d, %v, %q", n, err, out)
	}
	other := &Conn{client: c, ctx: c.ctx, buffer: []byte("world")}
	if _, err := other.Read(out[:]); err != nil || string(out[:]) != "world" {
		t.Fatalf("second stream returned %q, %v", out, err)
	}
	if c.delivery.bytes > directionBurst-5 || !c.txPacer.at.IsZero() || !c.rxPacer.at.IsZero() {
		t.Fatal("delivery reused a request budget")
	}
}

func TestRev4WidePoolRequiresFreshACKs(t *testing.T) {
	var paths []string
	for i := range 20 {
		paths = append(paths, fmt.Sprintf("127.0.0.1:%d", 5300+i))
	}
	c := fieldClient(t, paths...)
	c.SetBearer("cellular")
	for _, addr := range paths {
		seedLoss(c, addr, 0, 120)
		c.paths[addr].limit = 64
	}
	c.leasedWrites = 900
	if c.dataCapacity(opWrite) != 1280 || c.hedgeDelay(paths[0], opWrite, true) < 150*time.Millisecond || c.repairLimitLocked(opWrite) != 8 {
		t.Fatal("slow pool started with a short write deadline or a larger repair reserve")
	}
	c.recordStart(paths[1])
	c.recordEnd(paths[1], 50*time.Millisecond, c.uploadSize, opWrite, nil, false)
	if c.dataCapacity(opWrite) != c.cellularWriteFlight() || c.hedgeDelay(paths[0], opWrite, true) != 100*time.Millisecond {
		t.Fatal("timely write ACK did not enable bounded upload scheduling")
	}
	if c.repairLimitLocked(opWrite) != 48 || c.repairLimitLocked(opRead) != 8 {
		t.Fatal("read and write repair bounds changed together")
	}
	c.leasedWrites = 320
	if c.repairLimitLocked(opWrite) != 20 {
		t.Fatal("write repair reserve did not shrink with demand")
	}
	c.leasedWrites = 0
	c.SetBearer("wifi")
	if c.dataCapacity(opWrite) != 1280 || c.foregroundReserve(64, opWrite) != 1 {
		t.Fatal("cellular offer limit changed wifi scheduling")
	}
	c.SetBearer("cellular")
	c.promptWriteAt = time.Now().Add(-2 * time.Second)
	if c.dataCapacity(opWrite) != 1280 || c.hedgeDelay(paths[0], opWrite, true) < 150*time.Millisecond {
		t.Fatal("stale upload feedback retained")
	}
	c.promptWriteAt = time.Now()
	c.ResetSockets()
	if !c.promptWriteAt.IsZero() {
		t.Fatal("handover retained upload timing")
	}
}

func TestRev4InteractiveReadUsesReadFeedback(t *testing.T) {
	c := fieldClient(t, "127.0.0.1:5301")
	c.SetBearer("cellular")
	c.dataSlots = make(chan struct{}, 1024)
	seedLoss(c, c.groups[0].Resolvers[0], .25, 45)
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	p := c.paths[c.groups[0].Resolvers[0]]
	now := time.Now()
	p.lastIssue = now
	price := func(op byte) float64 { return c.foregroundCostLocked(p, nil, 45, now, op) }
	if price(opRead) >= price(opWrite) {
		t.Fatal("write failures displaced healthy reads")
	}
	before := price(opRead)
	p.rxLate.observe(now, true)
	if price(opRead) <= before {
		t.Fatal("read errors were ignored")
	}
}

func TestRev4ReducedWriteBudgetKeepsRoomForHead(t *testing.T) {
	const addr = "127.0.0.1:5301"
	var paths []string
	for i := range 20 {
		paths = append(paths, fmt.Sprintf("127.0.0.1:%d", 5301+i))
	}
	c := fieldClient(t, paths...)
	c.SetBearer("cellular")
	seedLoss(c, addr, 0, 45)
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	for _, tc := range []struct{ limit, reserve int }{{460, 8}, {64, 2}, {24, 0}} {
		c.writeGuard.limit = tc.limit
		c.leasedData = tc.limit - tc.reserve
		c.leasedWrites = c.leasedData
		if c.pathAvailableLocked(addr, opWrite, true) || c.pathAvailableLocked(addr, opWrite, false) != (tc.reserve > 0) {
			t.Fatalf("bad priority at %d", tc.limit)
		}
		c.leasedWrites = tc.limit
		if c.pathAvailableLocked(addr, opWrite, false) {
			t.Fatal("repair exceeded the guard")
		}
		c.leasedWrites = tc.limit - tc.reserve - 1
		if !c.pathAvailableLocked(addr, opWrite, true) {
			t.Fatal("unused bulk budget")
		}
	}
}

func TestRev4LocalSlotQueueDoesNotMarkPrimaryLate(t *testing.T) {
	addr := testDNS(t, rev4TestServer(t))
	c := fieldClient(t, addr)
	seedLoss(c, addr, 0, 20)
	// Block local dispatch long enough for the old backup timer to expire.
	for range cap(c.slots) {
		c.slots <- struct{}{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	f := frame{Op: opWrite, Stream: 17, Data: []byte("sample"), Bulk: true}
	done := make(chan struct{})
	go func() { defer close(done); _, _ = c.race(ctx, f, 0) }()
	for len(c.dataSlots) == 0 && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if ctx.Err() != nil {
		t.Fatal("primary did not reach local slots")
	}
	time.Sleep(c.hedgeDelay(addr, opWrite, true) + 50*time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancellation stuck before dispatch")
	}
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	if c.health[addr].TXLatePrimaries != 0 || c.queries.Load() != 0 {
		t.Fatal("local delay recorded as network latency")
	}
}
