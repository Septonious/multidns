package auth

import (
	"bytes"
	old "github.com/Septonious/multidns/transport/v2/session"
	"github.com/Septonious/multidns/transport/v3/identity"
	"github.com/Septonious/multidns/transport/v4/wire"
	"testing"
	"time"
)

func TestRev4AuthenticationDomainIsolation(t *testing.T) {
	key := identity.Credential{1, 2, 3}
	now := time.Unix(1000, 0)
	h, e := NewHelloV4(key, 12345678, "t.test", MaxReceive, now, false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = old.ParseHelloV3(key, "t.test", h.Packet[:], now, false); e == nil {
		t.Fatal("Rev3 accepted Rev4 hello")
	}
	v3, e := old.NewHelloV3(key, 12345678, "t.test", MaxReceive, now, false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = ParseHelloV4(key, "t.test", v3.Packet[:], now, false); e == nil {
		t.Fatal("Rev4 accepted Rev3 hello")
	}
	parsed, e := ParseHelloV4(key, "t.test", h.Packet[:], now, false)
	if e != nil || parsed != h {
		t.Fatal("hello", e)
	}
	if _, e = ParseHelloV4(key, "other.test", h.Packet[:], now, false); e == nil {
		t.Fatal("wrong domain")
	}
	if _, e = ParseHelloV4(key, "t.test", h.Packet[:], now.Add(91*time.Second), false); e == nil {
		t.Fatal("expired hello")
	}
	if _, e = ParseHelloV4(identity.Credential{9}, "t.test", h.Packet[:], now, false); e == nil {
		t.Fatal("wrong credential")
	}
	if _, e = ParseHelloV4(key, "t.test", h.Packet[:], now, true); e == nil {
		t.Fatal("hello accepted as diagnostic")
	}
	reply, sk, e := NewWelcomeV4(key, "t.test", parsed, 4)
	if e != nil {
		t.Fatal(e)
	}
	ck, e := AcceptWelcomeV4(key, "t.test", h, reply)
	if e != nil {
		t.Fatal(e)
	}
	if ck.Send != sk.Receive || ck.Receive != sk.Send || ck.Send == ck.Receive {
		t.Fatal("key directions")
	}
	bad := append([]byte(nil), reply...)
	bad[20] ^= 1
	if _, e = AcceptWelcomeV4(key, "t.test", h, bad); e == nil {
		t.Fatal("tampered welcome")
	}
	tx, e := wire.NewSender(sk.Send)
	if e != nil {
		t.Fatal(e)
	}
	rx, e := wire.NewReceiver(ck.Receive)
	if e != nil {
		t.Fatal(e)
	}
	ciphertext, e := tx.SealBound([]byte("verified payload"), []byte{0, 0, 0, 3})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = rx.OpenBound(ciphertext, []byte{0, 0, 0, 4}); e == nil {
		t.Fatal("misbound response")
	}
	plain, e := rx.OpenBound(ciphertext, []byte{0, 0, 0, 3})
	if e != nil || !bytes.Equal(plain, []byte("verified payload")) {
		t.Fatal("reply", e)
	}
	if _, e = rx.OpenBound(ciphertext, []byte{0, 0, 0, 3}); e == nil {
		t.Fatal("replay")
	}
}

func TestRegistry(t *testing.T) {
	for _, raw := range []string{
		"", "{}", "[]",
		`{"12345678":"00000000000000000000000000000000"}`,
		`{"12345678":"01020300000000000000000000000000","12345678":"02020300000000000000000000000000"}`,
		`{"12345678":"01020300000000000000000000000000","12345679":"01020300000000000000000000000000"}`,
		`{"12345678":"01020300000000000000000000000000"}{}`,
		`{"02345678":"01020300000000000000000000000000"}`,
	} {
		if _, e := ParseRegistry(raw); e == nil {
			t.Fatal("accepted invalid registry")
		}
	}
	r, e := ParseRegistry(`{"12345678":"01020300000000000000000000000000","12345679":"02020300000000000000000000000000"}`)
	if e != nil || r.Len() != 2 {
		t.Fatal("registry", e)
	}
	key := identity.Credential{1, 2, 3}
	now := time.Unix(1000, 0)
	h, e := NewHelloV4(key, 12345678, "t.test", MaxReceive, now, false)
	if e != nil {
		t.Fatal(e)
	}
	got, e := r.KeyForHello(h.Packet[:])
	if e != nil || got != key {
		t.Fatal("key selection", e)
	}
	unknown, e := NewHelloV4(key, 12345680, "t.test", MaxReceive, now, false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.KeyForHello(unknown.Packet[:]); e == nil {
		t.Fatal("unknown user accepted")
	}
}
