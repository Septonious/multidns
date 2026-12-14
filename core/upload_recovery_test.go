package core

import (
	"context"
	"testing"
	"time"
)

func TestRev4UploadRecoveryNeedsRepeatedSharedPressure(t *testing.T) {
	for _, tt := range []struct {
		name                string
		paths, late, flight int
		want                int
	}{
		{"one slow path", 1, 200, 300, 0},
		{"few misses", 8, 49, 300, 0},
		{"small flight", 8, 12, 60, 0},
		{"shared pressure", 8, 50, 300, 240},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var r uploadRecovery
			p := make([]pathState, tt.paths)
			start := time.Unix(100, 0)
			for i := range 2 {
				now := start.Add(time.Duration(i) * recoveryQuiet)
				for k := range tt.late {
					r.missed(now, &p[k%tt.paths], tt.flight)
				}
				if i == 0 && r.activeWindow(now) != 0 {
					t.Fatal("one burst constrained startup")
				}
			}
			if got := r.activeWindow(start.Add(recoveryQuiet)); got != tt.want {
				t.Fatalf("window = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestRev4UploadRecoveryGrowthAndExpiry(t *testing.T) {
	start := time.Unix(100, 0)
	r := uploadRecovery{last: start, adjusted: start, pressure: start, window: 240}
	now := start.Add(3 * cellularHedgeLimit)
	for range 240 {
		r.acknowledged(now, start.Add(-time.Millisecond), 240)
		r.acknowledged(now, start.Add(time.Millisecond), 100)
	}
	if r.delivered != 0 || r.window != 240 {
		t.Fatal("old or idle replies grew the window")
	}
	for range 240 {
		r.acknowledged(now, now.Add(-time.Millisecond), 240)
	}
	if r.activeWindow(now) != 242 {
		t.Fatal("fresh ACKs did not reopen window")
	}
	now = start.Add(recoveryQuiet)
	var paths [5]pathState
	for i := range 100 {
		r.missed(now, &paths[i%5], 600)
	}
	if r.window != 242 || r.events != 1 {
		t.Fatal("a second burst raised the bound or counted more than once")
	}
	idle := now.Add(recoveryQuiet + time.Millisecond)
	if r.activeWindow(idle) != 0 {
		t.Fatal("idle transfer retained old window")
	}
	expired := now.Add(recoveryLifetime)
	for at := now; !at.After(expired); at = at.Add(cellularHedgeLimit) {
		r.acknowledged(at, at, 250)
	}
	if r.activeWindow(expired) != 0 {
		t.Fatal("continued demand extended the bound")
	}
	idle = expired.Add(recoveryQuiet + time.Millisecond)
	for i := range 100 {
		r.missed(idle, &paths[i%5], 300)
	}
	if r.activeWindow(idle) != 0 || r.events != 1 {
		t.Fatal("a new transfer inherited pressure or lost the session counter")
	}
}

func TestRev4UploadRecoveryScopeAndDiagnostics(t *testing.T) {
	c := largeCellularClient(t)
	addr := c.groups[0].Resolvers[0]
	before := len(c.paths)
	c.transportSample()
	if len(c.paths) != before {
		t.Fatal("sampling changed path state")
	}
	writes, reads := c.dataCapacity(opWrite), c.dataCapacity(opRead)
	if writes < 100 {
		t.Fatal("expected a wide pool")
	}
	c.adaptiveMu.Lock()
	p := c.pathLocked(addr)
	p.lossCuts, p.delayCuts, p.budgetCuts = 2, 3, 4
	now := time.Now()
	p.retryAt, p.lateEpoch = now.Add(time.Second), 10
	c.uploadRecovery = uploadRecovery{last: now, adjusted: now, window: 80, events: 3}
	c.adaptiveMu.Unlock()
	s := c.transportSample()
	if s.Window != 80 || s.RecoveryWindow != 80 || s.RecoveryEvents != 3 || s.DelayedPaths != 1 ||
		s.TXLossCuts != 2 || s.TXDelayCuts != 3 || s.TXBudgetCuts != 4 {
		t.Fatalf("unexpected timeline sample %+v", s)
	}
	if c.dataCapacity(opRead) != reads || c.dataCapacity(opWrite) != s.Window {
		t.Fatal("shared recovery changed read capacity or disagreed with diagnostics")
	}
	c.SetBearer("wifi")
	if c.dataCapacity(opWrite) != writes || c.transportSample().RecoveryWindow != 0 {
		t.Fatal("cellular recovery affected Wi-Fi")
	}
	c.SetBearer("cellular")
	c.adaptiveMu.Lock()
	c.writeGuard.limit = 60
	c.adaptiveMu.Unlock()
	if c.dataCapacity(opWrite) != 60 {
		t.Fatal("recovery bypassed tighter delay guard")
	}
	c.ResetSockets()
	c.recordLatePrimary(context.Background(), addr, opWrite, 0)
	c.recordEnd(addr, time.Millisecond, 123, opWrite, nil, false, exchangeFeedback{bulkPrimary: true})
	s = c.transportSample()
	if !c.uploadRecovery.last.IsZero() || p.lateEpoch != 0 || s.RecoveryWindow != 0 || s.RecoveryEvents != 3 {
		t.Fatal("handover retained recovery state, accepted stale feedback or discarded counters")
	}
}

func TestRev4UploadRecoveryIgnoresSeparatedBursts(t *testing.T) {
	// Even with continuous demand, occasional stalls can be independent.
	// An ACK-filled gap longer than the observation horizon separates them.
	start := time.Unix(100, 0)
	var r uploadRecovery
	var paths [5]pathState
	for i := range 3 {
		now := start.Add(time.Duration(i) * 2 * time.Second)
		for j := range 100 {
			r.missed(now, &paths[j%5], 300)
		}
		for range 19 {
			now = now.Add(100 * time.Millisecond)
			r.acknowledged(now, now.Add(-time.Millisecond), 300)
		}
	}
	if r.events != 0 {
		t.Fatal("separated bursts constrained working paths")
	}
}

func TestRev4UploadRecoverySamplesOnlyCurrentBulkWrites(t *testing.T) {
	c := largeCellularClient(t)
	addr := c.groups[0].Resolvers[0]
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c.recordLatePrimary(ctx, addr, opWrite, 0)
	c.recordLatePrimary(context.Background(), addr, opRead, 0)
	c.recordStart(addr)
	c.recordEnd(addr, time.Millisecond, 123, opWrite, nil, false, exchangeFeedback{})
	if !c.uploadRecovery.last.IsZero() {
		t.Fatal("cancellation, read or foreground ACK updated recovery")
	}
	c.recordLatePrimary(context.Background(), addr, opWrite, 0)
	if c.uploadRecovery.late != 1 || c.uploadRecovery.paths != 1 {
		t.Fatal("missed write deadline wasn't recorded")
	}
	c.recordStart(addr)
	c.uploadRecovery.last = time.Time{}
	c.recordEnd(addr, time.Millisecond, 123, opWrite, nil, false, exchangeFeedback{bulkPrimary: true})
	if c.uploadRecovery.last.IsZero() {
		t.Fatal("missing primary feedback")
	}
}
