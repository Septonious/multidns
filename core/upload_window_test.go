package core

import (
	"context"
	"fmt"
	"testing"
)

// seedLoss drives the rolling outcome window for addr to the requested fraction,
// and pins a health RTT, so dispatch sees a resolver whose idle-load latency and
// sustained loss can be set independently (a rate-limited resolver: low RTT, high
// loss).
func seedLoss(c *Client, addr string, lossFrac float64, rttMS float64) {
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	c.health[addr] = &ResolverHealth{RTTMS: rttMS, Healthy: true}
	p := c.pathLocked(addr)
	const samples = 64
	fails := int(lossFrac*samples + 0.5)
	for i := 0; i < samples; i++ {
		p.observeOutcome(i < fails)
	}
}

// bulkPickCounts runs n bulk opWrite admissions, releasing each, and returns how
// many times each resolver was chosen.
func bulkPickCounts(t *testing.T, c *Client, n int) map[string]int {
	t.Helper()
	counts := map[string]int{}
	for i := 0; i < n; i++ {
		addr, release, err := c.acquireAnyPath(context.Background(), nil, opWrite, true, uint32(1))
		if err != nil {
			t.Fatalf("admission %d failed: %v", i, err)
		}
		counts[addr]++
		release()
	}
	return counts
}

// Rate-limited resolvers answer fast but drop queries under load; their drops cut
// the shared upload window. Bulk dispatch must park chronically lossy paths while
// clean paths can carry the load — even when the lossy paths have the lowest RTT,
// which the old spare/rtt weight treated as cheapest.
func TestBulkDispatchParksRateLimitedResolvers(t *testing.T) {
	c := uploadWindowClient(t, 10, 20)
	rs := c.groups[0].Resolvers
	lossy := map[string]bool{}
	for i, addr := range rs {
		if i < 4 { // 4 lossy (low RTT, high loss), 6 clean (higher RTT, no loss)
			seedLoss(c, addr, 0.40, 20)
			lossy[addr] = true
		} else {
			seedLoss(c, addr, 0.0, 60)
		}
	}
	counts := bulkPickCounts(t, c, 120)
	for addr := range lossy {
		if counts[addr] != 0 {
			t.Fatalf("rate-limited resolver %s took %d bulk picks despite clean capacity (should be parked)", addr, counts[addr])
		}
	}
	clean := 0
	for _, addr := range rs {
		if !lossy[addr] {
			clean += counts[addr]
		}
	}
	if clean != 120 {
		t.Fatalf("clean paths carried %d of 120 bulk picks; parking leaked work", clean)
	}
}

// A path that is lossy only when flooded must not flap back into bulk the moment
// parking lets its measured loss decay: once parked it stays parked until loss
// falls under the lower hysteresis edge, not merely back under the park gate.
func TestBulkParkHysteresis(t *testing.T) {
	c := uploadWindowClient(t, 1, 20)
	addr := c.groups[0].Resolvers[0]
	check := func() bool {
		c.adaptiveMu.Lock()
		defer c.adaptiveMu.Unlock()
		return c.pathBulkParkedLocked(c.pathLocked(addr))
	}
	seedLoss(c, addr, 0.30, 30) // over the 12% gate
	if !check() {
		t.Fatal("30% loss should park")
	}
	seedLoss(c, addr, 0.10, 30) // between 8% and 12%: still parked by latch
	if !check() {
		t.Fatal("10% loss should stay parked (hysteresis band)")
	}
	seedLoss(c, addr, 0.03, 30) // under the 8% unpark edge
	if check() {
		t.Fatal("3% loss should unpark")
	}
}

// The gate must never starve upload when too few clean paths remain: if lossy
// resolvers are the only meaningful capacity, they are still used.
func TestBulkDispatchKeepsLossyWhenNoCleanCapacity(t *testing.T) {
	c := uploadWindowClient(t, 6, 20)
	rs := c.groups[0].Resolvers
	for i, addr := range rs {
		if i < 4 { // 4 lossy, only 2 clean — below the healthy>=3 floor
			seedLoss(c, addr, 0.40, 20)
		} else {
			seedLoss(c, addr, 0.0, 60)
		}
	}
	counts := bulkPickCounts(t, c, 120)
	lossyPicks := 0
	for i, addr := range rs {
		if i < 4 {
			lossyPicks += counts[addr]
		}
	}
	if lossyPicks == 0 {
		t.Fatal("lossy paths were parked with no clean alternative; upload would stall")
	}
}

// uploadWindowClient builds an adaptive client over n resolvers, each with the
// given per-path write ceiling, so window(opWrite) can be exercised against a
// known summed capacity without a live session.
func uploadWindowClient(t *testing.T, n, perPathLimit int) *Client {
	t.Helper()
	p, _ := testProfile(t)
	p.Adaptive = true
	var rs []string
	for i := 0; i < n; i++ {
		rs = append(rs, fmt.Sprintf("192.0.2.%d:53", i+1))
	}
	p.Groups = []Group{{Name: "pool", Resolvers: rs}}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	c, err := NewClient(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	c.adaptiveMu.Lock()
	for _, a := range c.groups[0].Resolvers {
		c.pathLocked(a).limit = perPathLimit
	}
	c.adaptiveMu.Unlock()
	return c
}

// A single upload flow must scale past the old flat 256-query cap when the pool's
// summed write capacity supports it — the whole point of resolver aggregation on
// the upstream path — while staying bounded by the selective-ACK reorder window.
func TestUploadWindowScalesWithResolverCapacity(t *testing.T) {
	c := uploadWindowClient(t, 24, 40) // summed write capacity ~960
	s := &Conn{client: c, id: 1, writeLimit: largeUploadWindow}
	s.traffic.Store(1 << 20) // sustained upload

	got := s.window(opWrite)
	if got <= 256 {
		t.Fatalf("upload window did not scale past the old 256 cap at high capacity: %d", got)
	}
	if got > largeUploadWindow {
		t.Fatalf("upload window %d exceeded the reorder bound %d", got, largeUploadWindow)
	}
}

// A small or weak pool must not inflate the window: per-path capacity still
// governs, so there is no regression (and no over-commit) for few resolvers.
func TestUploadWindowBoundedBySmallPool(t *testing.T) {
	c := uploadWindowClient(t, 2, 20) // summed write capacity ~40
	s := &Conn{client: c, id: 1, writeLimit: largeUploadWindow}
	s.traffic.Store(1 << 20)

	if got := s.window(opWrite); got > 128 {
		t.Fatalf("small pool inflated the upload window to %d", got)
	}
}
