package session

import (
	"bytes"
	"testing"
	"time"

	"github.com/Septonious/multidns/transport/v2/wire"
	"github.com/Septonious/multidns/transport/v3/identity"
)

func TestRev3HandshakeIdentityAndEncryption(t *testing.T) {
	key := identity.Credential{1, 2, 3}
	now := time.Unix(1000, 0)
	h, e := NewHelloV3(key, 12345678, "t.test", MaxReceive, now, false)
	if e != nil {
		t.Fatal(e)
	}
	parsed, e := ParseHelloV3(key, "t.test", h.Packet[:], now, false)
	if e != nil || parsed != h {
		t.Fatal(e)
	}
	welcome, server, e := NewWelcomeV3(key, "t.test", parsed, 4)
	if e != nil {
		t.Fatal(e)
	}
	client, e := AcceptWelcomeV3(key, "t.test", h, welcome)
	if e != nil {
		t.Fatal(e)
	}
	if client.Send != server.Receive || client.Receive != server.Send || client.Send == client.Receive || client.Send.Identity != h.Identity {
		t.Fatal("identity or direction mismatch")
	}
	tx, e := wire.NewSender(client.Send)
	if e != nil {
		t.Fatal(e)
	}
	rx, e := wire.NewReceiver(server.Receive)
	if e != nil {
		t.Fatal(e)
	}
	b, e := tx.Seal([]byte("test"))
	if e != nil || len(b) != wire.V3Overhead+4 {
		t.Fatal("envelope", e)
	}
	prefix, _ := h.Identity.MarshalBinary()
	if !bytes.Equal(b[:12], prefix) {
		t.Fatal("identity prefix")
	}
	bad := append([]byte(nil), b...)
	bad[11] ^= 1
	if _, e = rx.Open(bad); e == nil {
		t.Fatal("wrong session accepted")
	}
	plain, e := rx.Open(b)
	if e != nil || string(plain) != "test" {
		t.Fatal(e)
	}
	if _, e = rx.Open(b); e == nil {
		t.Fatal("replay accepted")
	}
	if _, e = ParseHelloV3(identity.Credential{2}, "t.test", h.Packet[:], now, false); e == nil {
		t.Fatal("wrong key accepted")
	}
	if _, e = ParseHelloV3(key, "other.test", h.Packet[:], now, false); e == nil {
		t.Fatal("wrong domain accepted")
	}
	if _, e = ParseHelloV3(key, "t.test", h.Packet[:], now, true); e == nil {
		t.Fatal("hello accepted as diagnostic")
	}
	if _, e = ParseHelloV3(key, "t.test", h.Packet[:], now.Add(91*time.Second), false); e == nil {
		t.Fatal("expired hello accepted")
	}
	welcome[20] ^= 1
	if _, e = AcceptWelcomeV3(key, "t.test", h, welcome); e == nil {
		t.Fatal("tampered welcome")
	}
}
