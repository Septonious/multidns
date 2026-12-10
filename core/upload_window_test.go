package core

import (
	"fmt"
	"testing"
)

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
