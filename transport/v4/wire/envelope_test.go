package wire

import (
	"bytes"
	"errors"
	"math"
	"testing"

	old "github.com/Septonious/multidns/transport/v2/wire"
	"github.com/Septonious/multidns/transport/v3/identity"
)

func testContext() Context {
	return Context{Slot: 17, Identity: identity.Header{User: 10000001, Session: 1}, Key: [32]byte{1, 2, 3}, NoncePrefix: [8]byte{4, 5}}
}

func TestEnvelope(t *testing.T) {
	s, err := NewSender(testContext())
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewReceiver(testContext())
	if err != nil {
		t.Fatal(err)
	}
	p := []byte("hello")
	b, err := s.Seal(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != len(p)+Overhead {
		t.Fatalf("overhead %d", len(b)-len(p))
	}
	got, err := r.Open(b)
	if err != nil || !bytes.Equal(got, p) {
		t.Fatalf("%q %v", got, err)
	}
	if _, err = r.Open(b); !errors.Is(err, ErrReplay) {
		t.Fatal(err)
	}
}

func TestTamperDoesNotAdvanceReplayState(t *testing.T) {
	s, _ := NewSender(testContext())
	r, _ := NewReceiver(testContext())
	b, _ := s.Seal([]byte{7})
	bad := append([]byte(nil), b...)
	bad[15] ^= 0x40
	if _, err := r.Open(bad); !errors.Is(err, ErrPacket) {
		t.Fatal(err)
	}
	if _, err := r.Open(b); err != nil {
		t.Fatal(err)
	}
}

func TestReorderingAndOldPacket(t *testing.T) {
	s, _ := NewSender(testContext())
	r, _ := NewReceiver(testContext())
	old, _ := s.Seal(nil)
	a, _ := s.Seal([]byte{1})
	b, _ := s.Seal([]byte{2})
	if _, err := r.Open(b); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Open(a); err != nil {
		t.Fatal(err)
	}
	for range replaySize {
		b, _ = s.Seal(nil)
	}
	if _, err := r.Open(b); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Open(old); !errors.Is(err, ErrReplay) {
		t.Fatal(err)
	}
}

func TestExhaustionAndBounds(t *testing.T) {
	s, _ := NewSender(testContext())
	r, _ := NewReceiver(testContext())
	if _, err := s.Seal(make([]byte, MaxPlaintext+1)); !errors.Is(err, ErrPacket) {
		t.Fatal(err)
	}
	if _, err := r.Open([]byte{1}); !errors.Is(err, ErrPacket) {
		t.Fatal(err)
	}
	s.next = math.MaxUint32
	if _, err := s.Seal(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Seal(nil); !errors.Is(err, ErrExhausted) {
		t.Fatal(err)
	}
}

func FuzzOpen(f *testing.F) {
	f.Add([]byte{1, 2, 3})
	s, _ := NewSender(testContext())
	b, _ := s.Seal([]byte("fixture"))
	f.Add(b)
	f.Fuzz(func(t *testing.T, b []byte) { r, _ := NewReceiver(testContext()); _, _ = r.Open(b) })
}

func TestRejectLegacyContextAndInvalidBinding(t *testing.T) {
	c := testContext()
	c.Identity = identity.Header{}
	if _, err := NewSender(c); !errors.Is(err, ErrPacket) {
		t.Fatal("accepted legacy envelope", err)
	}
	if _, err := NewReceiver(c); !errors.Is(err, ErrPacket) {
		t.Fatal("accepted legacy receiver", err)
	}
	s, _ := NewSender(testContext())
	r, _ := NewReceiver(testContext())
	if _, err := s.SealBound(nil, []byte{1}); !errors.Is(err, ErrPacket) {
		t.Fatal("invalid binding", err)
	}
	b, _ := s.Seal(nil)
	if _, err := r.OpenBound(b, []byte{1}); !errors.Is(err, ErrPacket) {
		t.Fatal("invalid binding", err)
	}
	if _, err := r.Open(b); err != nil {
		t.Fatal(err)
	}
}

// The production RC10 path used the donor's identity envelope. Its bytes
// must remain exactly compatible after deleting the unused zero-UID branch.
func TestRev4ProductionWireCompatibility(t *testing.T) {
	c := testContext()
	prior := old.Context{Slot: c.Slot, Identity: c.Identity, Key: c.Key, NoncePrefix: c.NoncePrefix}
	a, e := old.NewSender(prior)
	if e != nil {
		t.Fatal(e)
	}
	b, e := NewSender(c)
	if e != nil {
		t.Fatal(e)
	}
	ar, e := old.NewReceiver(prior)
	if e != nil {
		t.Fatal(e)
	}
	br, e := NewReceiver(c)
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 32; i++ {
		payload := bytes.Repeat([]byte{byte(i)}, i*19)
		binding := []byte{0, 0, 0, byte(i)}
		x, e := a.SealBound(payload, binding)
		if e != nil {
			t.Fatal(e)
		}
		y, e := b.SealBound(payload, binding)
		if e != nil || !bytes.Equal(x, y) {
			t.Fatal("production wire changed", i, e)
		}
		p, e := ar.OpenBound(y, binding)
		if e != nil || !bytes.Equal(p, payload) {
			t.Fatal("old receiver rejected new packet", e)
		}
		p, e = br.OpenBound(x, binding)
		if e != nil || !bytes.Equal(p, payload) {
			t.Fatal("new receiver rejected old packet", e)
		}
	}
}
