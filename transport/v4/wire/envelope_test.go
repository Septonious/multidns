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

// Rev4.2 carries the MAC-only envelope with the shrunk 8-byte header. It must not
// interoperate with the GCM envelope that RC10/RC11 shared with the donor (v2)
// wire: the break has to be unambiguous — sixteen fewer bytes per frame, different
// bytes on the wire, and no cross-interoperation in either direction, so a stale
// GCM peer fails closed rather than silently mis-framing. The lock-step transport-
// version bump is what keeps a client and server on one revision.
func TestRev4MacOnlyDivergesFromGcm(t *testing.T) {
	if Overhead != 16 || HeaderSize != 8 || TagSize != 8 {
		t.Fatalf("expected Rev4.2 overhead 16/header 8/tag 8, got %d/%d/%d", Overhead, HeaderSize, TagSize)
	}
	c := testContext()
	prior := old.Context{Slot: c.Slot, Identity: c.Identity, Key: c.Key, NoncePrefix: c.NoncePrefix}
	gcmTx, e := old.NewSender(prior)
	if e != nil {
		t.Fatal(e)
	}
	gcmRx, e := old.NewReceiver(prior)
	if e != nil {
		t.Fatal(e)
	}
	macTx, e := NewSender(c)
	if e != nil {
		t.Fatal(e)
	}
	macRx, e := NewReceiver(c)
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 32; i++ {
		payload := bytes.Repeat([]byte{byte(i)}, i*19)
		binding := []byte{0, 0, 0, byte(i)}
		gcm, e := gcmTx.SealBound(payload, binding)
		if e != nil {
			t.Fatal(e)
		}
		mac, e := macTx.SealBound(payload, binding)
		if e != nil {
			t.Fatal(e)
		}
		if len(mac) != len(payload)+Overhead {
			t.Fatalf("mac frame overhead %d", len(mac)-len(payload))
		}
		if len(gcm)-len(mac) != 16 {
			t.Fatalf("expected 16 bytes saved per frame, saved %d", len(gcm)-len(mac))
		}
		if bytes.Equal(gcm, mac) {
			t.Fatal("mac-only wire must differ from the gcm wire", i)
		}
		// The obfuscation mask must leave no plaintext run on the wire.
		if len(payload) > 0 && bytes.Contains(mac[HeaderSize:len(mac)-TagSize], payload) {
			t.Fatal("payload appears unobfuscated on the wire", i)
		}
		// Neither envelope may open the other's frames.
		if _, e := gcmRx.OpenBound(mac, binding); e == nil {
			t.Fatal("gcm receiver accepted a mac-only frame", i)
		}
		if _, e := macRx.OpenBound(gcm, binding); e == nil {
			t.Fatal("mac receiver accepted a gcm frame", i)
		}
		got, e := macRx.OpenBound(mac, binding)
		if e != nil || !bytes.Equal(got, payload) {
			t.Fatal("mac receiver rejected its own frame", i, e)
		}
	}
}
