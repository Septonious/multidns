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

func TestRev4DelayTargetTracksPathAndBoundsSpikes(t *testing.T) {
	c := &Client{Profile: Profile{LoadedRTTLimitMS: 500}}
	path := &pathState{minRTT: 20, probeFloor: 110}
	fast := c.writeDelayTargetMS(path)
	path.minRTT = 60
	slow := c.writeDelayTargetMS(path)
	path.txVariance = 5
	jitter := c.writeDelayTargetMS(path)
	if !(fast > 0 && fast < slow && slow < jitter) {
		t.Fatal(fast, slow, jitter)
	}
	path.txVariance = 5000
	if c.writeDelayTargetMS(path) > c.writeRTTLimit()/4 {
		t.Fatal("outlier disabled the soft guard")
	}
	path.minRTT, path.txVariance, path.probeFloor = 0, 0, 20
	if c.writeDelayTargetMS(path) != fast {
		t.Fatal("probe-only startup lost its baseline")
	}
	c.SetBearer("cellular")
	path.bulk, path.outcomeCount = 8, 64
	if c.writeDelayTargetMS(path) != fast {
		t.Fatal("bearer label alone widened delay target")
	}
}
