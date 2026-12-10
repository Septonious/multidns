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

// A clean cellular bulk path tolerates more queueing before a delay cut, so its
// window can grow over cellular's high baseline RTT; every other case — Wi-Fi
// included — keeps the tight default, because Wi-Fi's shallow uplink buffer makes a
// wider window overshoot into burst loss (rc5 field-disproved a Wi-Fi slack).
func TestWriteDelayTargetWidensForCleanCellularBulk(t *testing.T) {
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
	base := float64(c.Profile.LatencyTargetMS)

	path := &pathState{bulk: 2, outcomeCount: 64} // clean (0 losses), carrying bulk

	// Wi-Fi (and unknown) keep the tight target — the window must stay below the
	// shallow uplink's loss cliff.
	c.SetBearer("wifi")
	if got := c.writeDelayTargetMS(path); got != base {
		t.Fatalf("wifi target = %v, want default %v", got, base)
	}
	c.SetBearer("cellular")
	if got := c.writeDelayTargetMS(path); got <= base {
		t.Fatalf("clean cellular bulk target = %v, want > %v", got, base)
	}
	// Lossy cellular bulk must not be widened — a wider window there just floods.
	lossy := &pathState{bulk: 2, outcomeCount: 64, outcomeLosses: 20}
	if got := c.writeDelayTargetMS(lossy); got != base {
		t.Fatalf("lossy cellular target = %v, want default %v", got, base)
	}
	// Interactive (no bulk in flight) stays tight even on cellular.
	idle := &pathState{bulk: 0, outcomeCount: 64}
	if got := c.writeDelayTargetMS(idle); got != base {
		t.Fatalf("non-bulk cellular target = %v, want default %v", got, base)
	}
}
