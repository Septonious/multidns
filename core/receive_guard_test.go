package core

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Septonious/multidns/transport/v4/wire"
)

func TestRev4SharedReceiveGuardModel(t *testing.T) {
	// Deterministic common-bottleneck model: all paths share 100 useful
	// concurrent credits. Excess above that incurs 3 ms of queueing per
	// additional credit. Independent path controllers cannot see this cap.
	// This is a controller-model test, not a physical-network benchmark.
	const hard, bdp = 160, 100
	var g receiveGuard
	start := time.Unix(1000, 0)
	totalUseful, tailSamples, maxTail := 0, 0, 0.0
	for i := 0; i < 3000; i++ {
		now := start.Add(time.Duration(i) * 10 * time.Millisecond)
		limit := g.limit
		if limit == 0 {
			limit = hard
		}
		excess := float64(max(0, limit-bdp) * 3)
		g.observe(now, now.Add(-time.Duration(75+excess)*time.Millisecond), excess, 30, limit, hard)
		if i >= 300 {
			totalUseful += min(limit, bdp)
			tailSamples++
			maxTail = max(maxTail, excess)
		}
		if g.limit > hard || g.limit < 0 {
			t.Fatal("credit ceiling violated")
		}
	}
	utilization := float64(totalUseful) / float64(bdp*tailSamples)
	t.Logf("shared-bottleneck model: baseline excess=180ms, steady-state maximum excess=%.1fms, modeled utilization=%.2f%%, cuts=%d, recoveries=%d", maxTail, utilization*100, g.cuts, g.recoveries)
	if g.cuts == 0 || g.recoveries == 0 || maxTail > 60 || utilization < .90 {
		t.Fatal("receive controller failed modeled delay/goodput bounds")
	}
}

func TestRev4ReceiveGuardStaleAndQuietEvidence(t *testing.T) {
	start := time.Unix(1000, 0)
	g := receiveGuard{limit: 100, lastAdjustment: start}
	for i := 0; i < 100; i++ {
		now := start.Add(time.Duration(i) * 10 * time.Millisecond)
		g.observe(now, start.Add(-time.Second), 500, 30, 100, 160)
	}
	if g.limit != 100 || g.samples != 0 {
		t.Fatal("stale feedback altered new epoch")
	}
	for i := 0; i < 80; i++ {
		now := start.Add(time.Second + time.Duration(i)*10*time.Millisecond)
		g.observe(now, now.Add(-10*time.Millisecond), 250, 30, 2, 160)
	}
	if g.limit != 100 || g.cuts != 0 {
		t.Fatal("unloaded latency caused a shared capacity cut")
	}
}

func TestRev4ReceiveGuardAdmissionAndNetworkReset(t *testing.T) {
	p := rev4TestProfile("127.0.0.1:53")
	c, err := NewClient(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	addr := c.groupsSnapshot()[0].Resolvers[0]
	c.adaptiveMu.Lock()
	path := c.pathLocked(addr)
	path.limit, path.rx.limit, path.probeFloor = 64, 32, 75
	c.readGuard.limit = 24
	c.leasedReads, c.leasedData = 23, 23
	if c.pathAvailableLocked(addr, opRead, true) {
		c.adaptiveMu.Unlock()
		t.Fatal("bulk consumed reserved read position")
	}
	if !c.pathAvailableLocked(addr, opRead, false) || !c.pathAvailableLocked(addr, opWrite, true) {
		c.adaptiveMu.Unlock()
		t.Fatal("foreground or TX credits were blocked")
	}
	c.leasedReads = 24
	if c.pathAvailableLocked(addr, opRead, false) {
		c.adaptiveMu.Unlock()
		t.Fatal("shared cap exceeded")
	}
	// The guard must not consume or fabricate physical credits.
	c.leasedReads, c.leasedData = 0, 0
	c.adaptiveMu.Unlock()
	c.ResetSockets()
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	if c.receiveLimitLocked() != cap(c.readSlots) || path.probeFloor != 0 {
		t.Fatal("old network baseline retained")
	}
}

func TestRev4IdleSessionKeepalive(t *testing.T) {
	server := rev4TestServer(t)
	p := rev4TestProfile(testDNS(t, server))
	c, err := NewClient(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	now := time.Now()
	if err = c.keepRev4Session(now); err != nil {
		t.Fatal(err)
	}
	server.rev4.mu.Lock()
	n := len(server.rev4.sessions)
	server.rev4.mu.Unlock()
	if n != 0 {
		t.Fatal("idle scanner allocated an authenticated session")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err = c.Probe(ctx); err != nil {
		t.Fatal(err)
	}
	c.rev4Mu.Lock()
	s := c.rev4
	c.rev4Mu.Unlock()
	server.rev4.mu.Lock()
	v := server.rev4.sessions[s.id]
	server.rev4.mu.Unlock()
	if v == nil {
		t.Fatal("missing server session")
	}
	v.mu.Lock()
	v.last = now.Add(-4 * time.Minute)
	v.mu.Unlock()
	s.lastReply.Store(now.Add(-2 * time.Minute).UnixNano())
	if err = c.keepRev4Session(time.Now()); err != nil {
		t.Fatal(err)
	}
	server.pruneRev4(time.Now().Add(2 * time.Minute))
	server.rev4.mu.Lock()
	got := server.rev4.sessions[s.id]
	server.rev4.mu.Unlock()
	if got != v {
		t.Fatal("idle keepalive did not preserve session identity")
	}
}

func TestRev4OldNetworkFeedbackDoesNotRestoreDelay(t *testing.T) {
	p := rev4TestProfile("127.0.0.1:53")
	c, e := NewClient(p, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	addr := c.groupsSnapshot()[0].Resolvers[0]
	generation := c.networkChanges.Load()
	c.recordStart(addr)
	c.ResetSockets()
	c.recordTransportSuccess(addr, pathReply{network: "udp", generation: generation})
	c.recordEnd(addr, 500*time.Millisecond, 768, opRead, nil, false, generation)
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	h := c.health[addr]
	if h.InFlight != 0 || h.Replies != 0 || h.RTTMS != 0 || c.readGuard.samples != 0 {
		t.Fatal("obsolete network feedback updated new controller", h)
	}
}

func TestRev4QueuedHeadPromotion(t *testing.T) {
	p := rev4TestProfile("127.0.0.1:53")
	c, err := NewClient(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	addr := c.groupsSnapshot()[0].Resolvers[0]
	c.adaptiveMu.Lock()
	path := c.pathLocked(addr)
	path.limit, path.rx.limit = 64, 32
	c.readGuard.limit = 24
	c.leasedReads, c.leasedData = 23, 23
	c.adaptiveMu.Unlock()
	var head atomic.Uint32
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	type result struct {
		release func()
		err     error
	}
	done := make(chan result, 1)
	go func() {
		_, release, err := c.acquirePriorityPath(ctx, []string{addr}, opRead, true, 1, func() bool { return head.Load() == 1 })
		done <- result{release, err}
	}()
	for {
		c.adaptiveMu.Lock()
		n := len(c.admissions)
		c.adaptiveMu.Unlock()
		if n == 1 {
			break
		}
		select {
		case got := <-done:
			if got.release != nil {
				got.release()
			}
			t.Fatal("future chunk consumed the foreground reserve", got.err)
		case <-ctx.Done():
			t.Fatal("admission was not queued")
		case <-time.After(time.Millisecond):
		}
	}
	head.Store(1)
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatal("required head did not gain admission", got.err)
		}
		got.release()
	case <-ctx.Done():
		t.Fatal("head promotion stalled")
	}
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	if c.leasedReads != 23 || c.leasedData != 23 || len(c.admissions) != 0 {
		t.Fatal("promotion created or lost a physical lease")
	}
}

func TestRev4ReducedReceiveCapByteIntegrity(t *testing.T) {
	s := rev4TestServer(t)
	p := rev4TestProfile(testDNS(t, s), testDNS(t, s))
	c, err := NewClient(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.adaptiveMu.Lock()
	c.readGuard.limit = 24
	c.adaptiveMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conn, err := c.DialContext(ctx, "tcp", echoTCP(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(18 * time.Second))
	payload := bytes.Repeat([]byte{9, 3, 5, 7}, 16384)
	done := make(chan error, 1)
	go func() {
		n, err := conn.Write(payload)
		if err == nil && n != len(payload) {
			err = io.ErrShortWrite
		}
		done <- err
	}()
	out := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, out); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, payload) {
		t.Fatal("receive cap corrupted or lost stream data")
	}
}

func TestRev4InvalidReplyClassification(t *testing.T) {
	c := &Client{Profile: Profile{ProtocolVersion: 4}}
	for _, err := range []error{wire.ErrReplay, wire.ErrPacket, errRev4Packet} {
		c.recordFailure(fmt.Errorf("%w: %w", errInvalidReply, err))
	}
	got := c.invalidReplyStats()
	if c.invalidReplies.Load() != 3 || got.Replay != 1 || got.Envelope != 1 || got.Other != 1 {
		t.Fatal("incorrect invalid reply classification", got)
	}
}

func TestRev4DuplexKeepsDirectionalAndInteractiveCredits(t *testing.T) {
	p := rev4TestProfile("127.0.0.1:53")
	c, err := NewClient(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.activeUploads.Store(1)
	c.adaptiveMu.Lock()
	c.readGuard.duplexBaseMS = 15
	fast := c.receiveAdmissionLimitLocked()
	c.readGuard.duplexBaseMS = 36
	slow := c.receiveAdmissionLimitLocked()
	c.readGuard.limit = 24
	if slow <= fast || c.receiveAdmissionLimitLocked() != 24 {
		t.Error("duplex read allowance did not track RTT within the congestion guard")
	}
	c.writeGuard.limit = 32
	c.leasedData, c.leasedReads = 30, 0
	if c.globalAvailableLocked(opWrite, true) || !c.globalAvailableLocked(opWrite, false) || !c.globalAvailableLocked(opRead, true) {
		t.Error("shared write limit did not preserve read and interactive capacity")
	}
	c.leasedData, c.leasedReads = 0, 0
	c.adaptiveMu.Unlock()
	c.ResetSockets()
	c.adaptiveMu.Lock()
	defer c.adaptiveMu.Unlock()
	if c.readGuard.limit != 0 || c.readGuard.duplexBaseMS != 0 || c.writeGuard.limit != 0 {
		t.Error("shared controller retained obsolete network feedback")
	}
}
