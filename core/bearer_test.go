package core

import (
	"net"
	"testing"
	"time"
)

func TestParseBearerAndOnCellular(t *testing.T) {
	c := &Client{}
	if c.onCellular() {
		t.Fatal("default (unknown) must not be treated as cellular")
	}
	for _, s := range []string{"cellular", "mobile", "wwan", "cell"} {
		c.SetBearer(s)
		if !c.onCellular() {
			t.Fatalf("%q should be cellular", s)
		}
	}
	for _, s := range []string{"wifi", "wi-fi", "wlan", "ethernet", "", "nonsense"} {
		c.SetBearer(s)
		if c.onCellular() {
			t.Fatalf("%q must not be cellular", s)
		}
	}
}

// bufConn is a net.Conn stub that records the last SetReadBuffer request.
type bufConn struct {
	net.Conn
	size int
}

func (b *bufConn) SetReadBuffer(n int) error { b.size = n; return nil }

func TestBoundLocalUploadBufferFollowsBearer(t *testing.T) {
	c := &Client{}
	bc := &bufConn{}
	c.SetBearer("wifi")
	c.boundLocalUploadBuffer(bc)
	if bc.size != localUploadRcvBuf {
		t.Fatalf("wifi bound = %d, want %d", bc.size, localUploadRcvBuf)
	}
	c.SetBearer("cellular")
	c.boundLocalUploadBuffer(bc)
	if bc.size != localUploadRcvBufCellular {
		t.Fatalf("cellular bound = %d, want %d", bc.size, localUploadRcvBufCellular)
	}
	if localUploadRcvBufCellular >= localUploadRcvBuf {
		t.Fatal("cellular bound must be tighter than the default")
	}
	// A conn without SetReadBuffer must be tolerated, not panic.
	c.boundLocalUploadBuffer(stubNoBuffer{})
}

type stubNoBuffer struct{}

func (stubNoBuffer) Read([]byte) (int, error)         { return 0, nil }
func (stubNoBuffer) Write([]byte) (int, error)        { return 0, nil }
func (stubNoBuffer) Close() error                     { return nil }
func (stubNoBuffer) LocalAddr() net.Addr              { return nil }
func (stubNoBuffer) RemoteAddr() net.Addr             { return nil }
func (stubNoBuffer) SetDeadline(time.Time) error      { return nil }
func (stubNoBuffer) SetReadDeadline(time.Time) error  { return nil }
func (stubNoBuffer) SetWriteDeadline(time.Time) error { return nil }

// A clean bulk path tolerates more queueing before a delay cut, so its window can
// grow over the link's baseline RTT instead of sawtoothing on jitter. The widening
// is bearer-aware — cellular gets the most room, Wi-Fi/wired a smaller amount — and
// a lossy or non-bulk path keeps the tight default so interactive latency and the
// response to real congestion are unchanged.
func TestBulkDelaySlackByBearer(t *testing.T) {
	p, _ := testProfile(t)
	p.Adaptive = true
	p.Groups = []Group{{Name: "g", Resolvers: []string{"192.0.2.1:53"}}}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	c, err := NewClient(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)

	clean := &pathState{bulk: 2, outcomeCount: 64} // clean (0 losses), carrying bulk

	// Wi-Fi clean bulk is now widened too (the field sawtooth fix), but less than
	// cellular, which has the deeper buffers and higher baseline RTT.
	c.SetBearer("wifi")
	wifi := c.bulkDelaySlack(clean)
	if wifi <= 1.0 {
		t.Fatalf("clean wifi bulk slack = %v, want > 1", wifi)
	}
	c.SetBearer("cellular")
	cell := c.bulkDelaySlack(clean)
	if cell <= wifi {
		t.Fatalf("clean cellular bulk slack = %v, want > wifi %v", cell, wifi)
	}
	// Lossy bulk must not be widened — a wider window there just floods.
	lossy := &pathState{bulk: 2, outcomeCount: 64, outcomeLosses: 20}
	if got := c.bulkDelaySlack(lossy); got != 1.0 {
		t.Fatalf("lossy bulk slack = %v, want 1", got)
	}
	// Interactive (no bulk in flight) stays tight on every bearer.
	idle := &pathState{bulk: 0, outcomeCount: 64}
	c.SetBearer("wifi")
	if got := c.bulkDelaySlack(idle); got != 1.0 {
		t.Fatalf("non-bulk wifi slack = %v, want 1", got)
	}
	c.SetBearer("cellular")
	if got := c.bulkDelaySlack(idle); got != 1.0 {
		t.Fatalf("non-bulk cellular slack = %v, want 1", got)
	}
}
